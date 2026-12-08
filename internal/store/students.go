package store

import (
	"database/sql"
	"errors"
	"strings"
	"time"
)

type Student struct {
	ID          int64
	PassportNo  int64  // number of their current passport
	Token       string // secret code in their QR
	Name        string
	StudentCode string // reboot01 username
	Cohort      string
	FirstName   string // from the Reboot ID API ("" until looked up)
	LastName    string
	RebootID    int64 // internal Reboot id (0 = unknown)
	CreatedAt   time.Time
	StampCount  int // stamps in all their passports
}

// studentSelect reads a Student; the passport number is that of the newest
// passport.
const studentSelect = `SELECT s.id,
	(SELECT p.passport_no FROM passports p WHERE p.student_id = s.id ORDER BY p.edition_id DESC LIMIT 1),
	s.token, s.name, s.student_code, s.cohort, s.first_name, s.last_name, s.reboot_id, s.created_at,
	(SELECT COUNT(*) FROM attendance a WHERE a.student_id = s.id)
	FROM students s `

type rowScanner interface{ Scan(dest ...any) error }

func scanStudent(row rowScanner) (*Student, error) {
	var st Student
	var no sql.NullInt64
	err := row.Scan(&st.ID, &no, &st.Token, &st.Name, &st.StudentCode, &st.Cohort, &st.FirstName, &st.LastName, &st.RebootID, &st.CreatedAt, &st.StampCount)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	st.PassportNo = no.Int64
	return &st, err
}

// CreateStudent adds a student with a passport in the current edition.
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

	res, err := tx.Exec(`INSERT INTO students(token, name, student_code) VALUES(?, ?, ?)`, NewToken(), name, code)
	if isUniqueErr(err) {
		return nil, ErrDuplicate
	}
	if err != nil {
		return nil, err
	}
	id, _ := res.LastInsertId()
	edition, err := currentEditionID(tx)
	if err != nil {
		return nil, err
	}
	if err := issuePassport(tx, id, edition); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return s.StudentByID(id)
}

func (s *Store) StudentByID(id int64) (*Student, error) {
	return scanStudent(s.db.QueryRow(studentSelect+`WHERE s.id = ?`, id))
}

func (s *Store) StudentByToken(token string) (*Student, error) {
	return scanStudent(s.db.QueryRow(studentSelect+`WHERE s.token = ?`, token))
}

// StudentByCode finds a student by reboot01 username, ignoring case.
func (s *Store) StudentByCode(code string) (*Student, error) {
	return scanStudent(s.db.QueryRow(studentSelect+`WHERE s.student_code = ? COLLATE NOCASE`, strings.TrimSpace(code)))
}

// StudentByPassportNo finds a student by the number of any of their
// passports (#00042 is 42).
func (s *Store) StudentByPassportNo(no int64) (*Student, error) {
	return scanStudent(s.db.QueryRow(studentSelect+`WHERE s.id = (SELECT student_id FROM passports WHERE passport_no = ?)`, no))
}

// StudentForGitea returns the student for a reboot01 account: the one already
// linked to it, else the imported student with that username (now linked),
// else a new student.
func (s *Store) StudentForGitea(sub, username, name string) (*Student, error) {
	sub, username, name = strings.TrimSpace(sub), strings.TrimSpace(username), strings.TrimSpace(name)
	if sub == "" || username == "" {
		return nil, errors.New("reboot01 account is missing an id or username")
	}
	if name == "" {
		name = username
	}
	st, err := scanStudent(s.db.QueryRow(studentSelect+`WHERE s.gitea_sub = ?`, sub))
	if !errors.Is(err, ErrNotFound) {
		return st, err
	}
	st, err = scanStudent(s.db.QueryRow(studentSelect+`WHERE s.student_code = ? COLLATE NOCASE AND s.gitea_sub IS NULL`, username))
	if errors.Is(err, ErrNotFound) {
		st, err = s.CreateStudent(name, username)
		if errors.Is(err, ErrDuplicate) {
			return nil, errors.New("username " + username + " is already linked to a different reboot01 account")
		}
	}
	if err != nil {
		return nil, err
	}
	_, err = s.db.Exec(`UPDATE students SET gitea_sub = ? WHERE id = ?`, sub, st.ID)
	return st, err
}

// ApplyRebootProfile stores what the Reboot ID API knows about a student.
// Empty values never overwrite what is already stored.
func (s *Store) ApplyRebootProfile(id, rebootID int64, firstName, lastName, cohort string) error {
	firstName, lastName, cohort = strings.TrimSpace(firstName), strings.TrimSpace(lastName), strings.TrimSpace(cohort)
	_, err := s.db.Exec(`UPDATE students SET
		reboot_id  = CASE WHEN ? > 0 THEN ? ELSE reboot_id END,
		first_name = CASE WHEN ? <> '' THEN ? ELSE first_name END,
		last_name  = CASE WHEN ? <> '' THEN ? ELSE last_name END,
		cohort     = CASE WHEN ? <> '' THEN ? ELSE cohort END
		WHERE id = ?`,
		rebootID, rebootID, firstName, firstName, lastName, lastName, cohort, cohort, id)
	return err
}

func (s *Store) SetStudentCohort(id int64, cohort string) error {
	_, err := s.db.Exec(`UPDATE students SET cohort = ? WHERE id = ?`, strings.TrimSpace(cohort), id)
	return err
}

// ListStudents returns every student, by name, with their stamp count.
func (s *Store) ListStudents() ([]Student, error) {
	rows, err := s.db.Query(studentSelect + `ORDER BY s.name COLLATE NOCASE`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Student
	for rows.Next() {
		st, err := scanStudent(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *st)
	}
	return out, rows.Err()
}

func (s *Store) DeleteStudent(id int64) error {
	_, err := s.db.Exec(`DELETE FROM students WHERE id = ?`, id)
	return err
}
