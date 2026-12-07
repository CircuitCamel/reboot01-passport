// Package store keeps students, events, stamps and passports in SQLite.
package store

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	_ "modernc.org/sqlite"
)

var (
	ErrNotFound  = errors.New("not found")
	ErrDuplicate = errors.New("duplicate")
)

// DefaultVerifier is who verifies stamps while there is one shared council
// login (shown as "Verified by" on stamp pages).
const DefaultVerifier = "Event Organisers"

// Store is the SQLite database.
type Store struct {
	db *sql.DB
}

const schema = `
CREATE TABLE IF NOT EXISTS students (
	id           INTEGER PRIMARY KEY,
	token        TEXT NOT NULL UNIQUE, -- secret code in the student's QR
	name         TEXT NOT NULL,
	student_code TEXT NOT NULL UNIQUE, -- reboot01 username
	gitea_sub    TEXT,                 -- reboot01 account id, set at first sign-in
	cohort       TEXT NOT NULL DEFAULT '',
	first_name   TEXT NOT NULL DEFAULT '', -- from the Reboot ID API
	last_name    TEXT NOT NULL DEFAULT '',
	reboot_id    INTEGER NOT NULL DEFAULT 0,
	created_at   TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE TABLE IF NOT EXISTS events (
	id         INTEGER PRIMARY KEY,
	name       TEXT NOT NULL,
	event_date TEXT NOT NULL, -- YYYY-MM-DD
	tagline    TEXT NOT NULL DEFAULT '',
	venue      TEXT NOT NULL DEFAULT '',
	stamp      TEXT NOT NULL DEFAULT '', -- built-in stamp design, or '' for badge_svg
	badge_svg  BLOB NOT NULL,
	created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);
-- One row per year of passports; the newest is the current one.
CREATE TABLE IF NOT EXISTS editions (
	id         INTEGER PRIMARY KEY,
	issued_on  TEXT NOT NULL, -- YYYY-MM-DD
	expires_on TEXT NOT NULL,
	created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE TABLE IF NOT EXISTS passports (
	id          INTEGER PRIMARY KEY,
	student_id  INTEGER NOT NULL REFERENCES students(id) ON DELETE CASCADE,
	edition_id  INTEGER NOT NULL REFERENCES editions(id),
	passport_no INTEGER NOT NULL UNIQUE,
	issued_at   TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
	UNIQUE (student_id, edition_id)
);
CREATE TABLE IF NOT EXISTS attendance (
	student_id  INTEGER NOT NULL REFERENCES students(id) ON DELETE CASCADE,
	event_id    INTEGER NOT NULL REFERENCES events(id) ON DELETE CASCADE,
	passport_id INTEGER, -- the passport the stamp is in
	verified_by TEXT NOT NULL DEFAULT '',
	scanned_at  TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
	PRIMARY KEY (student_id, event_id)
);
CREATE TABLE IF NOT EXISTS settings (
	key   TEXT PRIMARY KEY,
	value TEXT NOT NULL
);
`

// addedColumns are columns added after the first release. Databases created
// by older versions get them on startup.
var addedColumns = []struct{ table, column, definition string }{
	{"students", "gitea_sub", "TEXT"},
	{"students", "cohort", "TEXT NOT NULL DEFAULT ''"},
	{"students", "first_name", "TEXT NOT NULL DEFAULT ''"},
	{"students", "last_name", "TEXT NOT NULL DEFAULT ''"},
	{"students", "reboot_id", "INTEGER NOT NULL DEFAULT 0"},
	{"events", "tagline", "TEXT NOT NULL DEFAULT ''"},
	{"events", "venue", "TEXT NOT NULL DEFAULT ''"},
	{"events", "stamp", "TEXT NOT NULL DEFAULT ''"},
	{"attendance", "verified_by", "TEXT NOT NULL DEFAULT ''"},
	{"attendance", "passport_id", "INTEGER"},
}

const indexes = `
CREATE UNIQUE INDEX IF NOT EXISTS students_gitea_sub ON students(gitea_sub);
CREATE INDEX IF NOT EXISTS attendance_event ON attendance(event_id);
CREATE INDEX IF NOT EXISTS attendance_passport ON attendance(passport_id);
`

// Open opens the database at path, creating it (and its folder) if needed,
// and brings an older database up to date.
func Open(path string) (*Store, error) {
	if path != ":memory:" {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return nil, err
		}
	}
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, err
	}
	// SQLite allows one writer at a time; one connection keeps that simple
	// and makes ":memory:" databases work in tests.
	db.SetMaxOpenConns(1)
	s := &Store{db: db}
	if err := s.migrate(); err != nil {
		db.Close()
		return nil, fmt.Errorf("migrate: %w", err)
	}
	return s, nil
}

func (s *Store) Close() error { return s.db.Close() }

func (s *Store) migrate() error {
	if _, err := s.db.Exec(schema); err != nil {
		return err
	}
	for _, c := range addedColumns {
		has, err := s.hasColumn(c.table, c.column)
		if err != nil {
			return err
		}
		if !has {
			if _, err := s.db.Exec(`ALTER TABLE ` + c.table + ` ADD COLUMN ` + c.column + ` ` + c.definition); err != nil {
				return err
			}
		}
	}
	if _, err := s.db.Exec(indexes); err != nil {
		return err
	}
	// Stamps from before verifiers were recorded were all given by the
	// shared council login.
	if _, err := s.db.Exec(`UPDATE attendance SET verified_by = ? WHERE verified_by = ''`, DefaultVerifier); err != nil {
		return err
	}
	return s.migratePassports()
}

func (s *Store) hasColumn(table, column string) (bool, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info(?) WHERE name = ?`, table, column).Scan(&n)
	return n > 0, err
}

// migratePassports makes sure there is a current edition, that every student
// has a passport, and that every stamp is in one. Before yearly passports,
// each student had one number (students.passport_no); that passport becomes
// their passport in the first edition, with all their stamps.
func (s *Store) migratePassports() error {
	// Checked before the transaction: the store has a single connection.
	old, err := s.hasColumn("students", "passport_no")
	if err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if _, err := tx.Exec(`INSERT INTO editions(issued_on, expires_on)
		SELECT COALESCE((SELECT date(MIN(created_at)) FROM students), date('now')), ?
		WHERE NOT EXISTS (SELECT 1 FROM editions)`, FirstPassportExpiry); err != nil {
		return err
	}
	edition, err := currentEditionID(tx)
	if err != nil {
		return err
	}
	if old {
		if _, err := tx.Exec(`
			INSERT INTO passports(student_id, edition_id, passport_no, issued_at)
			SELECT s.id, ?, s.passport_no, s.created_at FROM students s
			WHERE s.passport_no IS NOT NULL AND NOT EXISTS (SELECT 1 FROM passports p WHERE p.student_id = s.id)`, edition); err != nil {
			return err
		}
	}
	var missing []int64
	rows, err := tx.Query(`SELECT id FROM students s WHERE NOT EXISTS (SELECT 1 FROM passports p WHERE p.student_id = s.id) ORDER BY id`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		missing = append(missing, id)
	}
	rows.Close()
	for _, id := range missing {
		if err := issuePassport(tx, id, edition); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`
		UPDATE attendance SET passport_id =
			(SELECT p.id FROM passports p WHERE p.student_id = attendance.student_id ORDER BY p.edition_id LIMIT 1)
		WHERE passport_id IS NULL`); err != nil {
		return err
	}
	return tx.Commit()
}

// SessionSecret returns the random secret that session cookies are signed
// with, creating it the first time.
func (s *Store) SessionSecret() (string, error) {
	var v string
	err := s.db.QueryRow(`SELECT value FROM settings WHERE key = 'session_secret'`).Scan(&v)
	if !errors.Is(err, sql.ErrNoRows) {
		return v, err
	}
	v = NewToken()
	_, err = s.db.Exec(`INSERT INTO settings(key, value) VALUES('session_secret', ?)`, v)
	return v, err
}

// NewToken returns 32 random hex characters.
func NewToken() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

func isUniqueErr(err error) bool {
	return err != nil && strings.Contains(err.Error(), "UNIQUE constraint failed")
}
