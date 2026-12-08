package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/CircuitCamel/reboot01-passport/internal/rebootid"
)

// fakeRebootAPI serves the Reboot ID API from users (keyed by lower-case
// login). While down is set it answers 503.
type fakeRebootAPI struct {
	*httptest.Server
	mu    sync.Mutex
	users map[string]rebootid.User
	down  atomic.Bool
	calls atomic.Int32
}

func newFakeRebootAPI(t *testing.T, users map[string]rebootid.User) *fakeRebootAPI {
	f := &fakeRebootAPI{users: users}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.calls.Add(1)
		if f.down.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			json.NewEncoder(w).Encode(map[string]string{"error": "Integration disabled"})
			return
		}
		var req struct{ Logins []string }
		json.NewDecoder(r.Body).Decode(&req)
		found := []rebootid.User{}
		f.mu.Lock()
		for _, l := range req.Logins {
			if u, ok := f.users[strings.ToLower(l)]; ok {
				u.Login = l
				found = append(found, u)
			}
		}
		f.mu.Unlock()
		json.NewEncoder(w).Encode(map[string]any{"users": found})
	}))
	t.Cleanup(f.Close)
	return f
}

func (f *fakeRebootAPI) add(login string, u rebootid.User) {
	f.mu.Lock()
	f.users[login] = u
	f.mu.Unlock()
}

func form(method, target string, v url.Values) *http.Request {
	r := httptest.NewRequest(method, target, strings.NewReader(v.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return r
}

// signInWithGitea goes through /login and the callback (the fake Gitea
// accepts "good-code") and returns the callback response.
func signInWithGitea(t *testing.T, e *testEnv) *httptest.ResponseRecorder {
	t.Helper()
	rr := e.do(httptest.NewRequest("GET", "/login", nil), "")
	loc, _ := url.Parse(rr.Header().Get("Location"))
	cb := httptest.NewRequest("GET", "/auth/callback?code=good-code&state="+loc.Query().Get("state"), nil)
	cb.AddCookie(rr.Result().Cookies()[0])
	return e.do(cb, "")
}

func TestNewAccountFetchesAndStoresRebootData(t *testing.T) {
	// A new student signs in with reboot01: the account is created, and their
	// name, Reboot ID and cohort are fetched and stored before they land on
	// their passport.
	api := newFakeRebootAPI(t, map[string]rebootid.User{"hadwan": {ID: 1785, FirstName: "HUSSAIN", LastName: "ADWAN", Cohort: "4"}})
	var seen url.Values
	gitea := fakeGitea(t, giteaUser{Sub: "77", PreferredUsername: "hadwan", Name: "hadwan"}, &seen)
	e := newEnvWith(t, Config{GiteaURL: gitea.URL, GiteaClientID: "cid", GiteaClientSecret: "cs", RebootIDURL: api.URL, RebootIDKey: "test-key"})

	if rr := signInWithGitea(t, e); rr.Header().Get("Location") != "/jawaz" {
		t.Fatalf("sign-in: %d %s", rr.Code, rr.Header().Get("Location"))
	}
	st, _ := e.srv.store.StudentByCode("hadwan")
	if st.FirstName != "Hussain" || st.LastName != "Adwan" || st.RebootID != 1785 || st.Cohort != "4" {
		t.Fatalf("stored: %+v", st)
	}
	if api.calls.Load() != 1 {
		t.Fatalf("expected one lookup at account creation, got %d", api.calls.Load())
	}
}

func TestRebootIDFailureDoesNotBlockSignIn(t *testing.T) {
	api := newFakeRebootAPI(t, map[string]rebootid.User{})
	api.down.Store(true)
	var seen url.Values
	gitea := fakeGitea(t, giteaUser{Sub: "9", PreferredUsername: "yhk", Name: "Yousif Hamed"}, &seen)
	e := newEnvWith(t, Config{GiteaURL: gitea.URL, GiteaClientID: "cid", GiteaClientSecret: "cs", RebootIDURL: api.URL, RebootIDKey: "test-key"})

	if rr := signInWithGitea(t, e); rr.Code != http.StatusSeeOther || rr.Header().Get("Location") != "/jawaz" {
		t.Fatalf("sign-in with API down: %d %s", rr.Code, rr.Header().Get("Location"))
	}
	if st, _ := e.srv.store.StudentByCode("yhk"); st == nil || st.RebootID != 0 {
		t.Fatalf("student: %+v", st)
	}
}

func TestRebootIDFromTheDashboard(t *testing.T) {
	api := newFakeRebootAPI(t, map[string]rebootid.User{
		"hadwan": {ID: 1785, FirstName: "Hussain", LastName: "Adwan", Cohort: "4"},
		"yhk":    {ID: 10346, FirstName: "Yousif", LastName: "Hamed", Cohort: "8"},
	})
	e := newEnvWith(t, Config{RebootIDURL: api.URL, RebootIDKey: "test-key"})
	s := e.srv.store
	add := func(name, code string) string {
		return flashMsg(e.admin(form("POST", "/admin/students", url.Values{"name": {name}, "student_code": {code}}), ""))
	}

	// Adding a student looks them up right away and says what was found.
	if msg := add("H A", "HAdwan"); msg != "Added Hussain Adwan. Reboot ID 1785, cohort 4." {
		t.Errorf("found: %q", msg)
	}
	if st, _ := s.StudentByCode("hadwan"); st.FirstName != "Hussain" || st.RebootID != 1785 || st.PassportNo != 0 {
		t.Fatalf("after add: %+v", st)
	}
	if msg := add("Jamal Maki", "jmaki"); msg != "Added Jamal Maki. Not found in Reboot ID, so their name stays as entered." {
		t.Errorf("not found: %q", msg)
	}

	// API down when the account is created: reported, then retried later.
	api.down.Store(true)
	if msg := add("late comer", "late"); !strings.Contains(msg, "Reboot ID lookup failed") || !strings.Contains(msg, "retried automatically") {
		t.Errorf("down: %q", msg)
	}
	api.down.Store(false)
	api.add("late", rebootid.User{ID: 555, FirstName: "Late", LastName: "Comer", Cohort: "9"})
	e.srv.SyncMissingRebootProfiles()
	if st, _ := s.StudentByCode("late"); st.RebootID != 555 || st.Cohort != "9" || st.DisplayName() != "Late Comer" {
		t.Fatalf("after retry: %+v", st)
	}

	// Import: found and not-found students; the message reports both.
	body, ct := multipartBody(t, map[string]string{"csv_text": "Yousif,yhk\nJ M,jmaki2,Cohort 9"}, "", "", "")
	if msg := flashMsg(e.admin(httptest.NewRequest("POST", "/admin/students/import", body), ct)); !strings.Contains(msg, "2 added") || !strings.Contains(msg, "Reboot ID sync: 1 updated, 1 not found.") {
		t.Fatalf("import msg: %q", msg)
	}
	if st, _ := s.StudentByCode("jmaki2"); st.Cohort != "Cohort 9" || st.RebootID != 0 {
		t.Fatalf("not-found student must keep their data: %+v", st)
	}

	// The ID page uses the API's names, Reboot ID and cohort.
	yhk, _ := s.StudentByCode("yhk")
	html := e.get(t, "/jawaz", yhk).Body.String()
	for _, want := range []string{">Hamed<", ">Yousif<", "Reboot ID", ">10346<", ">8<", "PEBHRHAMED&lt;&lt;YOUSIF&lt;"} {
		if !strings.Contains(html, want) {
			t.Errorf("ID page missing %q", want)
		}
	}

	// The sync button looks everyone up again.
	if msg := flashMsg(e.admin(httptest.NewRequest("POST", "/admin/students/sync", nil), "")); msg != "Reboot ID sync: 3 updated, 2 not found." {
		t.Fatalf("sync msg: %q", msg)
	}

	// The dashboard offers the button and the CSV export carries the fields.
	if !strings.Contains(e.admin(httptest.NewRequest("GET", "/admin", nil), "").Body.String(), "Sync with Reboot ID") {
		t.Error("no sync button")
	}
	csv := e.admin(httptest.NewRequest("GET", "/admin/students.csv", nil), "").Body.String()
	if !strings.Contains(csv, "first_name,last_name,reboot_id,cohort") || !strings.Contains(csv, "Hussain,Adwan,1785,4") {
		t.Errorf("csv: %s", csv)
	}
}

func TestDashboardWarnsWhenLookupsAreOff(t *testing.T) {
	e := newEnv(t) // no REBOOT_ID_API_KEY
	if body := e.admin(httptest.NewRequest("GET", "/admin", nil), "").Body.String(); !strings.Contains(body, "Reboot ID lookups are off") {
		t.Error("no warning while lookups are off")
	}
	if e.srv.reboot != nil {
		t.Error("lookups on without a key")
	}
}
