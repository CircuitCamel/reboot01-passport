package server

import (
	"fmt"
	"time"

	"github.com/CircuitCamel/reboot01-passport/internal/store"
)

// The JSON shapes of the API's resources. Dates are YYYY-MM-DD and times
// RFC 3339. A student's token (what their QR code holds) is never sent.

type studentJSON struct {
	ID         int64     `json:"id"`
	Name       string    `json:"name"`      // display name, title case
	FullName   string    `json:"full_name"` // as entered or from reboot01
	GivenName  string    `json:"given_name"`
	FirstName  string    `json:"first_name"` // from the Reboot ID API ("" until looked up)
	LastName   string    `json:"last_name"`
	Login      string    `json:"login"` // reboot01 username
	Cohort     string    `json:"cohort"`
	RebootID   *int64    `json:"reboot_id"`   // null until looked up
	PassportNo string    `json:"passport_no"` // current passport, R01-000000
	Stamps     int       `json:"stamps"`      // in all their passports
	CreatedAt  time.Time `json:"created_at"`
	QRURL      string    `json:"qr_url"`
}

func toStudent(st *store.Student, qrURL string) studentJSON {
	out := studentJSON{
		ID:         st.ID,
		Name:       st.DisplayName(),
		FullName:   st.Name,
		GivenName:  st.GivenName(),
		FirstName:  st.FirstName,
		LastName:   st.LastName,
		Login:      st.StudentCode,
		Cohort:     st.Cohort,
		PassportNo: passportNumber(st.PassportNo),
		Stamps:     st.StampCount,
		CreatedAt:  st.CreatedAt.UTC(),
		QRURL:      qrURL,
	}
	if st.RebootID > 0 {
		id := st.RebootID
		out.RebootID = &id
	}
	return out
}

func adminStudent(st *store.Student) studentJSON {
	return toStudent(st, fmt.Sprintf("/api/admin/students/%d/qr.png", st.ID))
}

type eventJSON struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	Date      string `json:"date"`
	Tagline   string `json:"tagline"`
	Venue     string `json:"venue"`
	Stamp     string `json:"stamp"` // built-in design key, "" for an uploaded SVG
	Attendees int    `json:"attendees"`
	BadgeURL  string `json:"badge_url"`
}

func toEvent(e *store.Event) eventJSON {
	return eventJSON{
		ID: e.ID, Name: e.Name, Date: e.EventDate, Tagline: e.Tagline, Venue: e.Venue,
		Stamp: e.Stamp, Attendees: e.AttendeeCount, BadgeURL: badgeURL(e.ID),
	}
}

// editionJSON is one year's passports (every student gets one per edition).
type editionJSON struct {
	ID        int64  `json:"id"`
	Year      int    `json:"year"`
	IssuedOn  string `json:"issued_on"`
	ExpiresOn string `json:"expires_on"`
	Current   bool   `json:"current"`
	Passports int    `json:"passports"`
	Stamps    int    `json:"stamps"`
}

func toEdition(e *store.Edition) *editionJSON {
	if e == nil {
		return nil
	}
	return &editionJSON{
		ID: e.ID, Year: e.Year(), IssuedOn: e.IssuedOn, ExpiresOn: e.ExpiresOn,
		Current: e.Current, Passports: e.Passports, Stamps: e.Stamps,
	}
}

// passportJSON is one of a student's passports (the current one, or an
// earlier one on their shelf).
type passportJSON struct {
	ID         int64  `json:"id"`
	PassportNo string `json:"passport_no"`
	Year       int    `json:"year"`
	IssuedOn   string `json:"issued_on"`
	ExpiresOn  string `json:"expires_on"`
	Current    bool   `json:"current"`
	Stamps     int    `json:"stamps"`
	URL        string `json:"url"`
}

func toPassport(p *store.Passport) passportJSON {
	return passportJSON{
		ID:         p.ID,
		PassportNo: passportNumber(p.No),
		Year:       p.Year(),
		IssuedOn:   p.IssuedAt.Format(isoDate),
		ExpiresOn:  p.ExpiresOn,
		Current:    p.Current,
		Stamps:     p.StampCount,
		URL:        fmt.Sprintf("/api/me/passports/%d", p.ID),
	}
}
