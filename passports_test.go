package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func day(iso string) time.Time {
	t, err := time.ParseInLocation(isoDate, iso, time.Local)
	if err != nil {
		panic(err)
	}
	return t.Add(9 * time.Hour)
}

func TestPassportsRenewOnFirstOfJanuary(t *testing.T) {
	e := newEnv(t)
	s := e.app.store
	ada, _ := s.CreateStudent("Ada Lovelace", "ada")
	alan, _ := s.CreateStudent("Alan Turing", "alan")
	ev1, _ := s.CreateEvent(EventInput{Name: "Hackathon", Date: "2027-06-01", Venue: "Lab", Stamp: "hackathon"}, nil)
	ev2, _ := s.CreateEvent(EventInput{Name: "Ghabga", Date: "2028-02-20", Venue: "Majlis", Stamp: "ghabga"}, nil)

	// The first passports expire on 31.12.2027.
	cur, err := s.CurrentEdition()
	if err != nil || cur.ExpiresOn != "2027-12-31" || cur.Year() != 2027 || cur.Passports != 2 {
		t.Fatalf("first edition: %+v %v", cur, err)
	}
	old, _ := s.CurrentPassport(ada.ID)
	if old.No != ada.PassportNo || !old.Current {
		t.Fatalf("ada's passport: %+v", old)
	}
	if ok, err := s.Award(ada.ID, ev1.ID, defaultVerifier); !ok || err != nil {
		t.Fatalf("award: %v %v", ok, err)
	}

	// Nothing happens on the last day…
	if ed, err := e.app.renewPassportsIfExpired(day("2027-12-31")); ed != nil || err != nil {
		t.Fatalf("renewed too early: %+v %v", ed, err)
	}
	// …and on 1 January everyone gets a new passport for the year.
	ed, err := e.app.renewPassportsIfExpired(day("2028-01-01"))
	if err != nil || ed == nil || ed.IssuedOn != "2028-01-01" || ed.ExpiresOn != "2028-12-31" || ed.Passports != 2 || ed.Stamps != 0 {
		t.Fatalf("renewal: %+v %v", ed, err)
	}
	if again, _ := e.app.renewPassportsIfExpired(day("2028-01-01")); again != nil {
		t.Fatal("renewed twice")
	}

	// New numbers, continuing the counter; the old passport keeps its stamp.
	ada, _ = s.StudentByID(ada.ID)
	alan, _ = s.StudentByID(alan.ID)
	if ada.PassportNo != 2 || alan.PassportNo != 3 {
		t.Fatalf("new numbers: ada #%d, alan #%d", ada.PassportNo, alan.PassportNo)
	}
	ps, _ := s.StudentPassports(ada.ID)
	if len(ps) != 2 || !ps[0].Current || ps[0].Year() != 2028 || ps[1].Current || ps[1].Year() != 2027 || ps[1].StampCount != 1 || ps[0].StampCount != 0 {
		t.Fatalf("ada's passports: %+v", ps)
	}
	if eds, _ := s.ListEditions(); len(eds) != 2 || eds[1].ExpiresOn != "2027-12-31" || eds[1].Stamps != 1 {
		t.Fatalf("editions: %+v", eds)
	}

	// New stamps go in the new passport; an old stamp can't be earned twice.
	s.Award(ada.ID, ev2.ID, defaultVerifier)
	if ok, _ := s.Award(ada.ID, ev1.ID, defaultVerifier); ok {
		t.Fatal("re-awarded an event from last year")
	}
	if st, _ := s.PassportStamps(ps[0].ID); len(st) != 1 || st[0].Name != "Ghabga" {
		t.Fatalf("new passport stamps: %+v", st)
	}
	if st, _ := s.PassportStamps(ps[1].ID); len(st) != 1 || st[0].Name != "Hackathon" {
		t.Fatalf("old passport stamps: %+v", st)
	}

	// The old passport number still finds the student when scanned.
	if st, err := s.StudentByPassportNo(old.No); err != nil || st.ID != ada.ID {
		t.Fatalf("old number: %+v %v", st, err)
	}

	// New students get a passport in the current year.
	nb, _ := s.CreateStudent("Grace Hopper", "grace")
	if p, _ := s.CurrentPassport(nb.ID); p.Year() != 2028 || p.No != 4 {
		t.Fatalf("new student: %+v", p)
	}
}

func TestPassportShelf(t *testing.T) {
	e := newEnv(t)
	s := e.app.store
	ada, _ := s.CreateStudent("Ada Lovelace", "ada")
	alan, _ := s.CreateStudent("Alan Turing", "alan")
	ev, _ := s.CreateEvent(EventInput{Name: "National Day", Date: "2027-12-16", Venue: "Campus", Stamp: "national-day"}, nil)
	s.Award(ada.ID, ev.ID, defaultVerifier)
	get := func(path string, st *Student) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", path, nil)
		r.AddCookie(e.studentCookie(t, st))
		return e.do(r, "")
	}

	body := get("/jawaz", ada).Body.String()
	for _, want := range []string{">31.12.2027<", "Date of expiry", "valid until 31.12.2027", `class="pp-cover-year">2027<`} {
		if !strings.Contains(body, want) {
			t.Errorf("current passport missing %q", want)
		}
	}
	if strings.Contains(body, "Passport shelf") {
		t.Error("shelf shown before there are earlier passports")
	}

	e.app.renewPassportsIfExpired(day("2028-01-01"))
	ps, _ := s.StudentPassports(ada.ID)
	shelf := fmt.Sprintf("/jawaz/shelf/%d", ps[1].ID)

	body = get("/jawaz", ada).Body.String()
	for _, want := range []string{"Passport shelf", `href="` + shelf + `"`, "2027 passport", "1 stamp · expired 31.12.2027", ">31.12.2028<", "/jawaz/qr.png"} {
		if !strings.Contains(body, want) {
			t.Errorf("renewed passport missing %q", want)
		}
	}
	if strings.Contains(body, "National Day stamp") {
		t.Error("last year's stamp is in the new passport")
	}

	rr := get(shelf, ada)
	body = rr.Body.String()
	if rr.Code != http.StatusOK {
		t.Fatalf("shelf passport: %d", rr.Code)
	}
	for _, want := range []string{"Your 2027 passport", "expired on 31.12.2027", "National Day stamp", "pp-void", "Back to your current passport", `aria-current="page"`} {
		if !strings.Contains(body, want) {
			t.Errorf("old passport missing %q", want)
		}
	}
	for _, bad := range []string{"/jawaz/qr.png", "Space for your next stamp", "pp-qr-dialog"} {
		if strings.Contains(body, bad) {
			t.Errorf("old passport shouldn't contain %q", bad)
		}
	}

	// Someone else's passport is not found; the current one goes to /jawaz.
	if rr := get(shelf, alan); rr.Code != http.StatusNotFound {
		t.Errorf("other student's shelf: %d", rr.Code)
	}
	if rr := get(fmt.Sprintf("/jawaz/shelf/%d", ps[0].ID), ada); rr.Code != http.StatusSeeOther || rr.Header().Get("Location") != "/jawaz" {
		t.Errorf("current passport via shelf: %d %s", rr.Code, rr.Header().Get("Location"))
	}
}

func TestAdminPassportYear(t *testing.T) {
	e := newEnv(t)
	s := e.app.store
	e.app.now = func() time.Time { return day("2026-12-07") }
	ada, _ := s.CreateStudent("Ada Lovelace", "ada")

	body := e.admin(httptest.NewRequest("GET", "/admin", nil), "").Body.String()
	for _, want := range []string{"Passports <span class=\"count\">(2027)</span>", "31.12.2027", "01.01.2028", `value="2027-12-31"`, `value="2028-12-31"`, `action="/admin/passports/issue"`} {
		if !strings.Contains(body, want) {
			t.Errorf("dashboard missing %q", want)
		}
	}

	post := func(path string, v url.Values) string {
		rr := e.admin(httptest.NewRequest("POST", path, strings.NewReader(v.Encode())), "application/x-www-form-urlencoded")
		return flashMsg(rr)
	}
	if msg := post("/admin/passports/expiry", url.Values{"expires_on": {"2027-06-30"}}); msg != "Current passports now expire on 30.06.2027." {
		t.Errorf("set expiry: %q", msg)
	}
	if cur, _ := s.CurrentEdition(); cur.ExpiresOn != "2027-06-30" {
		t.Errorf("expiry not saved: %+v", cur)
	}
	if msg := post("/admin/passports/expiry", url.Values{"expires_on": {"nope"}}); !strings.Contains(msg, "Could not change") {
		t.Errorf("bad date: %q", msg)
	}

	// Issuing early: new passports today, the old ones end (yesterday, or
	// today since they were only issued today).
	if msg := post("/admin/passports/issue", url.Values{"expires_on": {"2027-12-31"}}); msg != "Issued 1 new passport, valid until 31.12.2027. The previous ones are on each student's shelf." {
		t.Errorf("issue: %q", msg)
	}
	eds, _ := s.ListEditions()
	if len(eds) != 2 || eds[0].IssuedOn != "2026-12-07" || eds[1].ExpiresOn != eds[1].IssuedOn {
		t.Fatalf("editions after early issue: %+v", eds)
	}
	if p, _ := s.CurrentPassport(ada.ID); p.EditionID != eds[0].ID {
		t.Fatalf("ada not moved to the new passport: %+v", p)
	}
	if msg := post("/admin/passports/issue", url.Values{"expires_on": {"2026-12-07"}}); !strings.Contains(msg, "Could not issue") {
		t.Errorf("expiry not after today: %q", msg)
	}

	// Moving the expiry into the past renews straight away.
	e.app.now = func() time.Time { return day("2027-03-01") }
	if msg := post("/admin/passports/expiry", url.Values{"expires_on": {"2027-02-28"}}); !strings.Contains(msg, "new ones were issued to 1 student, valid until 31.12.2027") {
		t.Errorf("expiry in the past: %q", msg)
	}
}

func TestPassportsMigration(t *testing.T) {
	path := t.TempDir() + "/old.db"
	s, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	ada, _ := s.CreateStudent("Ada", "ada")
	ev, _ := s.CreateEvent(EventInput{Name: "Demo Day", Date: "2026-11-01", Venue: "Lab", Stamp: "demo-day"}, nil)
	s.Award(ada.ID, ev.ID, defaultVerifier)
	// Simulate a database from before yearly passports.
	if _, err := s.db.Exec(`DROP TABLE passports; DROP TABLE editions; DROP INDEX attendance_passport; ALTER TABLE attendance DROP COLUMN passport_id`); err != nil {
		t.Fatal(err)
	}
	s.Close()

	s, err = OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	cur, _ := s.CurrentEdition()
	if cur.ExpiresOn != firstPassportExpiry || cur.Passports != 1 || cur.Stamps != 1 {
		t.Fatalf("migrated edition: %+v", cur)
	}
	p, _ := s.CurrentPassport(ada.ID)
	if p.No != ada.PassportNo || p.StampCount != 1 {
		t.Fatalf("migrated passport: %+v", p)
	}
}
