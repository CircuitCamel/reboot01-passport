package main

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

// Store wraps the SQLite database.
type Store struct {
	db *sql.DB
}

type Student struct {
	ID          int64
	PassportNo  int64
	Token       string
	Name        string
	StudentCode string
	CreatedAt   time.Time
	BadgeCount  int
}

type Event struct {
	ID            int64
	Name          string
	EventDate     string // YYYY-MM-DD
	CreatedAt     time.Time
	AttendeeCount int
}

// Stamp is a badge earned by a student (one passport page).
type Stamp struct {
	EventID   int64
	EventName string
	EventDate string
	ScannedAt time.Time
}

var (
	ErrNotFound  = errors.New("not found")
	ErrDuplicate = errors.New("duplicate")
)

const schema = `
CREATE TABLE IF NOT EXISTS students (
	id           INTEGER PRIMARY KEY,
	token        TEXT NOT NULL UNIQUE,
	name         TEXT NOT NULL,
	student_code TEXT NOT NULL UNIQUE,
	created_at   TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE TABLE IF NOT EXISTS events (
	id         INTEGER PRIMARY KEY,
	name       TEXT NOT NULL,
	event_date TEXT NOT NULL,
	badge_svg  BLOB NOT NULL,
	created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE TABLE IF NOT EXISTS attendance (
	student_id INTEGER NOT NULL REFERENCES students(id) ON DELETE CASCADE,
	event_id   INTEGER NOT NULL REFERENCES events(id) ON DELETE CASCADE,
	scanned_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
	PRIMARY KEY (student_id, event_id)
);
CREATE INDEX IF NOT EXISTS attendance_event ON attendance(event_id);
CREATE TABLE IF NOT EXISTS settings (
	key   TEXT PRIMARY KEY,
	value TEXT NOT NULL
);
`

// OpenStore opens (and creates if needed) the database at path.
func OpenStore(path string) (*Store, error) {
	if path != ":memory:" {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return nil, err
		}
	}
	dsn := "file:" + path + "?_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	// SQLite handles one writer at a time; a single connection keeps things simple
	// and makes ":memory:" databases work as expected in tests.
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("migrate: %w", err)
	}
	s := &Store{db: db}
	if err := s.migrate(); err != nil {
		db.Close()
		return nil, fmt.Errorf("migrate: %w", err)
	}
	return s, nil
}

// migrate applies additive changes to databases created by older versions.
func (s *Store) migrate() error {
	has, err := s.hasColumn("students", "gitea_sub")
	if err != nil {
		return err
	}
	if !has {
		// Stable Gitea (reboot01) account id, set when the student signs in.
		if _, err := s.db.Exec(`ALTER TABLE students ADD COLUMN gitea_sub TEXT`); err != nil {
			return err
		}
	}
	if _, err := s.db.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS students_gitea_sub ON students(gitea_sub)`); err != nil {
		return err
	}

	has, err = s.hasColumn("students", "passport_no")
	if err != nil {
		return err
	}
	if !has {
		// Sequential passport number shown as #00000. Existing students are
		// numbered from 0 in creation order and the counter continues after them.
		tx, err := s.db.Begin()
		if err != nil {
			return err
		}
		defer tx.Rollback()
		stmts := []string{
			`ALTER TABLE students ADD COLUMN passport_no INTEGER`,
			`UPDATE students SET passport_no = (SELECT COUNT(*) FROM students s2 WHERE s2.id < students.id)`,
			`INSERT OR REPLACE INTO settings(key, value) VALUES('next_passport_no', (SELECT COUNT(*) FROM students))`,
		}
		for _, q := range stmts {
			if _, err := tx.Exec(q); err != nil {
				return err
			}
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	_, err = s.db.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS students_passport_no ON students(passport_no)`)
	return err
}

func (s *Store) hasColumn(table, col string) (bool, error) {
	rows, err := s.db.Query(`SELECT name FROM pragma_table_info(?)`, table)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return false, err
		}
		if name == col {
			return true, nil
		}
	}
	return false, rows.Err()
}

func (s *Store) Close() error { return s.db.Close() }

func newToken() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

func isUniqueErr(err error) bool {
	return err != nil && strings.Contains(err.Error(), "UNIQUE constraint failed")
}

// Setting returns a stored setting, creating it with gen() if absent.
func (s *Store) Setting(key string, gen func() string) (string, error) {
	var v string
	err := s.db.QueryRow(`SELECT value FROM settings WHERE key = ?`, key).Scan(&v)
	if err == nil {
		return v, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	v = gen()
	if _, err := s.db.Exec(`INSERT INTO settings(key, value) VALUES(?, ?)`, key, v); err != nil {
		return "", err
	}
	return v, nil
}

// ---- students ----

func (s *Store) CreateStudent(name, code string) (*Student, error) {
	name, code = strings.TrimSpace(name), strings.TrimSpace(code)
	if name == "" || code == "" {
		return nil, errors.New("name and student code are required")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	// Take the next passport number from a counter so numbers are never
	// reused, even after a student is deleted.
	var no int64
	err = tx.QueryRow(`SELECT CAST(value AS INTEGER) FROM settings WHERE key = 'next_passport_no'`).Scan(&no)
	if errors.Is(err, sql.ErrNoRows) {
		err = tx.QueryRow(`SELECT COALESCE(MAX(passport_no) + 1, 0) FROM students`).Scan(&no)
	}
	if err != nil {
		return nil, err
	}

	tok := newToken()
	res, err := tx.Exec(`INSERT INTO students(token, name, student_code, passport_no) VALUES(?, ?, ?, ?)`, tok, name, code, no)
	if isUniqueErr(err) {
		return nil, ErrDuplicate
	}
	if err != nil {
		return nil, err
	}
	if _, err := tx.Exec(`INSERT OR REPLACE INTO settings(key, value) VALUES('next_passport_no', ?)`, no+1); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	id, _ := res.LastInsertId()
	return &Student{ID: id, PassportNo: no, Token: tok, Name: name, StudentCode: code, CreatedAt: time.Now()}, nil
}

func (s *Store) StudentByID(id int64) (*Student, error) {
	var st Student
	err := s.db.QueryRow(`SELECT id, passport_no, token, name, student_code, created_at FROM students WHERE id = ?`, id).
		Scan(&st.ID, &st.PassportNo, &st.Token, &st.Name, &st.StudentCode, &st.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &st, err
}

func (s *Store) StudentByToken(tok string) (*Student, error) {
	var st Student
	err := s.db.QueryRow(`SELECT id, passport_no, token, name, student_code, created_at FROM students WHERE token = ?`, tok).
		Scan(&st.ID, &st.PassportNo, &st.Token, &st.Name, &st.StudentCode, &st.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &st, err
}

// StudentForGitea returns the passport for a reboot01 (Gitea) account:
//  1. the student already linked to this account, else
//  2. an admin-imported student whose student code equals the username
//     (case-insensitive) and isn't linked yet — it gets linked now, else
//  3. a brand-new student.
func (s *Store) StudentForGitea(sub, username, name string) (*Student, error) {
	sub, username, name = strings.TrimSpace(sub), strings.TrimSpace(username), strings.TrimSpace(name)
	if sub == "" || username == "" {
		return nil, errors.New("reboot01 account is missing an id or username")
	}
	if name == "" {
		name = username
	}
	const cols = `id, passport_no, token, name, student_code, created_at`
	scan := func(row *sql.Row) (*Student, error) {
		var st Student
		err := row.Scan(&st.ID, &st.PassportNo, &st.Token, &st.Name, &st.StudentCode, &st.CreatedAt)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return &st, err
	}

	st, err := scan(s.db.QueryRow(`SELECT `+cols+` FROM students WHERE gitea_sub = ?`, sub))
	if !errors.Is(err, ErrNotFound) {
		return st, err
	}
	st, err = scan(s.db.QueryRow(`SELECT `+cols+` FROM students WHERE student_code = ? COLLATE NOCASE AND gitea_sub IS NULL`, username))
	if err == nil {
		_, err = s.db.Exec(`UPDATE students SET gitea_sub = ? WHERE id = ?`, sub, st.ID)
		return st, err
	}
	if !errors.Is(err, ErrNotFound) {
		return nil, err
	}
	st, err = s.CreateStudent(name, username)
	if err != nil {
		if errors.Is(err, ErrDuplicate) {
			return nil, errors.New("username " + username + " is already linked to a different reboot01 account")
		}
		return nil, err
	}
	_, err = s.db.Exec(`UPDATE students SET gitea_sub = ? WHERE id = ?`, sub, st.ID)
	return st, err
}

func (s *Store) ListStudents() ([]Student, error) {
	rows, err := s.db.Query(`
		SELECT s.id, s.passport_no, s.token, s.name, s.student_code, s.created_at, COUNT(a.event_id)
		FROM students s LEFT JOIN attendance a ON a.student_id = s.id
		GROUP BY s.id ORDER BY s.name COLLATE NOCASE`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Student
	for rows.Next() {
		var st Student
		if err := rows.Scan(&st.ID, &st.PassportNo, &st.Token, &st.Name, &st.StudentCode, &st.CreatedAt, &st.BadgeCount); err != nil {
			return nil, err
		}
		out = append(out, st)
	}
	return out, rows.Err()
}

func (s *Store) DeleteStudent(id int64) error {
	_, err := s.db.Exec(`DELETE FROM students WHERE id = ?`, id)
	return err
}

// ---- events ----

func (s *Store) CreateEvent(name, date string, svg []byte) (*Event, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, errors.New("event name is required")
	}
	if _, err := time.Parse("2006-01-02", date); err != nil {
		return nil, errors.New("event date must be YYYY-MM-DD")
	}
	res, err := s.db.Exec(`INSERT INTO events(name, event_date, badge_svg) VALUES(?, ?, ?)`, name, date, svg)
	if err != nil {
		return nil, err
	}
	id, _ := res.LastInsertId()
	return &Event{ID: id, Name: name, EventDate: date, CreatedAt: time.Now()}, nil
}

func (s *Store) EventByID(id int64) (*Event, error) {
	var e Event
	err := s.db.QueryRow(`SELECT id, name, event_date, created_at FROM events WHERE id = ?`, id).
		Scan(&e.ID, &e.Name, &e.EventDate, &e.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &e, err
}

func (s *Store) BadgeSVG(eventID int64) ([]byte, error) {
	var b []byte
	err := s.db.QueryRow(`SELECT badge_svg FROM events WHERE id = ?`, eventID).Scan(&b)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return b, err
}

func (s *Store) ListEvents() ([]Event, error) {
	rows, err := s.db.Query(`
		SELECT e.id, e.name, e.event_date, e.created_at, COUNT(a.student_id)
		FROM events e LEFT JOIN attendance a ON a.event_id = e.id
		GROUP BY e.id ORDER BY e.event_date DESC, e.id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Event
	for rows.Next() {
		var e Event
		if err := rows.Scan(&e.ID, &e.Name, &e.EventDate, &e.CreatedAt, &e.AttendeeCount); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s *Store) DeleteEvent(id int64) error {
	_, err := s.db.Exec(`DELETE FROM events WHERE id = ?`, id)
	return err
}

// ---- attendance ----

// Award gives the event's badge to the student. It returns false if the
// student already had it (scanning twice is harmless).
func (s *Store) Award(studentID, eventID int64) (bool, error) {
	res, err := s.db.Exec(`INSERT OR IGNORE INTO attendance(student_id, event_id) VALUES(?, ?)`, studentID, eventID)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

// Stamps returns the student's badges in the order they were earned.
func (s *Store) Stamps(studentID int64) ([]Stamp, error) {
	rows, err := s.db.Query(`
		SELECT e.id, e.name, e.event_date, a.scanned_at
		FROM attendance a JOIN events e ON e.id = a.event_id
		WHERE a.student_id = ?
		ORDER BY a.scanned_at, e.id`, studentID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Stamp
	for rows.Next() {
		var st Stamp
		if err := rows.Scan(&st.EventID, &st.EventName, &st.EventDate, &st.ScannedAt); err != nil {
			return nil, err
		}
		out = append(out, st)
	}
	return out, rows.Err()
}
