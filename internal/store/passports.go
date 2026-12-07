package store

import (
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// Yearly passports. Passports are issued in editions: every student holds one
// passport per edition, and the newest edition is the current one. When the
// current edition expires (31 December), a new edition is issued to every
// student on 1 January; the old passports, with their stamps, stay on the
// student's shelf. Stamps belong to the passport that was current when the
// student was scanned.

// FirstPassportExpiry is when the first passports expire.
const FirstPassportExpiry = "2027-12-31"

const isoDate = "2006-01-02"

// Edition is one year's issue of passports.
type Edition struct {
	ID        int64
	IssuedOn  string // YYYY-MM-DD
	ExpiresOn string // YYYY-MM-DD
	Current   bool
	Passports int
	Stamps    int
}

// Year is the passports' year: the year they expire.
func (e Edition) Year() int { return yearOf(e.ExpiresOn) }

// Passport is one student's passport in one edition.
type Passport struct {
	ID         int64
	No         int64
	IssuedAt   time.Time
	ExpiresOn  string // YYYY-MM-DD, from the edition
	Current    bool
	StampCount int
}

func (p Passport) Year() int { return yearOf(p.ExpiresOn) }

func yearOf(iso string) int {
	t, err := time.Parse(isoDate, iso)
	if err != nil {
		return 0
	}
	return t.Year()
}

// EndOfYear is 31 December of t's year, as YYYY-MM-DD.
func EndOfYear(t time.Time) string { return fmt.Sprintf("%d-12-31", t.Year()) }

func currentEditionID(tx *sql.Tx) (int64, error) {
	var id int64
	err := tx.QueryRow(`SELECT MAX(id) FROM editions`).Scan(&id)
	return id, err
}

// issuePassport gives the student a new passport in the edition. Numbers come
// from a counter so they are never reused, even after a student is deleted.
func issuePassport(tx *sql.Tx, studentID, editionID int64) error {
	var no int64
	err := tx.QueryRow(`SELECT CAST(value AS INTEGER) FROM settings WHERE key = 'next_passport_no'`).Scan(&no)
	if errors.Is(err, sql.ErrNoRows) {
		err = tx.QueryRow(`SELECT COALESCE(MAX(passport_no) + 1, 0) FROM passports`).Scan(&no)
	}
	if err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT OR REPLACE INTO settings(key, value) VALUES('next_passport_no', ?)`, no+1); err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT INTO passports(student_id, edition_id, passport_no) VALUES(?, ?, ?)`, studentID, editionID, no)
	return err
}

const editionSelect = `SELECT e.id, e.issued_on, e.expires_on, e.id = (SELECT MAX(id) FROM editions),
	(SELECT COUNT(*) FROM passports p WHERE p.edition_id = e.id),
	(SELECT COUNT(*) FROM attendance a JOIN passports p ON p.id = a.passport_id WHERE p.edition_id = e.id)
	FROM editions e `

func scanEdition(row rowScanner) (*Edition, error) {
	var e Edition
	err := row.Scan(&e.ID, &e.IssuedOn, &e.ExpiresOn, &e.Current, &e.Passports, &e.Stamps)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &e, err
}

// CurrentEdition is the edition passports are being stamped in now.
func (s *Store) CurrentEdition() (*Edition, error) {
	return scanEdition(s.db.QueryRow(editionSelect + `ORDER BY e.id DESC LIMIT 1`))
}

// ListEditions returns every edition, newest (current) first.
func (s *Store) ListEditions() ([]Edition, error) {
	rows, err := s.db.Query(editionSelect + `ORDER BY e.id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Edition
	for rows.Next() {
		e, err := scanEdition(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *e)
	}
	return out, rows.Err()
}

// SetCurrentExpiry changes when the current passports expire.
func (s *Store) SetCurrentExpiry(expiresOn string) error {
	cur, err := s.CurrentEdition()
	if err != nil {
		return err
	}
	if _, err := time.Parse(isoDate, expiresOn); err != nil {
		return errors.New("expiry date must be YYYY-MM-DD")
	}
	if expiresOn < cur.IssuedOn {
		issued, _ := time.Parse(isoDate, cur.IssuedOn)
		return fmt.Errorf("the expiry date can't be before the passports were issued (%s)", issued.Format("02.01.2006"))
	}
	_, err = s.db.Exec(`UPDATE editions SET expires_on = ? WHERE id = ?`, expiresOn, cur.ID)
	return err
}

// IssuePassports starts a new edition: every student gets a new, empty
// passport with a new number, valid from issuedOn until expiresOn. The
// previous passports end the day before (if they hadn't already, and never
// before they were issued) and stay on the shelf with their stamps.
func (s *Store) IssuePassports(issuedOn, expiresOn string) (*Edition, error) {
	from, err := time.Parse(isoDate, issuedOn)
	if err != nil {
		return nil, errors.New("issue date must be YYYY-MM-DD")
	}
	if _, err := time.Parse(isoDate, expiresOn); err != nil {
		return nil, errors.New("expiry date must be YYYY-MM-DD")
	}
	if expiresOn <= issuedOn {
		return nil, errors.New("the new passports must expire after today")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	prev, err := currentEditionID(tx)
	if err != nil {
		return nil, err
	}
	dayBefore := from.AddDate(0, 0, -1).Format(isoDate)
	if _, err := tx.Exec(`UPDATE editions SET expires_on = MAX(issued_on, ?) WHERE id = ? AND expires_on > ?`, dayBefore, prev, dayBefore); err != nil {
		return nil, err
	}
	res, err := tx.Exec(`INSERT INTO editions(issued_on, expires_on) VALUES(?, ?)`, issuedOn, expiresOn)
	if err != nil {
		return nil, err
	}
	edition, _ := res.LastInsertId()

	var students []int64
	rows, err := tx.Query(`SELECT id FROM students ORDER BY id`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		students = append(students, id)
	}
	rows.Close()
	for _, id := range students {
		if err := issuePassport(tx, id, edition); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return s.CurrentEdition()
}

// RenewIfExpired issues new passports once the current ones have expired: on
// 1 January after passports that expire on 31 December, every student gets a
// new passport valid until the end of that year. It returns nil if the
// current passports are still valid on now's date.
func (s *Store) RenewIfExpired(now time.Time) (*Edition, error) {
	cur, err := s.CurrentEdition()
	if err != nil {
		return nil, err
	}
	today := now.Format(isoDate)
	if today <= cur.ExpiresOn {
		return nil, nil
	}
	return s.IssuePassports(today, EndOfYear(now))
}

const passportSelect = `SELECT p.id, p.passport_no, p.issued_at, e.expires_on,
	p.edition_id = (SELECT MAX(id) FROM editions),
	(SELECT COUNT(*) FROM attendance a WHERE a.passport_id = p.id)
	FROM passports p JOIN editions e ON e.id = p.edition_id `

func scanPassport(row rowScanner) (*Passport, error) {
	var p Passport
	err := row.Scan(&p.ID, &p.No, &p.IssuedAt, &p.ExpiresOn, &p.Current, &p.StampCount)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &p, err
}

// CurrentPassport returns the student's passport in the current edition.
func (s *Store) CurrentPassport(studentID int64) (*Passport, error) {
	return scanPassport(s.db.QueryRow(passportSelect+`WHERE p.student_id = ? AND p.edition_id = (SELECT MAX(id) FROM editions)`, studentID))
}

// StudentPassports lists the student's passports, newest first.
func (s *Store) StudentPassports(studentID int64) ([]Passport, error) {
	rows, err := s.db.Query(passportSelect+`WHERE p.student_id = ? ORDER BY p.edition_id DESC`, studentID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Passport
	for rows.Next() {
		p, err := scanPassport(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *p)
	}
	return out, rows.Err()
}

// PassportByID returns one of the student's passports (ErrNotFound if it
// belongs to someone else).
func (s *Store) PassportByID(studentID, id int64) (*Passport, error) {
	return scanPassport(s.db.QueryRow(passportSelect+`WHERE p.id = ? AND p.student_id = ?`, id, studentID))
}
