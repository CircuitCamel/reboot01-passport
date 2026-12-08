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
	passport := func(path string, st *store.Student) passportResponse {
		t.Helper()
		var pp passportResponse
		decode(t, e.get(t, path, st), http.StatusOK, &pp)
		return pp
	}

	pp := passport("/api/me/passport", ada)
	if pp.ID.Expires != "31.12.2027" || pp.ID.Year != 2027 || pp.Passport.ExpiresOn != "2027-12-31" || len(pp.Shelf) != 0 {
		t.Fatalf("current passport: %+v", pp)
	}

	e.srv.store.RenewIfExpired(day("2028-01-01"))
	ps, _ := s.StudentPassports(ada.ID)
	old := fmt.Sprintf("/api/me/passports/%d", ps[1].ID)

	pp = passport("/api/me/passport", ada)
	if len(pp.Shelf) != 1 || pp.Shelf[0].URL != old || pp.Shelf[0].Year != 2027 || pp.Shelf[0].Stamps != 1 || pp.Shelf[0].ExpiresOn != "2027-12-31" {
		t.Fatalf("shelf: %+v", pp.Shelf)
	}
	if pp.ID.Expires != "31.12.2028" || pp.ID.PassportNo != "R01-000002" || pp.QRURL == "" || len(pp.Stamps) != 0 {
		t.Fatalf("renewed passport: %+v", pp)
	}

	var all []passportJSON
	decode(t, e.get(t, "/api/me/passports", ada), http.StatusOK, &all)
	if len(all) != 2 || !all[0].Current || all[1].Current {
		t.Fatalf("passports: %+v", all)
	}

	pp = passport(old, ada)
	if pp.Passport.Current || !pp.ID.Archived || pp.QRURL != "" || len(pp.Stamps) != 1 || pp.Stamps[0].Name != "National Day" {
		t.Fatalf("old passport: %+v", pp)
	}
	last := pp.Spreads[len(pp.Spreads)-1]
	if !last.Right.Archived {
		t.Error("empty pages of an expired passport should be void")
	}

	// Someone else's passport is not found.
	if rr := e.get(t, old, alan); rr.Code != http.StatusNotFound {
		t.Errorf("other student's shelf: %d", rr.Code)
	}
}

func TestAdminPassportYear(t *testing.T) {
	e := newEnv(t)
	s := e.srv.store
	e.srv.now = func() time.Time { return day("2026-12-07") }
	ada, _ := s.CreateStudent("Ada Lovelace", "ada")

	var eds struct {
		Current    editionJSON
		Editions   []editionJSON
		RenewsOn   string `json:"renews_on"`
		NextExpiry string `json:"next_expiry"`
	}
	decode(t, e.admin(httptest.NewRequest("GET", "/api/admin/editions", nil)), http.StatusOK, &eds)
	if eds.Current.Year != 2027 || eds.Current.ExpiresOn != "2027-12-31" || eds.RenewsOn != "2028-01-01" || eds.NextExpiry != "2028-12-31" || len(eds.Editions) != 1 {
		t.Fatalf("editions: %+v", eds)
	}

	setExpiry := func(date string) *httptest.ResponseRecorder {
		return e.adminJSON("PATCH", "/api/admin/editions/current", expiryRequest{ExpiresOn: date})
	}
	if rr := setExpiry("2027-06-30"); rr.Code != 200 || message(rr) != "Current passports now expire on 30.06.2027." {
		t.Errorf("set expiry: %d %s", rr.Code, rr.Body.String())
	}
	if cur, _ := s.CurrentEdition(); cur.ExpiresOn != "2027-06-30" {
		t.Errorf("expiry not saved: %+v", cur)
	}
	if rr := setExpiry("nope"); rr.Code != http.StatusBadRequest || errorCode(rr) != "invalid" {
		t.Errorf("bad date: %d %s", rr.Code, rr.Body.String())
	}

	// Issuing early: new passports today, the old ones end (yesterday, or
	// today since they were only issued today).
	issue := func(date string) *httptest.ResponseRecorder {
		return e.adminJSON("POST", "/api/admin/editions", expiryRequest{ExpiresOn: date})
	}
	if rr := issue("2027-12-31"); rr.Code != http.StatusCreated || message(rr) != "Issued 1 new passport, valid until 31.12.2027. The previous ones are on each student's shelf." {
		t.Errorf("issue: %d %s", rr.Code, rr.Body.String())
	}
	list, _ := s.ListEditions()
	if len(list) != 2 || list[0].IssuedOn != "2026-12-07" || list[1].ExpiresOn != list[1].IssuedOn {
		t.Fatalf("editions after early issue: %+v", list)
	}
	if p, _ := s.CurrentPassport(ada.ID); !p.Current || p.Year() != 2027 || p.No == ada.PassportNo {
		t.Fatalf("ada not moved to the new passport: %+v", p)
	}
	if rr := issue("2026-12-07"); rr.Code != http.StatusBadRequest {
		t.Errorf("expiry not after today: %d %s", rr.Code, rr.Body.String())
	}

	// Moving the expiry into the past renews straight away.
	e.srv.now = func() time.Time { return day("2027-03-01") }
	rr := setExpiry("2027-02-28")
	if !strings.Contains(message(rr), "new ones were issued to 1 student, valid until 31.12.2027") || !strings.Contains(rr.Body.String(), `"renewed":true`) {
		t.Errorf("expiry in the past: %s", rr.Body.String())
	}
}
