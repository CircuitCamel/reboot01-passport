package server

import (
	"bytes"
	"embed"
	"fmt"
	"html/template"
	"strings"
	"time"
	"unicode"

	"github.com/CircuitCamel/reboot01-passport/internal/store"
)

// ---- stamp designs ----

// StampDesign is a built-in stamp. Its artwork lives in its own template,
// stamps/<Key>.html (defines "stamp/<Key>" and "stamp-icon/<Key>").
type StampDesign struct {
	Key     string `json:"key"`
	Name    string `json:"name"`    // suggested event name
	Tagline string `json:"tagline"` // used when the event has no tagline of its own
	Code    string `json:"code"`    // two letters, used in the stamp number
	Ink     string `json:"ink"`     // stamp colour
}

var stampDesigns = []StampDesign{
	{"piscine-go", "Piscine Go", "Intensive Go bootcamp", "PG", "#0E7490"},
	{"hackathon", "Hackathon", "Team build sprint", "HK", "#C2410C"},
	{"piscine-js", "Piscine JS", "JavaScript intensive", "PJ", "#854D0E"},
	{"game-jam", "Game Jam", "Make a game against the clock", "GJ", "#6D28D9"},
	{"tech-talk", "Tech Talk", "Talk and Q&A with guest speakers", "TT", "#1D4ED8"},
	{"demo-day", "Demo Day", "Student project showcase", "DD", "#BE185D"},
	{"national-day", "National Day", "Celebrating Bahrain's National Day", "ND", "#B91C1C"},
	{"movie-night", "Movie Night", "Screening night with the cohort", "MN", "#1F2937"},
	{"winter-gathering", "Winter Gathering", "Outdoor winter evening together", "WG", "#0369A1"},
	{"ghabga", "Ghabga", "Ramadan night gathering", "GB", "#15803D"},
}

func stampDesign(key string) (StampDesign, bool) {
	for _, d := range stampDesigns {
		if d.Key == key {
			return d, true
		}
	}
	return StampDesign{}, false
}

//go:embed stamps/*.html
var stampFiles embed.FS

// stampTemplates renders the built-in stamps' artwork as SVG.
type stampTemplates struct{ t *template.Template }

func loadStamps() (stampTemplates, error) {
	t, err := template.New("stamps").ParseFS(stampFiles, "stamps/*.html")
	if err != nil {
		return stampTemplates{}, fmt.Errorf("stamp templates: %w", err)
	}
	for _, d := range stampDesigns {
		if t.Lookup("stamp/"+d.Key) == nil || t.Lookup("stamp-icon/"+d.Key) == nil {
			return stampTemplates{}, fmt.Errorf("stamp design %q has no stamps/%s.html", d.Key, d.Key)
		}
	}
	return stampTemplates{t}, nil
}

// render is a built-in stamp's SVG for the given DD.MM.YYYY date.
func (st stampTemplates) render(kind, date string) ([]byte, error) {
	var b bytes.Buffer
	err := st.t.ExecuteTemplate(&b, "stamp/"+kind, struct{ Date string }{date})
	return b.Bytes(), err
}

// icon is a built-in stamp's small list icon.
func (st stampTemplates) icon(kind string) ([]byte, error) {
	var b bytes.Buffer
	err := st.t.ExecuteTemplate(&b, "stamp-icon/"+kind, nil)
	return b.Bytes(), err
}

// ---- view model for /api/me/passport ----
//
// The passport is laid out here, page by page, so every frontend shows the
// same pages, numbers and stamp serials. Dates in it are as printed
// (DD.MM.YYYY).

// IDView is everything printed on the ID page.
type IDView struct {
	Surname    string    `json:"surname"`
	GivenNames string    `json:"given_names"`
	Login      string    `json:"login"`
	Cohort     string    `json:"cohort"`
	RebootID   string    `json:"reboot_id"`   // internal Reboot id, "—" if unknown
	Issued     string    `json:"issued"`      // DD.MM.YYYY
	Expires    string    `json:"expires"`     // DD.MM.YYYY
	PassportNo string    `json:"passport_no"` // R01-000000
	Year       int       `json:"year"`        // the passport's year (when it expires)
	Archived   bool      `json:"archived"`    // an earlier passport, on the shelf
	MRZ        [2]string `json:"mrz"`         // machine readable zone, 2 lines of 44
}

// StampView is one stamp in the passport.
type StampView struct {
	EventID    int64  `json:"event_id"`
	Name       string `json:"name"`
	Tagline    string `json:"tagline"`
	Date       string `json:"date"` // DD.MM.YYYY
	Venue      string `json:"venue"`
	VerifiedBy string `json:"verified_by"`
	Kind       string `json:"kind"` // built-in stamp key, "" for an uploaded SVG
	Ink        string `json:"ink"`
	Serial     string `json:"serial"`
	PageLabel  string `json:"page"`
	Spread     int    `json:"spread"`
	BadgeURL   string `json:"badge_url"`
}

// PageView is one stamp page: a stamp, or empty (Stamp == nil).
type PageView struct {
	Number   int        `json:"number"`
	Label    string     `json:"label"`
	Stamp    *StampView `json:"stamp"`
	Archived bool       `json:"archived"` // empty pages of an expired passport stay unused
}

// SpreadView is what is shown at once: the cover, the inside cover + ID
// page, or two facing stamp pages.
type SpreadView struct {
	Index int       `json:"index"`
	Label string    `json:"label"`
	Kind  string    `json:"kind"` // "cover", "intro" or "pages"
	Left  *PageView `json:"left,omitempty"`
	Right *PageView `json:"right,omitempty"`
}

type PassportView struct {
	ID      IDView       `json:"id_page"`
	Spreads []SpreadView `json:"spreads"`
	Stamps  []*StampView `json:"stamps"`
}

func badgeURL(eventID int64) string { return fmt.Sprintf("/api/badges/%d.svg", eventID) }

const notSet = "—"

func orDash(s string) string {
	if strings.TrimSpace(s) == "" {
		return notSet
	}
	return s
}

func passportNumber(n int64) string { return fmt.Sprintf("R01-%06d", n) }

func buildPassportView(st *store.Student, p *store.Passport, stamps []store.Stamp) PassportView {
	surname, given := st.Names()
	rebootID := notSet
	if st.RebootID > 0 {
		rebootID = fmt.Sprint(st.RebootID)
	}
	v := PassportView{Stamps: []*StampView{}, ID: IDView{
		RebootID:   rebootID,
		Surname:    orDash(surname),
		GivenNames: orDash(given),
		Login:      st.StudentCode,
		Cohort:     orDash(st.Cohort),
		Issued:     p.IssuedAt.Format("02.01.2006"),
		Expires:    dmy(p.ExpiresOn),
		PassportNo: passportNumber(p.No),
		Year:       p.Year(),
		Archived:   !p.Current,
	}}
	v.ID.MRZ[0], v.ID.MRZ[1] = mrzLines(surname, given, p.No, st.StudentCode, p.ExpiresOn)

	// Stamp pages start at p. 02, one per event in the order earned. Pad with
	// empty pages so the last spread is full and there is always at least one
	// free page for the next stamp (an expired passport only fills the spread).
	pages := make([]*PageView, 0, len(stamps)+2)
	for i, s := range stamps {
		n := i + 2
		sv := &StampView{
			EventID:    s.ID,
			Name:       s.Name,
			Tagline:    s.Tagline,
			Date:       dmy(s.EventDate),
			Venue:      orDash(s.Venue),
			VerifiedBy: s.VerifiedBy,
			Ink:        "#14202E",
			PageLabel:  fmt.Sprintf("%02d", n),
			BadgeURL:   badgeURL(s.ID),
		}
		code := initials(s.Name)
		if d, ok := stampDesign(s.Stamp); ok {
			sv.Kind, sv.Ink, code = d.Key, d.Ink, d.Code
			if sv.Tagline == "" {
				sv.Tagline = d.Tagline
			}
		}
		sv.Serial = fmt.Sprintf("R01-%s-%04d", code, n)
		pages = append(pages, &PageView{Number: n, Label: sv.PageLabel, Stamp: sv})
		v.Stamps = append(v.Stamps, sv)
	}
	empties := 2
	if len(stamps)%2 == 1 {
		empties = 1
	} else if !p.Current && len(stamps) > 0 {
		empties = 0
	}
	for i := 0; i < empties; i++ {
		n := len(pages) + 2
		pages = append(pages, &PageView{Number: n, Label: fmt.Sprintf("%02d", n), Archived: !p.Current})
	}

	v.Spreads = []SpreadView{
		{Index: 0, Label: "Cover", Kind: "cover"},
		{Index: 1, Label: "Inside cover · ID page", Kind: "intro"},
	}
	for i := 0; i < len(pages); i += 2 {
		sp := SpreadView{
			Index: len(v.Spreads),
			Label: fmt.Sprintf("Pages %d–%d", pages[i].Number, pages[i+1].Number),
			Kind:  "pages",
			Left:  pages[i],
			Right: pages[i+1],
		}
		for _, p := range []*PageView{sp.Left, sp.Right} {
			if p.Stamp != nil {
				p.Stamp.Spread = sp.Index
			}
		}
		v.Spreads = append(v.Spreads, sp)
	}
	return v
}

// initials gives a two-letter code for events without a built-in stamp.
func initials(name string) string {
	var out []rune
	for _, w := range strings.Fields(name) {
		for _, r := range w {
			if r < unicode.MaxASCII && (unicode.IsLetter(r) || unicode.IsDigit(r)) {
				out = append(out, unicode.ToUpper(r))
				break
			}
		}
		if len(out) == 2 {
			break
		}
	}
	for len(out) < 2 {
		out = append(out, 'X')
	}
	return string(out)
}

// ---- machine readable zone (ICAO 9303 TD3 layout: 2 lines of 44) ----

func mrzText(s string, n int) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(s) {
		switch {
		case r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
			b.WriteRune(r)
		default: // spaces, punctuation and non-Latin letters become fillers
			b.WriteRune('<')
		}
	}
	return mrzPad(b.String(), n)
}

func mrzPad(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s + strings.Repeat("<", n-len(s))
}

// mrzCheck is the ICAO 7-3-1 check digit.
func mrzCheck(s string) string {
	weights := []int{7, 3, 1}
	sum := 0
	for i, r := range s {
		v := 0
		switch {
		case r >= '0' && r <= '9':
			v = int(r - '0')
		case r >= 'A' && r <= 'Z':
			v = int(r-'A') + 10
		}
		sum += v * weights[i%3]
	}
	return fmt.Sprint(sum % 10)
}

func mrzLines(surname, given string, passportNo int64, login, expiresOn string) (string, string) {
	names := mrzText(surname, 39)
	if given != "" {
		names = mrzPad(strings.TrimRight(mrzText(surname, 39), "<")+"<<"+strings.TrimRight(mrzText(given, 39), "<"), 39)
	}
	line1 := "PE" + "BHR" + names

	doc := fmt.Sprintf("R01%06d", passportNo%1000000)
	dob, expiry := "<<<<<<", "<<<<<<" // date of birth is not recorded
	if t, err := time.Parse(isoDate, expiresOn); err == nil {
		expiry = t.Format("060102")
	}
	personal := mrzText(login, 14)
	body := doc + mrzCheck(doc) + "BHR" + dob + mrzCheck(dob) + "<" + expiry + mrzCheck(expiry) + personal + mrzCheck(personal)
	composite := doc + mrzCheck(doc) + dob + mrzCheck(dob) + expiry + mrzCheck(expiry) + personal + mrzCheck(personal)
	line2 := body + mrzCheck(composite)
	return line1, line2
}
