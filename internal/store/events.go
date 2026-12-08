package store

import (
	"database/sql"
	"errors"
	"strings"
	"time"
)

type Event struct {
	ID            int64
	Name          string
	EventDate     string // YYYY-MM-DD
	Tagline       string
	Venue         string
	Stamp         string // built-in stamp design key ("" = uploaded SVG badge)
	AttendeeCount int
}

// EventInput is what an admin enters for a new event.
type EventInput struct {
	Name    string
	Date    string // YYYY-MM-DD
	Tagline string
	Venue   string
	Stamp   string // built-in stamp design key, or "" to use the uploaded SVG
}

// Stamp is an event a student attended: one page in their passport.
type Stamp struct {
	Event
	VerifiedBy string // the admin who scanned the student in
}

const eventSelect = `SELECT e.id, e.name, e.event_date, e.tagline, e.venue, e.stamp,
	(SELECT COUNT(*) FROM attendance a WHERE a.event_id = e.id)
	FROM events e `

func scanEvent(row rowScanner) (*Event, error) {
	var e Event
	err := row.Scan(&e.ID, &e.Name, &e.EventDate, &e.Tagline, &e.Venue, &e.Stamp, &e.AttendeeCount)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &e, err
}

// CreateEvent stores an event. It needs a built-in stamp design, an uploaded
// SVG badge, or both (the stamp design wins on the passport).
func (s *Store) CreateEvent(in EventInput, svg []byte) (*Event, error) {
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" {
		return nil, errors.New("event name is required")
	}
	if _, err := time.Parse(isoDate, in.Date); err != nil {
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

func (s *Store) EventByID(id int64) (*Event, error) {
	return scanEvent(s.db.QueryRow(eventSelect+`WHERE e.id = ?`, id))
}

// BadgeSVG returns the event's uploaded badge (empty if it uses a stamp design).
func (s *Store) BadgeSVG(eventID int64) ([]byte, error) {
	var b []byte
	err := s.db.QueryRow(`SELECT badge_svg FROM events WHERE id = ?`, eventID).Scan(&b)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return b, err
}

// ListEvents returns every event, newest first.
func (s *Store) ListEvents() ([]Event, error) {
	rows, err := s.db.Query(eventSelect + `ORDER BY e.event_date DESC, e.id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Event
	for rows.Next() {
		e, err := scanEvent(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *e)
	}
	return out, rows.Err()
}

// DeleteEvent deletes the event and its stamps from every passport.
func (s *Store) DeleteEvent(id int64) error {
	_, err := s.db.Exec(`DELETE FROM events WHERE id = ?`, id)
	return err
}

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

// Stamps returns the stamps in one passport, in the order they were earned.
func (s *Store) Stamps(passportID int64) ([]Stamp, error) {
	rows, err := s.db.Query(`
		SELECT e.id, e.name, e.event_date, e.tagline, e.venue, e.stamp, a.verified_by
		FROM attendance a JOIN events e ON e.id = a.event_id
		WHERE a.passport_id = ?
		ORDER BY a.scanned_at, e.id`, passportID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Stamp
	for rows.Next() {
		var st Stamp
		e := &st.Event
		if err := rows.Scan(&e.ID, &e.Name, &e.EventDate, &e.Tagline, &e.Venue, &e.Stamp, &st.VerifiedBy); err != nil {
			return nil, err
		}
		out = append(out, st)
	}
	return out, rows.Err()
}
