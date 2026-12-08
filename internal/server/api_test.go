package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/CircuitCamel/reboot01-passport/internal/rebootid"
	"github.com/CircuitCamel/reboot01-passport/internal/store"
)

// apiEnv is a test server with a council API token.
type apiEnv struct {
	*testEnv
	token string
}

func newAPIEnvWith(t *testing.T, cfg Config) *apiEnv {
	t.Helper()
	e := &apiEnv{testEnv: newEnvWith(t, cfg)}
	var sess sessionResponse
	decodeAPI(t, e.do(jsonReq("POST", "/api/admin/login", map[string]string{"password": "secret123"}), ""), http.StatusOK, &sess)
	if sess.Token == "" {
		t.Fatal("no token")
	}
	e.token = sess.Token
	return e
}

func newAPIEnv(t *testing.T) *apiEnv { return newAPIEnvWith(t, Config{}) }

func jsonReq(method, path string, body any) *http.Request {
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	r := httptest.NewRequest(method, path, rd)
	if body != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	return r
}

// bearer sends r with the council token (and no cookie).
func (e *apiEnv) bearer(r *http.Request) *httptest.ResponseRecorder {
	r.Header.Set("Authorization", "Bearer "+e.token)
	return e.do(r, "")
}

func (e *apiEnv) call(method, path string, body any) *httptest.ResponseRecorder {
	return e.bearer(jsonReq(method, path, body))
}

func decodeAPI(t *testing.T, rr *httptest.ResponseRecorder, status int, v any) {
	t.Helper()
	if rr.Code != status {
		t.Fatalf("status %d, want %d: %s", rr.Code, status, rr.Body.String())
	}
	if ct := rr.Header().Get("Content-Type"); ct != "application/json" {
		t.Fatalf("content type %q", ct)
	}
	if v != nil {
		if err := json.Unmarshal(rr.Body.Bytes(), v); err != nil {
			t.Fatalf("decode %s: %v", rr.Body.String(), err)
		}
	}
}

func errorCode(rr *httptest.ResponseRecorder) string {
	var e apiError
	json.Unmarshal(rr.Body.Bytes(), &e)
	return e.Error
}

func TestAPIAuth(t *testing.T) {
	e := newAPIEnv(t)

	if rr := e.do(httptest.NewRequest("GET", "/api/admin/students", nil), ""); rr.Code != http.StatusUnauthorized || errorCode(rr) != "unauthorized" {
		t.Fatalf("no credential: %d %s", rr.Code, rr.Body.String())
	}
	if rr := e.do(jsonReq("POST", "/api/admin/login", map[string]string{"password": "wrong"}), ""); rr.Code != http.StatusUnauthorized || errorCode(rr) != "wrong_password" {
		t.Fatalf("wrong password: %d", rr.Code)
	}
	r := httptest.NewRequest("GET", "/api/admin/students", nil)
	r.Header.Set("Authorization", "Bearer 9999999999.deadbeef")
	if rr := e.do(r, ""); rr.Code != http.StatusUnauthorized {
		t.Fatalf("forged token: %d", rr.Code)
	}
	if rr := e.bearer(httptest.NewRequest("GET", "/api/admin/session", nil)); rr.Code != http.StatusOK {
		t.Fatalf("session: %d", rr.Code)
	}
	// The website's admin cookie works on the API, and the API token on
	// the website's admin URLs.
	if rr := e.admin(httptest.NewRequest("GET", "/api/admin/overview", nil), ""); rr.Code != http.StatusOK {
		t.Fatalf("cookie on the API: %d", rr.Code)
	}
	if rr := e.bearer(httptest.NewRequest("GET", "/admin", nil)); rr.Code != http.StatusOK {
		t.Fatalf("token on the website: %d", rr.Code)
	}
	// Logging in needs JSON.
	if rr := e.do(httptest.NewRequest("POST", "/api/admin/login", strings.NewReader("password=secret123")), "application/x-www-form-urlencoded"); rr.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("form login: %d", rr.Code)
	}
}

func TestAPIBesideWebsite(t *testing.T) {
	e := newAPIEnv(t)
	var health map[string]string
	decodeAPI(t, e.do(httptest.NewRequest("GET", "/api/health", nil), ""), http.StatusOK, &health)
	if health["status"] != "ok" {
		t.Fatalf("health: %v", health)
	}
	var cfg map[string]any
	decodeAPI(t, e.do(httptest.NewRequest("GET", "/api/config", nil), ""), http.StatusOK, &cfg)
	if cfg["signin"] != false || cfg["signin_url"] != "/login" {
		t.Fatalf("config: %v", cfg)
	}
	rr := e.do(httptest.NewRequest("GET", "/api/nope", nil), "")
	if rr.Code != http.StatusNotFound || errorCode(rr) != "not_found" || rr.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("unknown endpoint: %d %s", rr.Code, rr.Body.String())
	}
	// The website is still there.
	if body := e.do(httptest.NewRequest("GET", "/", nil), "").Body.String(); !strings.Contains(body, "/static/app.css") {
		t.Error("home page is gone")
	}
	if rr := e.do(httptest.NewRequest("GET", "/static/app.css", nil), ""); rr.Code != 200 {
		t.Errorf("static: %d", rr.Code)
	}
}

func TestAPICORS(t *testing.T) {
	e := newAPIEnvWith(t, Config{CORSOrigins: []string{"https://app.jawaz.test"}})
	preflight := func(origin string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("OPTIONS", "/api/me", nil)
		r.Header.Set("Origin", origin)
		r.Header.Set("Access-Control-Request-Method", "GET")
		return e.do(r, "")
	}
	if rr := preflight("https://app.jawaz.test"); rr.Code != http.StatusNoContent || rr.Header().Get("Access-Control-Allow-Origin") != "https://app.jawaz.test" || rr.Header().Get("Access-Control-Allow-Credentials") != "true" {
		t.Errorf("preflight: %d %v", rr.Code, rr.Header())
	}
	if rr := preflight("https://evil.test"); rr.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Error("unknown origin allowed")
	}
	// Only /api gets CORS headers.
	r := httptest.NewRequest("GET", "/", nil)
	r.Header.Set("Origin", "https://app.jawaz.test")
	if rr := e.do(r, ""); rr.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Error("CORS on a website page")
	}
}

func TestAPIFlow(t *testing.T) {
	e := newAPIEnv(t)

	// Students: one by one, and imported as CSV (body, JSON or multipart).
	var created struct {
		Student  studentJSON
		RebootID rebootLookup `json:"reboot_id"`
	}
	decodeAPI(t, e.call("POST", "/api/admin/students", map[string]string{"name": "Ada Lovelace", "login": "ada", "cohort": "7"}), http.StatusCreated, &created)
	if created.Student.Login != "ada" || created.Student.Cohort != "7" || created.RebootID.Result != "off" || created.Student.QRURL != "/admin/students/1/qr.png" {
		t.Fatalf("created: %+v", created)
	}
	if rr := e.call("POST", "/api/admin/students", map[string]string{"name": "Ada 2", "login": "ada"}); rr.Code != http.StatusConflict || errorCode(rr) != "duplicate" {
		t.Fatalf("duplicate: %d %s", rr.Code, rr.Body.String())
	}
	if rr := e.call("POST", "/api/admin/students", map[string]string{"name": "", "login": "x"}); rr.Code != http.StatusBadRequest || errorCode(rr) != "invalid" {
		t.Fatalf("missing name: %d %s", rr.Code, rr.Body.String())
	}
	if rr := e.call("POST", "/api/admin/students", map[string]string{"nme": "typo"}); rr.Code != http.StatusBadRequest || errorCode(rr) != "bad_request" {
		t.Fatalf("unknown field: %d %s", rr.Code, rr.Body.String())
	}
	r := httptest.NewRequest("POST", "/api/admin/students/import", strings.NewReader("name,login\nAlan Turing,alan\nAda Again,ada\nNoLogin\n"))
	r.Header.Set("Content-Type", "text/csv")
	var imp map[string]int
	decodeAPI(t, e.bearer(r), http.StatusOK, &imp)
	if imp["added"] != 1 || imp["duplicates"] != 1 || imp["invalid"] != 1 {
		t.Fatalf("csv import: %v", imp)
	}
	if rr := e.call("POST", "/api/admin/students/import", map[string]string{"csv": "Grace Hopper,grace"}); rr.Code != 200 || !strings.Contains(rr.Body.String(), `"added":1`) {
		t.Fatalf("json import: %d %s", rr.Code, rr.Body.String())
	}
	body, ct := multipartBody(t, nil, "csv", "s.csv", "Linus,linus\n")
	r = httptest.NewRequest("POST", "/api/admin/students/import", body)
	r.Header.Set("Content-Type", ct)
	if rr := e.bearer(r); rr.Code != 200 || !strings.Contains(rr.Body.String(), `"added":1`) {
		t.Fatalf("file import: %d %s", rr.Code, rr.Body.String())
	}
	r = httptest.NewRequest("POST", "/api/admin/students/import", strings.NewReader("a,\"b"))
	r.Header.Set("Content-Type", "text/csv")
	if rr := e.bearer(r); rr.Code != http.StatusBadRequest || errorCode(rr) != "bad_csv" {
		t.Fatalf("broken csv: %d %s", rr.Code, rr.Body.String())
	}
	var students []studentJSON
	decodeAPI(t, e.call("GET", "/api/admin/students", nil), http.StatusOK, &students)
	if len(students) != 4 {
		t.Fatalf("students: %+v", students)
	}
	ada, _ := e.srv.store.StudentByCode("ada")
	if strings.Contains(e.call("GET", "/api/admin/students", nil).Body.String(), ada.Token) {
		t.Fatal("student list leaks tokens")
	}

	// Events: a built-in stamp, a checked SVG badge, and refusals.
	var ev eventJSON
	decodeAPI(t, e.call("POST", "/api/admin/events", map[string]string{"name": "Hackathon", "date": "2026-12-05", "venue": "Lab", "tagline": "48 hours", "stamp": "hackathon"}), http.StatusCreated, &ev)
	if ev.Stamp != "hackathon" || ev.BadgeURL != "/badge/1.svg" {
		t.Fatalf("event: %+v", ev)
	}
	if rr := e.call("POST", "/api/admin/events", map[string]string{"name": "Bad", "date": "2026-12-01", "venue": "Lab", "badge_svg": `<svg onload="alert(1)"/>`}); rr.Code != 400 || errorCode(rr) != "bad_badge" {
		t.Fatalf("bad svg: %d %s", rr.Code, rr.Body.String())
	}
	if rr := e.call("POST", "/api/admin/events", map[string]string{"name": "Good", "date": "2026-12-01", "venue": "Lab", "badge_svg": sampleSVG}); rr.Code != http.StatusCreated {
		t.Fatalf("good svg: %d %s", rr.Code, rr.Body.String())
	}
	if rr := e.call("POST", "/api/admin/events", map[string]string{"name": "X", "date": "2026-12-05", "venue": "Lab", "stamp": "nope"}); rr.Code != 400 {
		t.Fatalf("unknown stamp: %d", rr.Code)
	}
	if rr := e.call("POST", "/api/admin/events", map[string]string{"name": "X", "date": "2026-12-05", "stamp": "hackathon"}); rr.Code != 400 || !strings.Contains(rr.Body.String(), "Venue is required.") {
		t.Fatalf("no venue: %d %s", rr.Code, rr.Body.String())
	}
	var got eventJSON
	decodeAPI(t, e.call("GET", "/api/admin/events/1", nil), http.StatusOK, &got)
	if got != ev {
		t.Fatalf("GET event: %+v", got)
	}

	// Scanning, the same endpoint the website's scanner uses.
	scan := func(code string) scanResponse {
		var resp scanResponse
		json.Unmarshal(e.call("POST", "/api/admin/scan", scanRequest{EventID: ev.ID, Code: code}).Body.Bytes(), &resp)
		return resp
	}
	if r := scan(ada.Token); r.Status != "awarded" || r.Name != "Ada Lovelace" || r.Badges != 1 {
		t.Fatalf("scan: %+v", r)
	}
	if r := scan("ada"); r.Status != "already" {
		t.Fatalf("scan again: %+v", r)
	}
	var ov map[string]any
	decodeAPI(t, e.call("GET", "/api/admin/overview", nil), http.StatusOK, &ov)
	if ov["students"] != 4.0 || ov["events"] != 2.0 || ov["stamps_given"] != 1.0 {
		t.Fatalf("overview: %v", ov)
	}

	// The student, signed in on the website, reads their passport.
	cookie := e.studentCookie(t, ada)
	get := func(path string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", path, nil)
		r.AddCookie(cookie)
		return e.do(r, "")
	}
	var me studentJSON
	decodeAPI(t, get("/api/me"), http.StatusOK, &me)
	if me.Login != "ada" || me.Stamps != 1 || me.QRURL != "/jawaz/qr.png" {
		t.Fatalf("me: %+v", me)
	}
	var pp passportResponse
	decodeAPI(t, get("/api/me/passport"), http.StatusOK, &pp)
	if len(pp.Spreads) != 3 || pp.Spreads[2].Left.Stamp == nil || pp.Spreads[2].Right.Stamp != nil || pp.QRURL != "/jawaz/qr.png" || !pp.Passport.Current {
		t.Fatalf("passport: %+v", pp)
	}
	st := pp.Stamps[0]
	if st.Name != "Hackathon" || st.Serial != "R01-HK-0002" || st.Date != "05.12.2026" || st.VerifiedBy != store.DefaultVerifier || st.BadgeURL != "/badge/1.svg" {
		t.Fatalf("stamp: %+v", st)
	}
	if pp.ID.Surname != "Lovelace" || pp.ID.Cohort != "7" || len(pp.ID.MRZ1) != 44 {
		t.Fatalf("id page: %+v", pp.ID)
	}
	if strings.Contains(get("/api/me/passport").Body.String(), ada.Token) {
		t.Fatal("passport leaks the token")
	}
	if rr := e.do(httptest.NewRequest("GET", "/api/me", nil), ""); rr.Code != http.StatusUnauthorized || errorCode(rr) != "signed_out" {
		t.Fatalf("signed out: %d", rr.Code)
	}

	// Deleting.
	if rr := e.call("DELETE", "/api/admin/events/1", nil); rr.Code != http.StatusNoContent {
		t.Fatalf("delete event: %d", rr.Code)
	}
	if rr := e.call("DELETE", "/api/admin/events/1", nil); rr.Code != http.StatusNotFound {
		t.Fatalf("delete event again: %d", rr.Code)
	}
	if rr := e.call("DELETE", fmt.Sprintf("/api/admin/students/%d", ada.ID), nil); rr.Code != http.StatusNoContent {
		t.Fatalf("delete student: %d", rr.Code)
	}
	if rr := get("/api/me"); rr.Code != http.StatusUnauthorized {
		t.Fatalf("deleted student still signed in: %d", rr.Code)
	}
}

func TestAPIShelfAndEditions(t *testing.T) {
	e := newAPIEnv(t)
	s := e.srv.store
	e.srv.now = func() time.Time { return day("2026-12-07") }
	ada, _ := s.CreateStudent("Ada Lovelace", "ada")
	alan, _ := s.CreateStudent("Alan Turing", "alan")

	var eds struct {
		Current    editionJSON
		Editions   []editionJSON
		RenewsOn   string `json:"renews_on"`
		NextExpiry string `json:"next_expiry"`
	}
	decodeAPI(t, e.call("GET", "/api/admin/editions", nil), http.StatusOK, &eds)
	if eds.Current.Year != 2027 || eds.RenewsOn != "2028-01-01" || eds.NextExpiry != "2028-12-31" || len(eds.Editions) != 1 {
		t.Fatalf("editions: %+v", eds)
	}
	if rr := e.call("PATCH", "/api/admin/editions/current", expiryRequest{"2027-06-30"}); rr.Code != 200 || !strings.Contains(rr.Body.String(), `"renewed":false`) {
		t.Fatalf("set expiry: %d %s", rr.Code, rr.Body.String())
	}
	if rr := e.call("PATCH", "/api/admin/editions/current", expiryRequest{"nope"}); rr.Code != 400 || errorCode(rr) != "invalid" {
		t.Fatalf("bad date: %d %s", rr.Code, rr.Body.String())
	}
	if rr := e.call("POST", "/api/admin/editions", expiryRequest{"2027-12-31"}); rr.Code != http.StatusCreated {
		t.Fatalf("issue: %d %s", rr.Code, rr.Body.String())
	}

	// Ada now has last year's passport on her shelf; Alan can't open it.
	var pp passportResponse
	decodeAPI(t, e.get(t, "/api/me/passport", ada), http.StatusOK, &pp)
	if len(pp.Shelf) != 1 || pp.Shelf[0].Current {
		t.Fatalf("shelf: %+v", pp.Shelf)
	}
	old := pp.Shelf[0].URL
	var all []passportJSON
	decodeAPI(t, e.get(t, "/api/me/passports", ada), http.StatusOK, &all)
	if len(all) != 2 || !all[0].Current {
		t.Fatalf("passports: %+v", all)
	}
	pp = passportResponse{}
	decodeAPI(t, e.get(t, old, ada), http.StatusOK, &pp)
	if pp.Passport.Current || !pp.ID.Archived || pp.QRURL != "" {
		t.Fatalf("old passport: %+v", pp)
	}
	if rr := e.get(t, old, alan); rr.Code != http.StatusNotFound {
		t.Fatalf("someone else's passport: %d", rr.Code)
	}
}

func TestAPIStamps(t *testing.T) {
	e := newAPIEnv(t)
	var designs []struct {
		Key      string
		ImageURL string `json:"image_url"`
		IconURL  string `json:"icon_url"`
	}
	decodeAPI(t, e.do(httptest.NewRequest("GET", "/api/stamps", nil), ""), http.StatusOK, &designs)
	if len(designs) != len(stampDesigns) {
		t.Fatalf("designs: %+v", designs)
	}
	d := designs[1]
	rr := e.do(httptest.NewRequest("GET", d.ImageURL+"?date=01.02.2027", nil), "")
	if rr.Code != 200 || rr.Header().Get("Content-Type") != "image/svg+xml" || !strings.Contains(rr.Body.String(), "01.02.2027") {
		t.Fatalf("preview: %d", rr.Code)
	}
	if rr := e.do(httptest.NewRequest("GET", d.IconURL, nil), ""); rr.Code != 200 || !strings.Contains(rr.Body.String(), "pp-stamp-icon") {
		t.Fatalf("icon: %d", rr.Code)
	}
	if body := e.do(httptest.NewRequest("GET", d.ImageURL+"?date=%3Cscript%3E", nil), "").Body.String(); strings.Contains(body, "<script>") {
		t.Fatal("date not escaped")
	}
	for _, p := range []string{"/api/stamps/nope.svg", "/api/stamps/nope/icon.svg", "/api/stamps/hackathon"} {
		if rr := e.do(httptest.NewRequest("GET", p, nil), ""); rr.Code != http.StatusNotFound {
			t.Errorf("%s: %d", p, rr.Code)
		}
	}
}

func TestAPIRebootSync(t *testing.T) {
	api := newFakeRebootAPI(t, map[string]rebootid.User{"hadwan": {ID: 1785, FirstName: "Hussain", LastName: "Adwan", Cohort: "4"}})
	e := newAPIEnvWith(t, Config{RebootIDURL: api.URL, RebootIDKey: "test-key"})
	var created struct {
		Student  studentJSON
		RebootID rebootLookup `json:"reboot_id"`
	}
	decodeAPI(t, e.call("POST", "/api/admin/students", map[string]string{"name": "H A", "login": "hadwan"}), http.StatusCreated, &created)
	if created.RebootID.Result != "found" || created.Student.RebootID == nil || *created.Student.RebootID != 1785 || created.Student.Name != "Hussain Adwan" {
		t.Fatalf("created: %+v", created)
	}
	if rr := e.call("POST", "/api/admin/students", map[string]string{"name": "J M", "login": "jmaki"}); !strings.Contains(rr.Body.String(), `"result":"not_found"`) {
		t.Fatalf("not found: %s", rr.Body.String())
	}
	var sync syncResult
	decodeAPI(t, e.call("POST", "/api/admin/students/sync", nil), http.StatusOK, &sync)
	if sync.Updated != 1 || sync.NotFound != 1 {
		t.Fatalf("sync: %+v", sync)
	}

	off := newAPIEnv(t)
	if rr := off.call("POST", "/api/admin/students/sync", nil); rr.Code != http.StatusConflict || errorCode(rr) != "not_configured" {
		t.Fatalf("sync while off: %d", rr.Code)
	}
}
