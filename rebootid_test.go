package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
)

// fakeRebootID serves the Reboot ID API from a fixed directory.
func fakeRebootID(t *testing.T, users map[string]RebootUser, calls *atomic.Int32, rateLimitFirst bool) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		if r.Method != "POST" || r.Header.Get("Authorization") != "Bearer test-key" {
			w.WriteHeader(http.StatusUnauthorized)
			json.NewEncoder(w).Encode(map[string]string{"error": "Missing or invalid API key."})
			return
		}
		if rateLimitFirst && n == 1 {
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusTooManyRequests)
			json.NewEncoder(w).Encode(map[string]string{"error": "Rate limited."})
			return
		}
		var req struct {
			Logins []string `json:"logins"`
		}
		json.NewDecoder(r.Body).Decode(&req)
		if len(req.Logins) > 200 {
			w.WriteHeader(http.StatusRequestEntityTooLarge)
			return
		}
		resp := map[string]any{"users": []RebootUser{}}
		var found []RebootUser
		var missing []string
		for _, l := range req.Logins {
			if u, ok := users[strings.ToLower(l)]; ok {
				u.Login = l // "as sent in the request"
				found = append(found, u)
			} else {
				missing = append(missing, l)
			}
		}
		resp["users"] = found
		if len(missing) > 0 {
			resp["notFound"] = missing
		}
		json.NewEncoder(w).Encode(resp)
	}))
	t.Cleanup(srv.Close)
	return srv
}

var rebootDirectory = map[string]RebootUser{
	"hadwan": {ID: 1785, FirstName: "Hussain", LastName: "Adwan", Cohort: "4"},
	"yhk":    {ID: 10346, FirstName: "Yousif", LastName: "Hamed", Cohort: "8"},
}

func TestRebootIDClient(t *testing.T) {
	var calls atomic.Int32
	srv := fakeRebootID(t, rebootDirectory, &calls, false)
	c := newRebootIDClient(Config{RebootIDURL: srv.URL, RebootIDKey: "test-key"})

	got, err := c.Lookup(context.Background(), []string{"HADWAN", "yhk", "jmaki", "yhk", " "})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got["hadwan"].ID != 1785 || got["yhk"].LastName != "Hamed" || got["yhk"].Cohort != "8" {
		t.Fatalf("lookup: %+v", got)
	}
	if calls.Load() != 1 {
		t.Fatalf("expected 1 request for a small batch, got %d", calls.Load())
	}

	// More than 200 logins are split into batches of at most 200.
	calls.Store(0)
	many := make([]string, 450)
	for i := range many {
		many[i] = "user" + strings.Repeat("x", i%7) + string(rune('a'+i%26)) + string(rune('a'+i/26))
	}
	if _, err := c.Lookup(context.Background(), many); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 3 {
		t.Fatalf("450 logins should take 3 requests, took %d", calls.Load())
	}

	// A wrong key surfaces the API's error message.
	bad := newRebootIDClient(Config{RebootIDURL: srv.URL, RebootIDKey: "wrong"})
	if _, err := bad.Lookup(context.Background(), []string{"yhk"}); err == nil || !strings.Contains(err.Error(), "Missing or invalid API key") {
		t.Fatalf("bad key: %v", err)
	}

	if newRebootIDClient(Config{}) != nil {
		t.Fatal("no key should mean disabled")
	}
}

func TestRebootIDRetriesAfterRateLimit(t *testing.T) {
	var calls atomic.Int32
	srv := fakeRebootID(t, rebootDirectory, &calls, true)
	c := newRebootIDClient(Config{RebootIDURL: srv.URL, RebootIDKey: "test-key"})
	got, err := c.Lookup(context.Background(), []string{"yhk"})
	if err != nil || got["yhk"].ID != 10346 || calls.Load() != 2 {
		t.Fatalf("after 429: %+v %v (calls %d)", got, err, calls.Load())
	}
}

func TestCohortAcceptsNumbers(t *testing.T) {
	var u RebootUser
	if err := json.Unmarshal([]byte(`{"login":"a","id":1,"cohort":7}`), &u); err != nil || u.Cohort != "7" {
		t.Fatalf("numeric cohort: %+v %v", u, err)
	}
	if err := json.Unmarshal([]byte(`{"login":"a","id":1,"bioid":55,"cohort":null}`), &u); err != nil {
		t.Fatal(err)
	}
}

func TestRebootIDFillsPassport(t *testing.T) {
	var calls atomic.Int32
	srv := fakeRebootID(t, rebootDirectory, &calls, false)
	s := testStore(t)
	app, err := NewApp(Config{AdminPassword: "secret123", BaseURL: "http://test", RebootIDURL: srv.URL, RebootIDKey: "test-key"}, s)
	if err != nil {
		t.Fatal(err)
	}
	h := app.Routes()

	// Admin login.
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, form("POST", "/admin/login", url.Values{"password": {"secret123"}}))
	admin := rr.Result().Cookies()[0]
	do := func(r *http.Request) *httptest.ResponseRecorder {
		r.AddCookie(admin)
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, r)
		return rr
	}

	// Adding a student looks them up right away; their passport number is unchanged.
	do(form("POST", "/admin/students", url.Values{"name": {"H A"}, "student_code": {"HAdwan"}}))
	st, _ := s.StudentByID(1)
	if st.FirstName != "Hussain" || st.LastName != "Adwan" || st.RebootID != 1785 || st.Cohort != "4" || st.PassportNo != 0 {
		t.Fatalf("after add: %+v", st)
	}

	// Import: found and not-found students; the flash reports both.
	body, ct := multipartBody(t, map[string]string{"csv_text": "Yousif,yhk\nJ M,jmaki,Cohort 9"}, "", "", "")
	req := httptest.NewRequest("POST", "/admin/students/import", body)
	req.Header.Set("Content-Type", ct)
	rr = do(req)
	if msg := flashMsg(rr); !strings.Contains(msg, "2 added") || !strings.Contains(msg, "Reboot ID sync: 1 updated, 1 not found.") {
		t.Fatalf("import msg: %q", msg)
	}
	students, _ := s.ListStudents()
	byLogin := map[string]Student{}
	for _, x := range students {
		byLogin[x.StudentCode] = x
	}
	if byLogin["jmaki"].Cohort != "Cohort 9" || byLogin["jmaki"].RebootID != 0 {
		t.Fatalf("not-found student must keep their data: %+v", byLogin["jmaki"])
	}

	// The ID page uses the API's names, Reboot ID and cohort.
	cookie := httptest.NewRecorder()
	yhk := byLogin["yhk"]
	app.setStudentSession(cookie, &yhk)
	pr := httptest.NewRequest("GET", "/jawaz", nil)
	pr.AddCookie(cookie.Result().Cookies()[0])
	page := httptest.NewRecorder()
	h.ServeHTTP(page, pr)
	html := page.Body.String()
	for _, want := range []string{">Hamed<", ">Yousif<", "Reboot ID", ">10346<", ">8<", "PEBHRHAMED&lt;&lt;YOUSIF&lt;"} {
		if !strings.Contains(html, want) {
			t.Errorf("ID page missing %q", want)
		}
	}

	// The sync button refreshes everyone.
	s.db.Exec(`UPDATE students SET first_name = '', last_name = '', reboot_id = 0`)
	rr = do(httptest.NewRequest("POST", "/admin/students/sync", nil))
	if msg := flashMsg(rr); msg != "Reboot ID sync: 2 updated, 1 not found." {
		t.Fatalf("sync msg: %q", msg)
	}
	if st, _ := s.StudentByID(1); st.RebootID != 1785 {
		t.Fatalf("after sync: %+v", st)
	}

	// The admin page offers the sync button and the CSV export carries the fields.
	if !strings.Contains(do(httptest.NewRequest("GET", "/admin", nil)).Body.String(), "Sync with Reboot ID") {
		t.Error("no sync button")
	}
	csv := do(httptest.NewRequest("GET", "/admin/students.csv", nil)).Body.String()
	if !strings.Contains(csv, "first_name,last_name,reboot_id,cohort") || !strings.Contains(csv, "Hussain,Adwan,1785,4") {
		t.Errorf("csv: %s", csv)
	}
}

func TestRebootIDFailureDoesNotBlockSignIn(t *testing.T) {
	// API down: the passport is still created and opened.
	down := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
		json.NewEncoder(w).Encode(map[string]string{"error": "Integration disabled"})
	}))
	t.Cleanup(down.Close)
	var seen url.Values
	gitea := fakeGitea(t, GiteaUser{Sub: "9", PreferredUsername: "yhk", Name: "Yousif Hamed"}, &seen)
	s := testStore(t)
	app, err := NewApp(Config{
		AdminPassword: "secret123", BaseURL: "http://test",
		GiteaURL: gitea.URL, GiteaClientID: "cid", GiteaClientSecret: "cs",
		RebootIDURL: down.URL, RebootIDKey: "test-key",
	}, s)
	if err != nil {
		t.Fatal(err)
	}
	h := app.Routes()
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest("GET", "/login", nil))
	loc, _ := url.Parse(rr.Header().Get("Location"))
	cb := httptest.NewRequest("GET", "/auth/callback?code=good-code&state="+loc.Query().Get("state"), nil)
	cb.AddCookie(rr.Result().Cookies()[0])
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, cb)
	if rr.Code != http.StatusSeeOther || rr.Header().Get("Location") != "/jawaz" {
		t.Fatalf("sign-in with API down: %d %s", rr.Code, rr.Header().Get("Location"))
	}
	if st, _ := s.StudentByID(1); st == nil || st.RebootID != 0 {
		t.Fatalf("student: %+v", st)
	}
}

func form(method, target string, v url.Values) *http.Request {
	r := httptest.NewRequest(method, target, strings.NewReader(v.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return r
}
