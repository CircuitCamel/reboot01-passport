package server

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/CircuitCamel/reboot01-passport/internal/store"
)

func day(iso string) time.Time {
	t, err := time.ParseInLocation(isoDate, iso, time.Local)
	if err != nil {
		panic(err)
	}
	return t.Add(9 * time.Hour)
}

func TestPassportShelf(t *testing.T) {
	e := newEnv(t)
	s := e.srv.store
	ada, _ := s.CreateStudent("Ada Lovelace", "ada")
	alan, _ := s.CreateStudent("Alan Turing", "alan")
	ev, _ := s.CreateEvent(store.EventInput{Name: "National Day", Date: "2027-12-16", Venue: "Campus", Stamp: "national-day"}, nil)
	s.Award(ada.ID, ev.ID, store.DefaultVerifier)
	get := func(path string, st *store.Student) *httptest.ResponseRecorder {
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

	e.srv.store.RenewIfExpired(day("2028-01-01"))
	ps, _ := s.StudentPassports(ada.ID)
	shelf := fmt.Sprintf("/jawaz/shelf/%d", ps[1].ID)

	body = get("/jawaz", ada).Body.String()
	for _, want := range []string{"Passport shelf", `href="` + shelf + `"`, `class="pp-dialog-no">R01-000002<`, "/static/passport.js", "2027 passport", "1 stamp · expired 31.12.2027", ">31.12.2028<", "/jawaz/qr.png"} {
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
	for _, want := range []string{"Your 2027 passport", "expired on 31.12.2027", "/static/passport.js", "National Day stamp", "pp-void", "Back to your current passport", `aria-current="page"`} {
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
	s := e.srv.store
	e.srv.now = func() time.Time { return day("2026-12-07") }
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
	if p, _ := s.CurrentPassport(ada.ID); !p.Current || p.Year() != 2027 || p.No == ada.PassportNo {
		t.Fatalf("ada not moved to the new passport: %+v", p)
	}
	if msg := post("/admin/passports/issue", url.Values{"expires_on": {"2026-12-07"}}); !strings.Contains(msg, "Could not issue") {
		t.Errorf("expiry not after today: %q", msg)
	}

	// Moving the expiry into the past renews straight away.
	e.srv.now = func() time.Time { return day("2027-03-01") }
	if msg := post("/admin/passports/expiry", url.Values{"expires_on": {"2027-02-28"}}); !strings.Contains(msg, "new ones were issued to 1 student, valid until 31.12.2027") {
		t.Errorf("expiry in the past: %q", msg)
	}
}
