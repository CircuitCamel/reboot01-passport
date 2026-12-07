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
	Cohort      string
	FirstName   string // from the Reboot ID API ("" until looked up)
	LastName    string
	RebootID    int64 // internal Reboot id (0 = unknown)
	CreatedAt   time.Time
	BadgeCount  int
}

type Event struct {
	ID            int64
	Name          string
	EventDate     string // YYYY-MM-DD
	Tagline       string
	Venue         string
	Stamp         string // built-in stamp design key ("" = uploaded SVG only)
	HasBadge      bool   // an SVG badge was uploaded
	CreatedAt     time.Time
	AttendeeCount int
}

// Stamp is an event a student attended (one passport page).
type Stamp struct {
	Event
	ScannedAt  time.Time
	VerifiedBy string // the admin who scanned the student in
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
	if _, err := s.db.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS students_passport_no ON students(passport_no)`); err != nil {
		return err
	}

	// Passport page details (all optional text).
	for _, c := range []struct{ table, col string }{
		{"students", "cohort"},
		{"students", "first_name"},
		{"students", "last_name"},
		{"events", "tagline"},
		{"events", "venue"},
		{"events", "stamp"},
		{"attendance", "verified_by"},
	} {
		has, err := s.hasColumn(c.table, c.col)
		if err != nil {
			return err
		}
		if !has {
			if _, err := s.db.Exec(`ALTER TABLE ` + c.table + ` ADD COLUMN ` + c.col + ` TEXT NOT NULL DEFAULT ''`); err != nil {
				return err
			}
		}
	}
	// Internal Reboot id from the Reboot ID API (0 until looked up).
	if has, err := s.hasColumn("students", "reboot_id"); err != nil {
		return err
	} else if !has {
		if _, err := s.db.Exec(`ALTER TABLE students ADD COLUMN reboot_id INTEGER NOT NULL DEFAULT 0`); err != nil {
			return err
		}
	}
	// Stamps from before verifiers were recorded were all given by the
	// shared council login.
	if _, err := s.db.Exec(`UPDATE attendance SET verified_by = ? WHERE verified_by = ''`, defaultVerifier); err != nil {
		return err
	}
	return s.migratePassports()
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

	tok := newToken()
	res, err := tx.Exec(`INSERT INTO students(token, name, student_code) VALUES(?, ?, ?)`, tok, name, code)
	if isUniqueErr(err) {
		return nil, ErrDuplicate
	}
	if err != nil {
		return nil, err
	}
	id, _ := res.LastInsertId()
	// New students get a passport in the current edition straight away.
	edition, err := currentEditionID(tx)
	if err != nil {
		return nil, err
	}
	no, err := issuePassport(tx, id, edition)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return &Student{ID: id, PassportNo: no, Token: tok, Name: name, StudentCode: code, CreatedAt: time.Now()}, nil
}

const studentCols = `id, passport_no, token, name, student_code, cohort, first_name, last_name, reboot_id, created_at`

type rowScanner interface{ Scan(dest ...any) error }

func scanStudent(row rowScanner, extra ...any) (*Student, error) {
	var st Student
	dest := append([]any{&st.ID, &st.PassportNo, &st.Token, &st.Name, &st.StudentCode, &st.Cohort, &st.FirstName, &st.LastName, &st.RebootID, &st.CreatedAt}, extra...)
	err := row.Scan(dest...)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &st, err
}

func (s *Store) StudentByID(id int64) (*Student, error) {
	return scanStudent(s.db.QueryRow(`SELECT `+studentCols+` FROM students WHERE id = ?`, id))
}

// StudentByPassportNo finds a student by passport number (#00042 is 42),
// including the numbers of their earlier passports.
func (s *Store) StudentByPassportNo(no int64) (*Student, error) {
	return scanStudent(s.db.QueryRow(`SELECT `+studentCols+` FROM students
		WHERE passport_no = ? OR id = (SELECT student_id FROM passports WHERE passport_no = ?)`, no, no))
}

// StudentByCode finds a student by reboot01 username, ignoring case.
func (s *Store) StudentByCode(code string) (*Student, error) {
	return scanStudent(s.db.QueryRow(`SELECT `+studentCols+` FROM students WHERE student_code = ? COLLATE NOCASE`, strings.TrimSpace(code)))
}

func (s *Store) StudentByToken(tok string) (*Student, error) {
	return scanStudent(s.db.QueryRow(`SELECT `+studentCols+` FROM students WHERE token = ?`, tok))
}

// ApplyRebootProfile stores what the Reboot ID API knows about a student.
// Empty values never overwrite what is already stored.
func (s *Store) ApplyRebootProfile(id, rebootID int64, firstName, lastName, cohort string) error {
	_, err := s.db.Exec(`UPDATE students SET
		reboot_id  = CASE WHEN ? > 0 THEN ? ELSE reboot_id END,
		first_name = CASE WHEN ? <> '' THEN ? ELSE first_name END,
		last_name  = CASE WHEN ? <> '' THEN ? ELSE last_name END,
		cohort     = CASE WHEN ? <> '' THEN ? ELSE cohort END
		WHERE id = ?`,
		rebootID, rebootID,
		strings.TrimSpace(firstName), strings.TrimSpace(firstName),
		strings.TrimSpace(lastName), strings.TrimSpace(lastName),
		strings.TrimSpace(cohort), strings.TrimSpace(cohort),
		id)
	return err
}

// SetStudentCohort records which cohort a student belongs to (shown on the ID page).
func (s *Store) SetStudentCohort(id int64, cohort string) error {
	_, err := s.db.Exec(`UPDATE students SET cohort = ? WHERE id = ?`, strings.TrimSpace(cohort), id)
	return err
}

func (s *Store) StudentForGitea(sub, username, name string) (*Student, error) {
	sub, username, name = strings.TrimSpace(sub), strings.TrimSpace(username), strings.TrimSpace(name)
	if sub == "" || username == "" {
		return nil, errors.New("reboot01 account is missing an id or username")
	}
	if name == "" {
		name = username
	}
	const cols = studentCols
	scan := func(row *sql.Row) (*Student, error) { return scanStudent(row) }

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
		SELECT s.id, s.passport_no, s.token, s.name, s.student_code, s.cohort, s.first_name, s.last_name, s.reboot_id, s.created_at, COUNT(a.event_id)
		FROM students s LEFT JOIN attendance a ON a.student_id = s.id
		GROUP BY s.id ORDER BY s.name COLLATE NOCASE`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Student
	for rows.Next() {
		var n int
		st, err := scanStudent(rows, &n)
		if err != nil {
			return nil, err
		}
		st.BadgeCount = n
		out = append(out, *st)
	}
	return out, rows.Err()
}

func (s *Store) DeleteStudent(id int64) error {
	_, err := s.db.Exec(`DELETE FROM students WHERE id = ?`, id)
	return err
}

// ---- events ----

// EventInput is what an admin enters for a new event.
type EventInput struct {
	Name    string
	Date    string // YYYY-MM-DD
	Tagline string
	Venue   string
	Stamp   string // built-in stamp design key, or "" to use the uploaded SVG
}

// CreateEvent stores an event. It needs a built-in stamp design, an uploaded
// SVG badge, or both (the stamp design wins on the passport).
func (s *Store) CreateEvent(in EventInput, svg []byte) (*Event, error) {
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" {
		return nil, errors.New("event name is required")
	}
	if _, err := time.Parse("2006-01-02", in.Date); err != nil {
		return nil, errors.New("event date must be YYYY-MM-DD")
	}
	if strings.TrimSpace(in.Venue) == "" {
		return nil, errors.New("venue is required")
	}
	if in.Stamp == "" && len(svg) == 0 {
		return nil, errors.New("choose a stamp design or upload an SVG badge")
	}
	if svg == nil {
		svg = []byte{}
	}
	res, err := s.db.Exec(`INSERT INTO events(name, event_date, tagline, venue, stamp, badge_svg) VALUES(?, ?, ?, ?, ?, ?)`,
		in.Name, in.Date, strings.TrimSpace(in.Tagline), strings.TrimSpace(in.Venue), in.Stamp, svg)
	if err != nil {
		return nil, err
	}
	id, _ := res.LastInsertId()
	return s.EventByID(id)
}

const eventCols = `e.id, e.name, e.event_date, e.tagline, e.venue, e.stamp, length(e.badge_svg) > 0, e.created_at`

func scanEvent(row rowScanner, extra ...any) (*Event, error) {
	var e Event
	dest := append([]any{&e.ID, &e.Name, &e.EventDate, &e.Tagline, &e.Venue, &e.Stamp, &e.HasBadge, &e.CreatedAt}, extra...)
	err := row.Scan(dest...)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &e, err
}

func (s *Store) EventByID(id int64) (*Event, error) {
	return scanEvent(s.db.QueryRow(`SELECT `+eventCols+` FROM events e WHERE e.id = ?`, id))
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
		SELECT ` + eventCols + `, COUNT(a.student_id)
		FROM events e LEFT JOIN attendance a ON a.event_id = e.id
		GROUP BY e.id ORDER BY e.event_date DESC, e.id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Event
	for rows.Next() {
		var n int
		e, err := scanEvent(rows, &n)
		if err != nil {
			return nil, err
		}
		e.AttendeeCount = n
		out = append(out, *e)
	}
	return out, rows.Err()
}

func (s *Store) DeleteEvent(id int64) error {
	_, err := s.db.Exec(`DELETE FROM events WHERE id = ?`, id)
	return err
}

// ---- attendance ----

// Award stamps the event into the student's current passport, recording
// which admin verified it. It returns false if the student already had it
// (scanning twice is harmless and keeps the original verifier).
func (s *Store) Award(studentID, eventID int64, verifiedBy string) (bool, error) {
	p, err := s.CurrentPassport(studentID)
	if err != nil {
		return false, err
	}
	res, err := s.db.Exec(`INSERT OR IGNORE INTO attendance(student_id, event_id, verified_by, passport_id) VALUES(?, ?, ?, ?)`, studentID, eventID, verifiedBy, p.ID)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

// Stamps returns all of the student's stamps, in every passport, in the
// order they were earned.
func (s *Store) Stamps(studentID int64) ([]Stamp, error) {
	return s.stamps(`a.student_id = ?`, studentID)
}

// PassportStamps returns the stamps in one passport, in the order earned.
func (s *Store) PassportStamps(passportID int64) ([]Stamp, error) {
	return s.stamps(`a.passport_id = ?`, passportID)
}

func (s *Store) stamps(where string, arg int64) ([]Stamp, error) {
	rows, err := s.db.Query(`
		SELECT `+eventCols+`, a.scanned_at, a.verified_by
		FROM attendance a JOIN events e ON e.id = a.event_id
		WHERE `+where+`
		ORDER BY a.scanned_at, e.id`, arg)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Stamp
	for rows.Next() {
		var at time.Time
		var by string
		e, err := scanEvent(rows, &at, &by)
		if err != nil {
			return nil, err
		}
		out = append(out, Stamp{Event: *e, ScannedAt: at, VerifiedBy: by})
	}
	return out, rows.Err()
}
