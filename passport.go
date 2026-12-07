package main

import (
	"bytes"
	"fmt"
	"html/template"
	"strings"
	"time"
	"unicode"
)

// ---- stamp designs ----

// StampDesign is a built-in stamp. Its artwork lives in its own template,
// templates/stamps/<Key>.html (defines "stamp/<Key>" and "stamp-icon/<Key>").
type StampDesign struct {
	Key     string
	Name    string // suggested event name
	Tagline string // used when the event has no tagline of its own
	Code    string // two letters, used in the stamp number
	Ink     string // stamp colour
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

// renderStamp renders a built-in stamp's SVG for the given DD.MM.YYYY date.
func (a *App) renderStamp(kind, date string) (template.HTML, error) {
	return a.renderStampTemplate("stamp/"+kind, date)
}

// renderStampIcon renders a built-in stamp's small list icon.
func (a *App) renderStampIcon(kind string) (template.HTML, error) {
	return a.renderStampTemplate("stamp-icon/"+kind, "")
}

func (a *App) renderStampTemplate(name, date string) (template.HTML, error) {
	var b bytes.Buffer
	if err := a.stamps.ExecuteTemplate(&b, name, struct{ Date string }{date}); err != nil {
		return "", err
	}
	return template.HTML(b.String()), nil
}

// ---- view model for /jawaz ----

// IDView is everything printed on the ID page.
type IDView struct {
	Surname, GivenNames, Login, Cohort string
	RebootID                           string // internal Reboot id, "—" if unknown
	Issued                             string // DD.MM.YYYY
	Expires                            string // DD.MM.YYYY
	PassportNo                         string // R01-000000
	Year                               int    // the passport's year (when it expires)
	Archived                           bool   // an earlier passport, on the shelf
	MRZ1, MRZ2                         string
}

// StampView is one stamp in the passport.
type StampView struct {
	EventID    int64
	Name       string
	Tagline    string
	Date       string // DD.MM.YYYY
	Venue      string
	VerifiedBy string
	Kind       string // built-in stamp key, "" for an uploaded SVG
	Ink        string
	Serial     string
	Page       int
	PageLabel  string
	Spread     int
}

// PageView is one stamp page: a stamp, or empty (Stamp == nil).
type PageView struct {
	Number   int
	Label    string
	Stamp    *StampView
	Archived bool // empty pages of an expired passport stay unused
}

// SpreadView is what is shown at once: the cover, the inside cover + ID
// page, or two facing stamp pages.
type SpreadView struct {
	Index       int
	Label       string
	Kind        string // "cover", "intro" or "pages"
	Left, Right *PageView
}

type PassportView struct {
	ID      IDView
	Spreads []SpreadView
	Stamps  []*StampView
}

// ShelfItem is an earlier passport on the student's shelf.
type ShelfItem struct {
	ID         int64
	Year       int
	PassportNo string
	Issued     string // DD.MM.YYYY
	Expired    string // DD.MM.YYYY
	Stamps     int
}

func shelfItems(passports []Passport) []ShelfItem {
	var out []ShelfItem
	for _, p := range passports {
		if p.Current {
			continue
		}
		out = append(out, ShelfItem{
			ID:         p.ID,
			Year:       p.Year(),
			PassportNo: passportNumber(p.No),
			Issued:     p.IssuedAt.Format("02.01.2006"),
			Expired:    dmy(p.ExpiresOn),
			Stamps:     p.StampCount,
		})
	}
	return out
}

const notSet = "—"

func orDash(s string) string {
	if strings.TrimSpace(s) == "" {
		return notSet
	}
	return s
}

// dmy turns YYYY-MM-DD into DD.MM.YYYY.
func dmy(iso string) string {
	t, err := time.Parse("2006-01-02", iso)
	if err != nil {
		return iso
	}
	return t.Format("02.01.2006")
}

// surnameParticles stay attached to the family name ("Al Khalifa", "bin Rashid").
var surnameParticles = map[string]bool{
	"al": true, "el": true, "bin": true, "bint": true, "ibn": true, "abu": true, "bu": true,
	"van": true, "von": true, "de": true, "del": true, "della": true, "der": true, "di": true, "da": true, "du": true, "le": true, "la": true,
}

// splitName guesses surname and given names from a full name: the last word
// is the surname, together with any particles just before it. There is always
// at least one given name when the name has two or more words.
func splitName(full string) (surname, given string) {
	parts := strings.Fields(full)
	switch len(parts) {
	case 0:
		return "", ""
	case 1:
		return parts[0], ""
	}
	cut := len(parts) - 1
	for cut > 1 && surnameParticles[strings.ToLower(parts[cut-1])] {
		cut--
	}
	return strings.Join(parts[cut:], " "), strings.Join(parts[:cut], " ")
}

func passportNumber(n int64) string { return fmt.Sprintf("R01-%06d", n) }

func buildPassportView(st *Student, p *Passport, stamps []Stamp) PassportView {
	// Names from the Reboot ID API when known, else guessed from the full name.
	surname, given := splitName(titleName(st.Name))
	if st.FirstName != "" || st.LastName != "" {
		surname, given = titleName(st.LastName), titleName(st.FirstName)
	}
	rebootID := notSet
	if st.RebootID > 0 {
		rebootID = fmt.Sprint(st.RebootID)
	}
	v := PassportView{ID: IDView{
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
	v.ID.MRZ1, v.ID.MRZ2 = mrzLines(surname, given, p.No, st.StudentCode, p.ExpiresOn)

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
			Page:       n,
			PageLabel:  fmt.Sprintf("%02d", n),
		}
		if sv.VerifiedBy == "" {
			sv.VerifiedBy = defaultVerifier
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
