// Package store keeps students, events, stamps and passports in SQLite.
package store

import (
	"embed"

	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	migrate "github.com/rubenv/sql-migrate"

	_ "modernc.org/sqlite"
)

var (
	ErrNotFound  = errors.New("not found")
	ErrDuplicate = errors.New("duplicate")
)

// InvalidError is input the store refuses (a missing name, a bad date…).
// Its message is meant for the person who sent it.
type InvalidError struct{ msg string }

func (e *InvalidError) Error() string { return e.msg }

func invalid(msg string) error { return &InvalidError{msg} }

// DefaultVerifier is who verifies stamps while there is one shared council
// login (shown as "Verified by" on stamp pages).
const DefaultVerifier = "Event Organisers"

// Store is the SQLite database.
type Store struct {
	db *sql.DB
}

// migrations are the SQL files in migrations/, applied in order by
// sql-migrate when the store opens. To change the schema, add the next
// numbered file; never edit one that has been released.
//
//go:embed migrations/*.sql
var migrations embed.FS

var migrationSet = migrate.MigrationSet{TableName: "schema_migrations"}

// Open opens the database at path, creating it (and its folder) if needed,
// and brings an older database up to date.
func Open(path string) (*Store, error) {
	if path != ":memory:" {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return nil, err
		}
	}
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_time_format=sqlite")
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

// Ping checks that the database answers.
func (s *Store) Ping() error { return s.db.Ping() }

func (s *Store) migrate() error {
	if err := s.forgetRenamedMigrations(); err != nil {
		return err
	}
	if err := s.prepareOldDatabase(); err != nil {
		return err
	}
	source := migrate.EmbedFileSystemMigrationSource{FileSystem: migrations, Root: "migrations"}
	if _, err := migrationSet.Exec(s.db, "sqlite3", source, migrate.Up); err != nil {
		return err
	}
	if err := s.moveOldPassportNumbers(); err != nil {
		return err
	}
	// Badges recorded without a verifier were given by the shared council login.
	_, err := s.db.Exec(`UPDATE attendance SET verified_by = ? WHERE verified_by = ''`, DefaultVerifier)
	return err
}

// renamedMigrations were released under names that no longer exist: the
// old-design branch briefly had its own first migration. Their records are
// dropped, so the database counts as untracked and is brought up to the
// shared schema like any database from before sql-migrate.
var renamedMigrations = []string{"20261208000000-initial.sql"}

func (s *Store) forgetRenamedMigrations() error {
	if tracked, err := s.hasTable(migrationSet.TableName); err != nil || !tracked {
		return err
	}
	for _, id := range renamedMigrations {
		if _, err := s.db.Exec(`DELETE FROM `+migrationSet.TableName+` WHERE id = ?`, id); err != nil {
			return err
		}
	}
	return nil
}

// ---- databases from before sql-migrate ----

// oldColumns were added to the tables one release at a time before the
// switch to sql-migrate.
var oldColumns = []struct{ table, column, definition string }{
	{"students", "gitea_sub", "TEXT"},
	{"students", "passport_no", "INTEGER"},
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

// prepareOldDatabase gives a database created before sql-migrate (tables but
// no migrations recorded) every column the first migration expects.
func (s *Store) prepareOldDatabase() error {
	if hasStudents, err := s.hasTable("students"); err != nil || !hasStudents {
		return err
	}
	// "sql-migrate status" creates an empty schema_migrations table, so
	// look for records, not just the table.
	if tracked, err := s.hasTable(migrationSet.TableName); err != nil {
		return err
	} else if tracked {
		var n int
		if err := s.db.QueryRow(`SELECT COUNT(*) FROM ` + migrationSet.TableName).Scan(&n); err != nil || n > 0 {
			return err
		}
	}
	for _, c := range oldColumns {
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
	return nil
}

// moveOldPassportNumbers finishes upgrading a database from before yearly
// passports, when each student had one number (students.passport_no). That
// passport becomes their passport in the first edition, with all their
// stamps, and the old column is dropped. It does nothing on newer databases.
func (s *Store) moveOldPassportNumbers() error {
	if old, err := s.hasColumn("students", "passport_no"); err != nil || !old {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	edition, err := currentEditionID(tx)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(`
		INSERT INTO passports(student_id, edition_id, passport_no, issued_at)
		SELECT s.id, ?, s.passport_no, s.created_at FROM students s
		WHERE s.passport_no IS NOT NULL AND NOT EXISTS (SELECT 1 FROM passports p WHERE p.student_id = s.id)`, edition); err != nil {
		return err
	}
	// Students from before passport numbers get the next ones.
	var unnumbered []int64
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
		unnumbered = append(unnumbered, id)
	}
	rows.Close()
	for _, id := range unnumbered {
		if err := issuePassport(tx, id, edition); err != nil {
			return err
		}
	}
	for _, q := range []string{
		`UPDATE attendance SET passport_id =
			(SELECT p.id FROM passports p WHERE p.student_id = attendance.student_id ORDER BY p.edition_id LIMIT 1)
			WHERE passport_id IS NULL`,
		`DROP INDEX IF EXISTS students_passport_no`,
		`ALTER TABLE students DROP COLUMN passport_no`,
	} {
		if _, err := tx.Exec(q); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) hasTable(name string) (bool, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = ?`, name).Scan(&n)
	return n > 0, err
}

func (s *Store) hasColumn(table, column string) (bool, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info(?) WHERE name = ?`, table, column).Scan(&n)
	return n > 0, err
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
