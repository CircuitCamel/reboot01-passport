package main

import (
	"database/sql"
	"errors"
	"fmt"
	"log"
	"time"
)

// Yearly passports. Passports are issued in editions: every student holds one
// passport per edition, and the newest edition is the current one. When the
// current edition expires (31 December), a new edition is issued to every
// student automatically on 1 January; the old passports, with their stamps,
// stay on the student's shelf. Stamps belong to the passport that was current
// when the student was scanned.

// firstPassportExpiry is when the first passports (created on upgrade or on a
// fresh database) expire.
const firstPassportExpiry = "2027-12-31"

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

// Year is the passport's year: the year it expires.
func (e Edition) Year() int { return yearOf(e.ExpiresOn) }

// Passport is one student's passport in one edition.
type Passport struct {
	ID         int64
	StudentID  int64
	EditionID  int64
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

// endOfYear is 31 December of t's year.
func endOfYear(t time.Time) string { return fmt.Sprintf("%d-12-31", t.Year()) }

const passportSchema = `
CREATE TABLE IF NOT EXISTS editions (
	id         INTEGER PRIMARY KEY,
	issued_on  TEXT NOT NULL,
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
`

// migratePassports gives databases from before yearly passports their first
// edition: every student's existing passport (same number, same stamps)
// becomes their passport in it.
func (s *Store) migratePassports() error {
	if _, err := s.db.Exec(passportSchema); err != nil {
		return err
	}
	if has, err := s.hasColumn("attendance", "passport_id"); err != nil {
		return err
	} else if !has {
		if _, err := s.db.Exec(`ALTER TABLE attendance ADD COLUMN passport_id INTEGER`); err != nil {
			return err
		}
	}
	if _, err := s.db.Exec(`CREATE INDEX IF NOT EXISTS attendance_passport ON attendance(passport_id)`); err != nil {
		return err
	}

	var editions int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM editions`).Scan(&editions); err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if editions == 0 {
		if _, err := tx.Exec(`INSERT INTO editions(issued_on, expires_on) VALUES(COALESCE((SELECT date(MIN(created_at)) FROM students), date('now')), ?)`, firstPassportExpiry); err != nil {
			return err
		}
	}
	// Students without any passport row (only before this migration) keep
	// their number in the current edition.
	if _, err := tx.Exec(`
		INSERT INTO passports(student_id, edition_id, passport_no, issued_at)
		SELECT s.id, (SELECT MAX(id) FROM editions), s.passport_no, s.created_at
		FROM students s WHERE NOT EXISTS (SELECT 1 FROM passports p WHERE p.student_id = s.id)`); err != nil {
		return err
	}
	if _, err := tx.Exec(`
		UPDATE attendance SET passport_id =
			(SELECT p.id FROM passports p WHERE p.student_id = attendance.student_id ORDER BY p.id LIMIT 1)
		WHERE passport_id IS NULL`); err != nil {
		return err
	}
	return tx.Commit()
}

type execQuerier interface {
	Exec(query string, args ...any) (sql.Result, error)
	QueryRow(query string, args ...any) *sql.Row
}

// nextPassportNo takes the next number from the counter, so numbers are never
// reused, even after a student is deleted.
func nextPassportNo(tx execQuerier) (int64, error) {
	var no int64
	err := tx.QueryRow(`SELECT CAST(value AS INTEGER) FROM settings WHERE key = 'next_passport_no'`).Scan(&no)
	if errors.Is(err, sql.ErrNoRows) {
		err = tx.QueryRow(`SELECT MAX(COALESCE((SELECT MAX(passport_no) + 1 FROM students), 0), COALESCE((SELECT MAX(passport_no) + 1 FROM passports), 0))`).Scan(&no)
	}
	if err != nil {
		return 0, err
	}
	_, err = tx.Exec(`INSERT OR REPLACE INTO settings(key, value) VALUES('next_passport_no', ?)`, no+1)
	return no, err
}

// issuePassport gives the student a new passport in the edition and makes its
// number their current one.
func issuePassport(tx execQuerier, studentID, editionID int64) (int64, error) {
	no, err := nextPassportNo(tx)
	if err != nil {
		return 0, err
	}
	if _, err := tx.Exec(`INSERT INTO passports(student_id, edition_id, passport_no) VALUES(?, ?, ?)`, studentID, editionID, no); err != nil {
		return 0, err
	}
	_, err = tx.Exec(`UPDATE students SET passport_no = ? WHERE id = ?`, no, studentID)
	return no, err
}

func currentEditionID(q execQuerier) (int64, error) {
	var id int64
	err := q.QueryRow(`SELECT MAX(id) FROM editions`).Scan(&id)
	return id, err
}

const editionCols = `e.id, e.issued_on, e.expires_on, e.id = (SELECT MAX(id) FROM editions),
	(SELECT COUNT(*) FROM passports p WHERE p.edition_id = e.id),
	(SELECT COUNT(*) FROM attendance a JOIN passports p ON p.id = a.passport_id WHERE p.edition_id = e.id)`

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
	return scanEdition(s.db.QueryRow(`SELECT ` + editionCols + ` FROM editions e ORDER BY e.id DESC LIMIT 1`))
}

// ListEditions returns every edition, newest first.
func (s *Store) ListEditions() ([]Edition, error) {
	rows, err := s.db.Query(`SELECT ` + editionCols + ` FROM editions e ORDER BY e.id DESC`)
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
		return fmt.Errorf("the expiry date can't be before the passports were issued (%s)", dmy(cur.IssuedOn))
	}
	_, err = s.db.Exec(`UPDATE editions SET expires_on = ? WHERE id = ?`, expiresOn, cur.ID)
	return err
}

// IssuePassports starts a new edition: every student gets a new, empty
// passport with a new number, valid from issuedOn until expiresOn. The
// previous passports end the day before (if they hadn't already) and stay on
// the shelf with their stamps.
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

	rows, err := tx.Query(`SELECT id FROM students ORDER BY passport_no, id`)
	if err != nil {
		return nil, err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, id := range ids {
		if _, err := issuePassport(tx, id, edition); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return s.CurrentEdition()
}

const passportCols = `p.id, p.student_id, p.edition_id, p.passport_no, p.issued_at, e.expires_on,
	p.edition_id = (SELECT MAX(id) FROM editions),
	(SELECT COUNT(*) FROM attendance a WHERE a.passport_id = p.id)`

func scanPassport(row rowScanner) (*Passport, error) {
	var p Passport
	err := row.Scan(&p.ID, &p.StudentID, &p.EditionID, &p.No, &p.IssuedAt, &p.ExpiresOn, &p.Current, &p.StampCount)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &p, err
}

// CurrentPassport returns the student's passport in the current edition,
// issuing one if they don't have it yet.
func (s *Store) CurrentPassport(studentID int64) (*Passport, error) {
	q := `SELECT ` + passportCols + ` FROM passports p JOIN editions e ON e.id = p.edition_id
		WHERE p.student_id = ? AND p.edition_id = (SELECT MAX(id) FROM editions)`
	p, err := scanPassport(s.db.QueryRow(q, studentID))
	if !errors.Is(err, ErrNotFound) {
		return p, err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	ed, err := currentEditionID(tx)
	if err != nil {
		return nil, err
	}
	var exists int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM students WHERE id = ?`, studentID).Scan(&exists); err != nil {
		return nil, err
	}
	if exists == 0 {
		return nil, ErrNotFound
	}
	if _, err := issuePassport(tx, studentID, ed); err != nil && !isUniqueErr(err) {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return scanPassport(s.db.QueryRow(q, studentID))
}

// StudentPassports lists the student's passports, newest first.
func (s *Store) StudentPassports(studentID int64) ([]Passport, error) {
	rows, err := s.db.Query(`SELECT `+passportCols+` FROM passports p JOIN editions e ON e.id = p.edition_id
		WHERE p.student_id = ? ORDER BY p.edition_id DESC`, studentID)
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
	return scanPassport(s.db.QueryRow(`SELECT `+passportCols+` FROM passports p JOIN editions e ON e.id = p.edition_id
		WHERE p.id = ? AND p.student_id = ?`, id, studentID))
}

// ---- automatic renewal ----

// renewPassportsIfExpired issues new passports once the current ones have
// expired: on 1 January after passports that expire on 31 December, every
// student gets a new passport valid until the end of that year.
func (a *App) renewPassportsIfExpired(now time.Time) (*Edition, error) {
	cur, err := a.store.CurrentEdition()
	if err != nil {
		return nil, err
	}
	today := now.Format(isoDate)
	if today <= cur.ExpiresOn {
		return nil, nil
	}
	return a.store.IssuePassports(today, endOfYear(now))
}

// passportCheckEvery is how often the server checks whether passports expired.
const passportCheckEvery = 10 * time.Minute

// keepPassportsCurrent renews passports at startup and whenever they expire.
func (a *App) keepPassportsCurrent(stop <-chan struct{}) {
	check := func() {
		ed, err := a.renewPassportsIfExpired(a.now())
		switch {
		case err != nil:
			log.Printf("passport renewal: %v", err)
		case ed != nil:
			log.Printf("passport renewal: issued %d new passports, valid until %s", ed.Passports, dmy(ed.ExpiresOn))
		}
	}
	check()
	t := time.NewTicker(passportCheckEvery)
	defer t.Stop()
	for {
		select {
		case <-t.C:
			check()
		case <-stop:
			return
		}
	}
}
