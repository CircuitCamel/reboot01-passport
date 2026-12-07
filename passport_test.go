package main

import (
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func mkStamps(kinds ...string) []Stamp {
	var out []Stamp
	for i, k := range kinds {
		out = append(out, Stamp{Event: Event{ID: int64(i + 1), Name: "Event " + k, EventDate: "2026-12-05", Stamp: k}})
	}
	return out
}

func TestPassportSpreads(t *testing.T) {
	st := &Student{Name: "Ada King Lovelace", StudentCode: "ada", PassportNo: 7, CreatedAt: time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)}
	pp := &Passport{No: 7, IssuedAt: st.CreatedAt, ExpiresOn: "2027-12-31", Current: true}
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
	if hk.Page != 3 || hk.PageLabel != "03" || hk.Spread != 2 || hk.Serial != "R01-HK-0003" || hk.Ink != "#C2410C" || hk.Date != "05.12.2026" {
		t.Fatalf("hackathon stamp: %+v", hk)
	}
	if hk.Tagline != "Team build sprint" || hk.Venue != notSet || hk.VerifiedBy != defaultVerifier {
		t.Fatalf("defaults: %+v", hk)
	}
	if dd := v.Stamps[5]; dd.Spread != 4 || dd.Page != 7 {
		t.Fatalf("demo day: %+v", dd)
	}

	id := v.ID
	if id.Surname != "Lovelace" || id.GivenNames != "Ada King" || id.Login != "ada" || id.Cohort != notSet ||
		id.Issued != "01.09.2026" || id.Expires != "31.12.2027" || id.Year != 2027 || id.Archived || id.PassportNo != "R01-000007" {
		t.Fatalf("id page: %+v", id)
	}
	if len(id.MRZ1) != 44 || len(id.MRZ2) != 44 {
		t.Fatalf("MRZ lines must be 44 chars: %q %q", id.MRZ1, id.MRZ2)
	}
	// The expiry date is in the MRZ as YYMMDD, after the empty date of birth.
	if !strings.HasPrefix(id.MRZ1, "PEBHRLOVELACE<<ADA<KING<") || !strings.HasPrefix(id.MRZ2, "R01000007") || id.MRZ2[21:27] != "271231" {
		t.Fatalf("MRZ: %q / %q", id.MRZ1, id.MRZ2)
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

func TestSplitNameAndInitials(t *testing.T) {
	for in, want := range map[string][2]string{
		"Ada Lovelace":            {"Lovelace", "Ada"},
		"Fatima Al Khalifa":       {"Al Khalifa", "Fatima"},
		"Ali bin Ahmed Al Rashid": {"Al Rashid", "Ali bin Ahmed"},
		"Ludwig van Beethoven":    {"van Beethoven", "Ludwig"},
		"Al Rashid":               {"Rashid", "Al"}, // keeps a given name
		"Plato":                   {"Plato", ""},
		"  ":                      {"", ""},
	} {
		s, g := splitName(in)
		if s != want[0] || g != want[1] {
			t.Errorf("splitName(%q) = %q, %q", in, s, g)
		}
	}
	if initials("Robotics night") != "RN" || initials("Q") != "QX" || initials("مؤتمر") != "XX" {
		t.Error("initials")
	}
	// Uploaded-SVG events get initials in their stamp number.
	v := buildPassportView(&Student{Name: "A B"}, &Passport{Current: true}, []Stamp{{Event: Event{ID: 1, Name: "Robotics night", EventDate: "2026-01-02"}}})
	if s := v.Stamps[0]; s.Kind != "" || s.Serial != "R01-RN-0002" {
		t.Fatalf("uploaded stamp: %+v", s)
	}
}

func TestStampComponentsRender(t *testing.T) {
	app, _, _ := walletEnv(t, Config{})
	for _, d := range stampDesigns {
		html, err := app.renderStamp(d.Key, "24.12.2026")
		if err != nil {
			t.Fatalf("%s: %v", d.Key, err)
		}
		s := string(html)
		if !strings.HasPrefix(s, `<svg xmlns="http://www.w3.org/2000/svg"`) || !strings.Contains(s, "24.12.2026") || !strings.Contains(s, d.Ink) {
			t.Errorf("%s stamp: %.200s", d.Key, s)
		}
		icon, err := app.renderStampIcon(d.Key)
		if err != nil || !strings.Contains(string(icon), "pp-stamp-icon") {
			t.Errorf("%s icon: %v", d.Key, err)
		}
	}
}

func TestEventsWithStampDesigns(t *testing.T) {
	e := newEnv(t)

	// A built-in design needs no upload.
	body, ct := multipartBody(t, map[string]string{
		"name": "Winter Hackathon", "date": "2026-12-05", "stamp": "hackathon",
		"tagline": "48 hours", "venue": "Reboot01 campus",
	}, "", "", "")
	if msg := flashMsg(e.admin(httptest.NewRequest("POST", "/admin/events", body), ct)); !strings.Contains(msg, "Created event") {
		t.Fatalf("create: %q", msg)
	}
	// Unknown design, or neither design nor upload, is refused.
	body, ct = multipartBody(t, map[string]string{"name": "X", "date": "2026-12-05", "venue": "Lab", "stamp": "nope"}, "", "", "")
	if msg := flashMsg(e.admin(httptest.NewRequest("POST", "/admin/events", body), ct)); msg != "Unknown stamp design." {
		t.Fatalf("unknown: %q", msg)
	}
	body, ct = multipartBody(t, map[string]string{"name": "X", "date": "2026-12-05", "venue": "Lab", "stamp": ""}, "", "", "")
	if msg := flashMsg(e.admin(httptest.NewRequest("POST", "/admin/events", body), ct)); !strings.Contains(msg, "Choose a stamp design") {
		t.Fatalf("neither: %q", msg)
	}

	ev, err := e.app.store.EventByID(1)
	if err != nil || ev.Stamp != "hackathon" || ev.Venue != "Reboot01 campus" || ev.Tagline != "48 hours" || ev.HasBadge {
		t.Fatalf("stored event: %+v %v", ev, err)
	}

	// /badge/1.svg renders the built-in stamp with the event's date.
	rr := e.do(httptest.NewRequest("GET", "/badge/1.svg", nil), "")
	if rr.Code != 200 || rr.Header().Get("Content-Type") != "image/svg+xml" || !strings.Contains(rr.Body.String(), "05.12.2026") {
		t.Fatalf("badge: %d %.200s", rr.Code, rr.Body.String())
	}

	// A student with a cohort, stamped at the event, sees it all on /jawaz.
	body, ct = multipartBody(t, map[string]string{"csv_text": "Grace Hopper,grace,Cohort 7"}, "", "", "")
	e.admin(httptest.NewRequest("POST", "/admin/students/import", body), ct)
	students, _ := e.app.store.ListStudents()
	grace := students[0]
	if grace.Cohort != "Cohort 7" {
		t.Fatalf("cohort: %+v", grace)
	}
	// Award through the scanner, as an admin would.
	scanBody := fmt.Sprintf(`{"event_id":%d,"code":%q}`, ev.ID, grace.Token)
	if rr := e.admin(httptest.NewRequest("POST", "/admin/api/scan", strings.NewReader(scanBody)), "application/json"); !strings.Contains(rr.Body.String(), "awarded") {
		t.Fatalf("scan: %s", rr.Body.String())
	}
	r := httptest.NewRequest("GET", "/jawaz", nil)
	r.AddCookie(e.studentCookie(t, &grace))
	html := e.do(r, "").Body.String()
	for _, want := range []string{
		"Hopper", "Grace", "Cohort 7", fmt.Sprintf("R01-%06d", grace.PassportNo),
		`aria-label="Hackathon stamp"`, "Winter Hackathon", "48 hours", "Reboot01 campus", "Event Organisers",
		"R01-HK-0002", "p. 02 · 05.12.2026", `data-go="2"`,
		`class="pp-id-qr"`, "CHECK-IN QR",
	} {
		if !strings.Contains(html, want) {
			t.Errorf("passport page is missing %q", want)
		}
	}
	if strings.Contains(html, "Show check-in QR") {
		t.Error("the separate QR button should be gone")
	}
	if !strings.Contains(html, "data-qr-open") || !strings.Contains(html, `id="pp-qr-dialog"`) {
		t.Error("tapping the ID page QR should still open the large QR")
	}
	if strings.Contains(html, ">PHOTO<") {
		t.Error("ID page still shows the photo placeholder")
	}
	if strings.Contains(html, "[SURNAME]") || strings.Contains(html, "DD.MM.YYYY") || strings.Contains(html, "[VENUE]") {
		t.Error("design placeholders leaked into the page")
	}
	if strings.Contains(html, ` style="`) {
		t.Error("inline styles would be blocked by the CSP")
	}
}

func TestVenueRequiredAndVerifierBackfill(t *testing.T) {
	e := newEnv(t)
	body, ct := multipartBody(t, map[string]string{"name": "X", "date": "2026-12-05", "stamp": "hackathon"}, "", "", "")
	if msg := flashMsg(e.admin(httptest.NewRequest("POST", "/admin/events", body), ct)); !strings.Contains(msg, "venue is required") {
		t.Fatalf("missing venue: %q", msg)
	}

	// A stamp given before verifiers were recorded shows "Event Organisers".
	path := t.TempDir() + "/old.db"
	s, _ := OpenStore(path)
	st, _ := s.CreateStudent("Ada Lovelace", "ada")
	ev, _ := s.CreateEvent(EventInput{Name: "Old event", Date: "2025-01-01", Venue: "Lab", Stamp: "demo-day"}, nil)
	s.db.Exec(`ALTER TABLE attendance DROP COLUMN verified_by`)
	s.db.Exec(`INSERT INTO attendance(student_id, event_id) VALUES(?, ?)`, st.ID, ev.ID)
	s.Close()
	s, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	stamps, _ := s.Stamps(st.ID)
	if len(stamps) != 1 || stamps[0].VerifiedBy != "Event Organisers" {
		t.Fatalf("backfill: %+v", stamps)
	}
}

func TestMigrateAddsPassportDetailColumns(t *testing.T) {
	path := t.TempDir() + "/old.db"
	s, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`ALTER TABLE students DROP COLUMN cohort`,
		`ALTER TABLE events DROP COLUMN tagline`, `ALTER TABLE events DROP COLUMN venue`,
		`ALTER TABLE events DROP COLUMN stamp`, `ALTER TABLE attendance DROP COLUMN verified_by`,
	} {
		if _, err := s.db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	s.Close()
	if s, err = OpenStore(path); err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, c := range [][2]string{{"students", "cohort"}, {"events", "tagline"}, {"events", "venue"}, {"events", "stamp"}, {"attendance", "verified_by"}} {
		if ok, _ := s.hasColumn(c[0], c[1]); !ok {
			t.Errorf("%s.%s not added", c[0], c[1])
		}
	}
}
