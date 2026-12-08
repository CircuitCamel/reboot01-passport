package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/CircuitCamel/reboot01-passport/internal/store"
)

func TestScanByPassportNumberAndUsername(t *testing.T) {
	e := newEnv(t)
	ada, _ := e.srv.store.CreateStudent("ADA LOVELACE", "ada")
	alan, _ := e.srv.store.CreateStudent("Alan Turing", "alan")
	ev, _ := e.srv.store.CreateEvent(store.EventInput{Name: "Demo Day", Date: "2026-12-05", Venue: "Lab", Stamp: "demo-day"}, nil)

	scan := func(code string) scanResponse {
		var resp scanResponse
		json.Unmarshal(e.adminJSON("POST", "/api/admin/scan", scanRequest{EventID: ev.ID, Code: code}).Body.Bytes(), &resp)
		return resp
	}
	// #00000 is Ada; the name comes back in title case.
	if r := scan(fmt.Sprintf("#%05d", ada.PassportNo)); r.Status != "awarded" || r.Name != "Ada Lovelace" {
		t.Fatalf("by passport no: %+v", r)
	}
	if r := scan("R01-000000"); r.Status != "already" {
		t.Fatalf("by R01 number: %+v", r)
	}
	if r := scan("ALAN"); r.Status != "awarded" || r.Name != "Alan Turing" {
		t.Fatalf("by username: %+v", r)
	}
	if r := scan(fmt.Sprint(alan.PassportNo)); r.Status != "already" {
		t.Fatalf("by bare number: %+v", r)
	}
	if r := scan("#99999"); r.Status != "unknown" || r.Message != "No passport found for this code." {
		t.Fatalf("unknown number: %+v", r)
	}
	if r := scan("https://example.com/x y"); r.Status != "unknown" || r.Message != "Not a passport QR code." {
		t.Fatalf("garbage: %+v", r)
	}
}

func TestIDPageHasRebootID(t *testing.T) {
	e := newEnv(t)
	st, _ := e.srv.store.CreateStudent("FATIMA AL KHALIFA", "fkhalifa")
	e.srv.store.ApplyRebootProfile(st.ID, 1785, "Fatima", "Al Khalifa", "4")
	st, _ = e.srv.store.StudentByID(st.ID)
	var pp passportResponse
	decode(t, e.get(t, "/api/me/passport", st), http.StatusOK, &pp)
	if id := pp.ID; id.RebootID != "1785" || id.Surname != "Al Khalifa" || id.GivenNames != "Fatima" || id.Cohort != "4" {
		t.Errorf("ID page: %+v", id)
	}
	var me studentJSON
	decode(t, e.get(t, "/api/me", st), http.StatusOK, &me)
	if me.RebootID == nil || *me.RebootID != 1785 {
		t.Errorf("me: %+v", me)
	}
}
