package main

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestTitleName(t *testing.T) {
	for in, want := range map[string]string{
		"FATIMA AL-KHALIFA":   "Fatima Al-Khalifa",
		"fatima  al khalifa ": "Fatima Al Khalifa",
		"hUSSAIN":             "Hussain",
		"o'brien":             "O'Brien",
		"علي حسن":             "علي حسن", // no case in Arabic: unchanged
		"":                    "",
	} {
		if got := titleName(in); got != want {
			t.Errorf("titleName(%q) = %q, want %q", in, got, want)
		}
	}
	st := Student{Name: "ada LOVELACE"}
	if st.DisplayName() != "Ada Lovelace" || st.GivenName() != "Ada" {
		t.Errorf("from full name: %q / %q", st.DisplayName(), st.GivenName())
	}
	st = Student{Name: "x", FirstName: "HUSSAIN ALI", LastName: "ADWAN"}
	if st.DisplayName() != "Hussain Ali Adwan" || st.GivenName() != "Hussain" {
		t.Errorf("from API names: %q / %q", st.DisplayName(), st.GivenName())
	}
}

func TestScanByPassportNumberAndUsername(t *testing.T) {
	e := newEnv(t)
	ada, _ := e.app.store.CreateStudent("ADA LOVELACE", "ada")
	alan, _ := e.app.store.CreateStudent("Alan Turing", "alan")
	ev, _ := e.app.store.CreateEvent(EventInput{Name: "Demo Day", Date: "2026-12-05", Venue: "Lab", Stamp: "demo-day"}, nil)

	scan := func(code string) scanResponse {
		body := fmt.Sprintf(`{"event_id":%d,"code":%q}`, ev.ID, code)
		rr := e.admin(httptest.NewRequest("POST", "/admin/api/scan", strings.NewReader(body)), "application/json")
		var resp scanResponse
		json.NewDecoder(rr.Body).Decode(&resp)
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

func TestIDPageShowsRebootIDBesidePassportNo(t *testing.T) {
	e := newEnv(t)
	st, _ := e.app.store.CreateStudent("FATIMA AL KHALIFA", "fkhalifa")
	e.app.store.ApplyRebootProfile(st.ID, 1785, "Fatima", "Al Khalifa", "4")
	st, _ = e.app.store.StudentByID(st.ID)
	r := httptest.NewRequest("GET", "/jawaz", nil)
	r.AddCookie(e.studentCookie(t, st))
	html := e.do(r, "").Body.String()

	codes := html[strings.Index(html, `class="pp-id-codes"`):]
	codes = codes[:strings.Index(codes, `class="pp-id-grid"`)]
	if !strings.Contains(codes, "Passport no.") || !strings.Contains(codes, "Reboot ID") || !strings.Contains(codes, ">1785<") {
		t.Errorf("Reboot ID should sit next to the passport number:\n%s", codes)
	}
	for _, want := range []string{">Al Khalifa<", ">Fatima<", ">4<"} {
		if !strings.Contains(html, want) {
			t.Errorf("ID page missing %q", want)
		}
	}
	if strings.Contains(html, "pp-upper") {
		t.Error("names should be title case, not forced to capitals")
	}
}
