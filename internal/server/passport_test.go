package server

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/CircuitCamel/reboot01-passport/internal/store"
)

func mkStamps(kinds ...string) []store.Stamp {
	var out []store.Stamp
	for i, k := range kinds {
		out = append(out, store.Stamp{Event: store.Event{ID: int64(i + 1), Name: "Event " + k, EventDate: "2026-12-05", Stamp: k}, VerifiedBy: store.DefaultVerifier})
	}
	return out
}

func TestPassportSpreads(t *testing.T) {
	st := &store.Student{Name: "Ada King Lovelace", StudentCode: "ada", PassportNo: 7, CreatedAt: time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)}
	pp := &store.Passport{No: 7, IssuedAt: st.CreatedAt, ExpiresOn: "2027-12-31", Current: true}
	labels := func(v PassportView) string {
		var l []string
		for _, s := range v.Spreads {
			l = append(l, s.Label)
		}
		return strings.Join(l, " | ")
	}
	cases := []struct {
		stamps int
		want   string
	}{
		{0, "Cover | Inside cover · ID page | Pages 2–3"},
		{1, "Cover | Inside cover · ID page | Pages 2–3"},
		{2, "Cover | Inside cover · ID page | Pages 2–3 | Pages 4–5"},
		{6, "Cover | Inside cover · ID page | Pages 2–3 | Pages 4–5 | Pages 6–7 | Pages 8–9"},
	}
	for _, c := range cases {
		var kinds []string
		for i := 0; i < c.stamps; i++ {
			kinds = append(kinds, stampDesigns[i%len(stampDesigns)].Key)
		}
		v := buildPassportView(st, pp, mkStamps(kinds...))
		if got := labels(v); got != c.want {
			t.Errorf("%d stamps: %s, want %s", c.stamps, got, c.want)
		}
		if len(v.Stamps) != c.stamps {
			t.Errorf("%d stamps: list has %d", c.stamps, len(v.Stamps))
		}
		// There is always at least one free page.
		lastSpread := v.Spreads[len(v.Spreads)-1]
		if lastSpread.Right.Stamp != nil {
			t.Errorf("%d stamps: no free page left", c.stamps)
		}
	}

	// Six stamps, as in the design: p. 02 … p. 07, then two empty pages.
	v := buildPassportView(st, pp, mkStamps("piscine-go", "hackathon", "piscine-js", "game-jam", "tech-talk", "demo-day"))
	hk := v.Stamps[1]
	if hk.PageLabel != "03" || hk.Spread != 2 || hk.Serial != "R01-HK-0003" || hk.Ink != "#C2410C" || hk.Date != "05.12.2026" {
		t.Fatalf("hackathon stamp: %+v", hk)
	}
	if hk.Tagline != "Team build sprint" || hk.Venue != notSet || hk.VerifiedBy != store.DefaultVerifier {
		t.Fatalf("defaults: %+v", hk)
	}
	if dd := v.Stamps[5]; dd.Spread != 4 || dd.PageLabel != "07" {
		t.Fatalf("demo day: %+v", dd)
	}

	id := v.ID
	if id.Surname != "Lovelace" || id.GivenNames != "Ada King" || id.Login != "ada" || id.Cohort != notSet ||
		id.Issued != "01.09.2026" || id.Expires != "31.12.2027" || id.Year != 2027 || id.Archived || id.PassportNo != "R01-000007" {
		t.Fatalf("id page: %+v", id)
	}
	if len(id.MRZ[0]) != 44 || len(id.MRZ[1]) != 44 {
		t.Fatalf("MRZ lines must be 44 chars: %q %q", id.MRZ[0], id.MRZ[1])
	}
	// The expiry date is in the MRZ as YYMMDD, after the empty date of birth.
	if !strings.HasPrefix(id.MRZ[0], "PEBHRLOVELACE<<ADA<KING<") || !strings.HasPrefix(id.MRZ[1], "R01000007") || id.MRZ[1][21:27] != "271231" {
		t.Fatalf("MRZ: %q / %q", id.MRZ[0], id.MRZ[1])
	}
}

func TestMRZCheckDigit(t *testing.T) {
	// Worked examples from ICAO Doc 9303.
	for in, want := range map[string]string{"L898902C3": "6", "740812": "2", "120415": "9"} {
		if got := mrzCheck(in); got != want {
			t.Errorf("mrzCheck(%s) = %s, want %s", in, got, want)
		}
	}
}

func TestInitials(t *testing.T) {
	if initials("Robotics night") != "RN" || initials("Q") != "QX" || initials("مؤتمر") != "XX" {
		t.Error("initials")
	}
	// Uploaded-SVG events get initials in their stamp number.
	v := buildPassportView(&store.Student{Name: "A B"}, &store.Passport{Current: true}, []store.Stamp{{Event: store.Event{ID: 1, Name: "Robotics night", EventDate: "2026-01-02"}}})
	if s := v.Stamps[0]; s.Kind != "" || s.Serial != "R01-RN-0002" {
		t.Fatalf("uploaded stamp: %+v", s)
	}
}

func TestStampComponentsRender(t *testing.T) {
	app := newEnv(t).srv
	for _, d := range stampDesigns {
		svg, err := app.stamps.render(d.Key, "24.12.2026")
		if err != nil {
			t.Fatalf("%s: %v", d.Key, err)
		}
		s := string(svg)
		if !strings.HasPrefix(s, `<svg xmlns="http://www.w3.org/2000/svg"`) || !strings.Contains(s, "24.12.2026") || !strings.Contains(s, d.Ink) {
			t.Errorf("%s stamp: %.200s", d.Key, s)
		}
		icon, err := app.stamps.icon(d.Key)
		if err != nil || !strings.Contains(string(icon), "pp-stamp-icon") {
			t.Errorf("%s icon: %v", d.Key, err)
		}
	}
}

func TestStampEndpoints(t *testing.T) {
	e := newEnv(t)
	var designs []struct {
		Key      string
		ImageURL string `json:"image_url"`
		IconURL  string `json:"icon_url"`
	}
	decode(t, e.do(httptest.NewRequest("GET", "/api/stamps", nil)), http.StatusOK, &designs)
	if len(designs) != len(stampDesigns) {
		t.Fatalf("designs: %+v", designs)
	}
	d := designs[1]
	rr := e.do(httptest.NewRequest("GET", d.ImageURL+"?date=01.02.2027", nil))
	if rr.Code != 200 || rr.Header().Get("Content-Type") != "image/svg+xml" || !strings.Contains(rr.Body.String(), "01.02.2027") {
		t.Fatalf("preview %s: %d", d.ImageURL, rr.Code)
	}
	if rr := e.do(httptest.NewRequest("GET", d.IconURL, nil)); rr.Code != 200 || !strings.Contains(rr.Body.String(), "pp-stamp-icon") {
		t.Fatalf("icon %s: %d", d.IconURL, rr.Code)
	}
	// The date is escaped, not pasted into the SVG.
	if body := e.do(httptest.NewRequest("GET", d.ImageURL+"?date=%3Cscript%3E", nil)).Body.String(); strings.Contains(body, "<script>") {
		t.Fatal("date not escaped")
	}
	for _, p := range []string{"/api/stamps/nope.svg", "/api/stamps/nope/icon.svg", "/api/stamps/hackathon"} {
		if rr := e.do(httptest.NewRequest("GET", p, nil)); rr.Code != http.StatusNotFound {
			t.Errorf("%s: %d", p, rr.Code)
		}
	}
}

func TestEventsWithStampDesigns(t *testing.T) {
	e := newEnv(t)

	// A built-in design needs no upload.
	var ev eventJSON
	decode(t, e.adminJSON("POST", "/api/admin/events", map[string]string{
		"name": "Winter Hackathon", "date": "2026-12-05", "stamp": "hackathon",
		"tagline": "48 hours", "venue": "Reboot01 campus",
	}), http.StatusCreated, &ev)
	if ev.Stamp != "hackathon" || ev.Venue != "Reboot01 campus" || ev.Tagline != "48 hours" {
		t.Fatalf("created event: %+v", ev)
	}
	// Unknown design, or neither design nor upload, is refused.
	if rr := e.adminJSON("POST", "/api/admin/events", map[string]string{"name": "X", "date": "2026-12-05", "venue": "Lab", "stamp": "nope"}); rr.Code != 400 || message(rr) != "Unknown stamp design." {
		t.Fatalf("unknown: %d %s", rr.Code, rr.Body.String())
	}
	if rr := e.adminJSON("POST", "/api/admin/events", map[string]string{"name": "X", "date": "2026-12-05", "venue": "Lab"}); rr.Code != 400 || !strings.Contains(message(rr), "Choose a stamp design") {
		t.Fatalf("neither: %d %s", rr.Code, rr.Body.String())
	}
	var got eventJSON
	decode(t, e.admin(httptest.NewRequest("GET", "/api/admin/events/1", nil)), http.StatusOK, &got)
	if got != ev {
		t.Fatalf("GET event: %+v", got)
	}

	// The badge renders the built-in stamp with the event's date.
	rr := e.do(httptest.NewRequest("GET", "/api/badges/1.svg", nil))
	if rr.Code != 200 || rr.Header().Get("Content-Type") != "image/svg+xml" || !strings.Contains(rr.Body.String(), "05.12.2026") {
		t.Fatalf("badge: %d %.200s", rr.Code, rr.Body.String())
	}

	// A student with a cohort, stamped at the event, sees it all.
	e.importCSV(t, "Grace Hopper,grace,Cohort 7")
	grace, _ := e.srv.store.StudentByCode("grace")
	if grace.Cohort != "Cohort 7" {
		t.Fatalf("cohort: %+v", grace)
	}
	if rr := e.adminJSON("POST", "/api/admin/scan", scanRequest{EventID: ev.ID, Code: grace.Token}); !strings.Contains(rr.Body.String(), "awarded") {
		t.Fatalf("scan: %s", rr.Body.String())
	}
	var pp passportResponse
	decode(t, e.get(t, "/api/me/passport", grace), http.StatusOK, &pp)
	id := pp.ID
	if id.Surname != "Hopper" || id.GivenNames != "Grace" || id.Cohort != "Cohort 7" || id.PassportNo != fmt.Sprintf("R01-%06d", grace.PassportNo) {
		t.Fatalf("id page: %+v", id)
	}
	st := pp.Stamps[0]
	if st.Kind != "hackathon" || st.Name != "Winter Hackathon" || st.Tagline != "48 hours" || st.Venue != "Reboot01 campus" ||
		st.VerifiedBy != "Event Organisers" || st.Serial != "R01-HK-0002" || st.PageLabel != "02" || st.Date != "05.12.2026" || st.Spread != 2 {
		t.Fatalf("stamp: %+v", st)
	}
}

func TestVenueRequired(t *testing.T) {
	e := newEnv(t)
	rr := e.adminJSON("POST", "/api/admin/events", map[string]string{"name": "X", "date": "2026-12-05", "stamp": "hackathon"})
	if rr.Code != http.StatusBadRequest || message(rr) != "Venue is required." {
		t.Fatalf("missing venue: %d %s", rr.Code, rr.Body.String())
	}
}
