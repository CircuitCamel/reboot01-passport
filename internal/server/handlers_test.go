package server

import (
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/CircuitCamel/reboot01-passport/internal/store"
)

type testEnv struct {
	srv   *Server
	h     http.Handler
	token string // council bearer token
}

const sampleSVG = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 10 10"><circle cx="5" cy="5" r="4" fill="gold"/></svg>`

func testStore(t *testing.T) *store.Store {
	t.Helper()
	s, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

// newEnvWith is a server on an empty database, with the council logged in.
func newEnvWith(t *testing.T, cfg Config) *testEnv {
	t.Helper()
	cfg.AdminPassword = "secret123"
	if cfg.BaseURL == "" {
		cfg.BaseURL = "http://test"
	}
	srv, err := New(cfg, testStore(t))
	if err != nil {
		t.Fatal(err)
	}
	env := &testEnv{srv: srv, h: srv.Routes()}

	rr := env.do(jsonReq("POST", "/api/admin/login", map[string]string{"password": "secret123"}))
	var sess sessionResponse
	decode(t, rr, http.StatusOK, &sess)
	if sess.Token == "" {
		t.Fatal("no session token")
	}
	env.token = sess.Token
	return env
}

func newEnv(t *testing.T) *testEnv { return newEnvWith(t, Config{}) }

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

func (e *testEnv) do(r *http.Request) *httptest.ResponseRecorder {
	rr := httptest.NewRecorder()
	e.h.ServeHTTP(rr, r)
	return rr
}

// admin sends r as the logged-in council.
func (e *testEnv) admin(r *http.Request) *httptest.ResponseRecorder {
	r.Header.Set("Authorization", "Bearer "+e.token)
	return e.do(r)
}

// adminJSON sends a JSON request as the council.
func (e *testEnv) adminJSON(method, path string, body any) *httptest.ResponseRecorder {
	return e.admin(jsonReq(method, path, body))
}

// get requests path as the student (signed out when st is nil).
func (e *testEnv) get(t *testing.T, path string, st *store.Student) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest("GET", path, nil)
	if st != nil {
		r.AddCookie(e.studentCookie(t, st))
	}
	return e.do(r)
}

// decode checks the status and reads the JSON body into v.
func decode(t *testing.T, rr *httptest.ResponseRecorder, status int, v any) {
	t.Helper()
	if rr.Code != status {
		t.Fatalf("status %d, want %d: %s", rr.Code, status, rr.Body.String())
	}
	if ct := rr.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Fatalf("content type %q", ct)
	}
	if v != nil {
		if err := json.Unmarshal(rr.Body.Bytes(), v); err != nil {
			t.Fatalf("decode %s: %v", rr.Body.String(), err)
		}
	}
}

// errorCode is the "error" field of an error response.
func errorCode(rr *httptest.ResponseRecorder) string {
	var e apiError
	json.Unmarshal(rr.Body.Bytes(), &e)
	return e.Error
}

func message(rr *httptest.ResponseRecorder) string {
	var m struct{ Message string }
	json.Unmarshal(rr.Body.Bytes(), &m)
	return m.Message
}

func multipartBody(t *testing.T, fields map[string]string, fileField, fileName, fileContent string) (*bytes.Buffer, string) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for k, v := range fields {
		mw.WriteField(k, v)
	}
	if fileField != "" {
		fw, _ := mw.CreateFormFile(fileField, fileName)
		fw.Write([]byte(fileContent))
	}
	mw.Close()
	return &buf, mw.FormDataContentType()
}

// importCSV imports students as the council and returns the result.
func (e *testEnv) importCSV(t *testing.T, csv string) importResult {
	t.Helper()
	r := httptest.NewRequest("POST", "/api/admin/students/import", strings.NewReader(csv))
	r.Header.Set("Content-Type", "text/csv")
	var res importResult
	decode(t, e.admin(r), http.StatusOK, &res)
	return res
}

func TestAuth(t *testing.T) {
	e := newEnv(t)

	if rr := e.do(httptest.NewRequest("GET", "/api/admin/students", nil)); rr.Code != http.StatusUnauthorized || errorCode(rr) != "unauthorized" {
		t.Fatalf("no credential: %d %s", rr.Code, rr.Body.String())
	}
	if rr := e.do(jsonReq("POST", "/api/admin/login", map[string]string{"password": "wrong"})); rr.Code != http.StatusUnauthorized || errorCode(rr) != "wrong_password" {
		t.Fatalf("wrong password: %d", rr.Code)
	}
	r := httptest.NewRequest("GET", "/api/admin/students", nil)
	r.Header.Set("Authorization", "Bearer 9999999999.deadbeef")
	if rr := e.do(r); rr.Code != http.StatusUnauthorized {
		t.Fatalf("forged token accepted: %d", rr.Code)
	}
	if rr := e.admin(httptest.NewRequest("GET", "/api/admin/session", nil)); rr.Code != http.StatusOK {
		t.Fatalf("session: %d", rr.Code)
	}

	// The login also sets a cookie, which works instead of the header.
	rr := e.do(jsonReq("POST", "/api/admin/login", map[string]string{"password": "secret123"}))
	var cookie *http.Cookie
	for _, c := range rr.Result().Cookies() {
		if c.Name == adminCookie {
			cookie = c
		}
	}
	if cookie == nil || !cookie.HttpOnly || cookie.SameSite != http.SameSiteStrictMode {
		t.Fatalf("admin cookie: %+v", cookie)
	}
	r = httptest.NewRequest("GET", "/api/admin/overview", nil)
	r.AddCookie(cookie)
	if rr := e.do(r); rr.Code != http.StatusOK {
		t.Fatalf("cookie auth: %d", rr.Code)
	}

	// Logging in needs JSON.
	r = httptest.NewRequest("POST", "/api/admin/login", strings.NewReader("password=secret123"))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if rr := e.do(r); rr.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("form login: %d", rr.Code)
	}
}

func TestPublicEndpoints(t *testing.T) {
	e := newEnv(t)
	var health map[string]string
	decode(t, e.do(httptest.NewRequest("GET", "/api/health", nil)), http.StatusOK, &health)
	if health["status"] != "ok" {
		t.Fatalf("health: %v", health)
	}
	var cfg map[string]any
	decode(t, e.do(httptest.NewRequest("GET", "/api/config", nil)), http.StatusOK, &cfg)
	if cfg["signin"] != false || cfg["apple_wallet"] != false {
		t.Fatalf("config: %v", cfg)
	}
	rr := e.do(httptest.NewRequest("GET", "/nope", nil))
	if rr.Code != http.StatusNotFound || errorCode(rr) != "not_found" {
		t.Fatalf("unknown path: %d %s", rr.Code, rr.Body.String())
	}
	// The old HTML pages are gone.
	for _, p := range []string{"/", "/jawaz", "/admin", "/static/app.css"} {
		if rr := e.do(httptest.NewRequest("GET", p, nil)); rr.Code != http.StatusNotFound {
			t.Errorf("%s: %d", p, rr.Code)
		}
	}
	if h := rr.Header(); h.Get("X-Content-Type-Options") != "nosniff" || h.Get("Cache-Control") != "no-store" {
		t.Errorf("headers: %v", h)
	}
}

func TestCORS(t *testing.T) {
	e := newEnvWith(t, Config{BaseURL: "https://api.jawaz.test", FrontendURL: "https://jawaz.test", CORSOrigins: []string{"http://localhost:5173"}})
	preflight := func(origin string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("OPTIONS", "/api/me", nil)
		r.Header.Set("Origin", origin)
		r.Header.Set("Access-Control-Request-Method", "GET")
		return e.do(r)
	}
	for _, o := range []string{"https://jawaz.test", "http://localhost:5173"} {
		rr := preflight(o)
		if rr.Code != http.StatusNoContent || rr.Header().Get("Access-Control-Allow-Origin") != o || rr.Header().Get("Access-Control-Allow-Credentials") != "true" {
			t.Errorf("%s preflight: %d %v", o, rr.Code, rr.Header())
		}
	}
	if rr := preflight("https://evil.test"); rr.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Error("unknown origin allowed")
	}
	r := httptest.NewRequest("GET", "/api/health", nil)
	r.Header.Set("Origin", "https://jawaz.test")
	if rr := e.do(r); rr.Header().Get("Access-Control-Allow-Origin") != "https://jawaz.test" {
		t.Error("no CORS header on a real request")
	}
}

func TestFullFlow(t *testing.T) {
	e := newEnv(t)

	// Import students via CSV (with header, a duplicate and an invalid row).
	res := e.importCSV(t, "name,login\nAda Lovelace,S001\nAlan Turing,S002\nAda Again,S001\nNoCode\n")
	if res.Added != 2 || res.Duplicates != 1 || res.Invalid != 1 || !strings.Contains(res.Message, "2 added, 1 already existed, 1 invalid") {
		t.Fatalf("import = %+v", res)
	}

	// Malicious badge is rejected.
	rr := e.adminJSON("POST", "/api/admin/events", map[string]string{"name": "Bad", "date": "2026-12-01", "venue": "Lab", "badge_svg": `<svg onload="alert(1)"/>`})
	if rr.Code != http.StatusBadRequest || errorCode(rr) != "bad_badge" || !strings.HasPrefix(message(rr), "Badge rejected") {
		t.Fatalf("bad svg: %d %s", rr.Code, rr.Body.String())
	}

	// Good badge is accepted, as a multipart upload.
	body, ct := multipartBody(t, map[string]string{"name": "Hackathon", "date": "2026-12-01", "venue": "Lab"}, "badge", "b.svg", sampleSVG)
	r := httptest.NewRequest("POST", "/api/admin/events", body)
	r.Header.Set("Content-Type", ct)
	var ev eventJSON
	decode(t, e.admin(r), http.StatusCreated, &ev)
	if ev.Name != "Hackathon" || ev.BadgeURL != "/api/badges/1.svg" {
		t.Fatalf("event: %+v", ev)
	}

	var events []eventJSON
	decode(t, e.admin(httptest.NewRequest("GET", "/api/admin/events", nil)), http.StatusOK, &events)
	var students []studentJSON
	decode(t, e.admin(httptest.NewRequest("GET", "/api/admin/students", nil)), http.StatusOK, &students)
	if len(events) != 1 || len(students) != 2 {
		t.Fatalf("events=%d students=%d", len(events), len(students))
	}
	if strings.Contains(e.admin(httptest.NewRequest("GET", "/api/admin/students", nil)).Body.String(), "token") {
		t.Fatal("student list leaks tokens")
	}
	ada, _ := e.srv.store.StudentByID(students[0].ID)

	scan := func(code string) scanResponse {
		var resp scanResponse
		json.Unmarshal(e.adminJSON("POST", "/api/admin/scan", scanRequest{EventID: ev.ID, Code: code}).Body.Bytes(), &resp)
		return resp
	}
	if r := scan("http://test/p/" + ada.Token); r.Status != "awarded" || r.Name != "Ada Lovelace" || r.Badges != 1 {
		t.Fatalf("first scan = %+v", r)
	}
	if r := scan(strings.ToUpper(ada.Token)); r.Status != "already" {
		t.Fatalf("second scan = %+v", r)
	}
	if r := scan("https://example.com/hello"); r.Status != "unknown" {
		t.Fatalf("garbage scan = %+v", r)
	}
	if r := scan(strings.Repeat("a", 32)); r.Status != "unknown" {
		t.Fatalf("unknown token scan = %+v", r)
	}
	if rr := e.adminJSON("POST", "/api/admin/scan", scanRequest{EventID: 99, Code: ada.Token}); rr.Code != http.StatusNotFound || !strings.Contains(rr.Body.String(), "bad_event") {
		t.Fatalf("missing event: %d %s", rr.Code, rr.Body.String())
	}

	// Signed in as Ada: cover, inside cover + ID page, and a spread with her
	// Hackathon stamp (p. 02) and an empty page (p. 03).
	var pp passportResponse
	decode(t, e.get(t, "/api/me/passport", ada), http.StatusOK, &pp)
	if len(pp.Spreads) != 3 || pp.Spreads[2].Label != "Pages 2–3" || pp.Spreads[2].Left.Stamp.Name != "Hackathon" || pp.Spreads[2].Right.Stamp != nil {
		t.Fatalf("spreads: %+v", pp.Spreads)
	}
	if pp.ID.Surname != "Lovelace" || pp.Stamps[0].BadgeURL != "/api/badges/1.svg" || pp.QRURL != "/api/me/qr.png" || !pp.Passport.Current {
		t.Fatalf("passport: %+v", pp)
	}
	if strings.Contains(e.get(t, "/api/me/passport", ada).Body.String(), ada.Token) {
		t.Fatal("passport leaks the token")
	}

	// Her QR, and the council's copy for printing, encode just the token.
	rr = e.get(t, "/api/me/qr.png", ada)
	if rr.Code != 200 || rr.Header().Get("Content-Type") != "image/png" || rr.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("qr: %d %v", rr.Code, rr.Header())
	}
	if rr := e.admin(httptest.NewRequest("GET", "/api/admin/students/1/qr.png", nil)); rr.Code != 200 {
		t.Fatalf("admin qr: %d", rr.Code)
	}
	if rr := e.do(httptest.NewRequest("GET", "/api/admin/students/1/qr.png", nil)); rr.Code != http.StatusUnauthorized {
		t.Fatalf("admin qr without login: %d", rr.Code)
	}

	rr = e.do(httptest.NewRequest("GET", "/api/badges/1.svg", nil))
	if rr.Code != 200 || rr.Header().Get("Content-Type") != "image/svg+xml" || !strings.Contains(rr.Header().Get("Content-Security-Policy"), "sandbox") {
		t.Fatalf("badge: %d %v", rr.Code, rr.Header())
	}

	var one studentJSON
	decode(t, e.admin(httptest.NewRequest("GET", "/api/admin/students/1", nil)), http.StatusOK, &one)
	if one.Login != "S001" || one.Stamps != 1 || one.QRURL != "/api/admin/students/1/qr.png" {
		t.Fatalf("student: %+v", one)
	}
	if rr := e.admin(httptest.NewRequest("GET", "/api/admin/students/export.csv", nil)); rr.Code != 200 || !strings.HasPrefix(rr.Header().Get("Content-Type"), "text/csv") {
		t.Fatalf("export: %d", rr.Code)
	}

	// Deleting: the event (and its stamps), then the student.
	if rr := e.admin(httptest.NewRequest("DELETE", "/api/admin/events/1", nil)); rr.Code != http.StatusNoContent {
		t.Fatalf("delete event: %d", rr.Code)
	}
	if rr := e.admin(httptest.NewRequest("DELETE", "/api/admin/events/1", nil)); rr.Code != http.StatusNotFound {
		t.Fatalf("delete event again: %d", rr.Code)
	}
	if rr := e.admin(httptest.NewRequest("DELETE", "/api/admin/students/1", nil)); rr.Code != http.StatusNoContent {
		t.Fatalf("delete student: %d", rr.Code)
	}
	if rr := e.admin(httptest.NewRequest("GET", "/api/admin/students/1", nil)); rr.Code != http.StatusNotFound {
		t.Fatalf("deleted student: %d", rr.Code)
	}
}

func TestCreateStudentErrors(t *testing.T) {
	e := newEnv(t)
	if rr := e.adminJSON("POST", "/api/admin/students", map[string]string{"name": "Ada", "login": "ada", "cohort": "7"}); rr.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rr.Code, rr.Body.String())
	}
	if rr := e.adminJSON("POST", "/api/admin/students", map[string]string{"name": "Ada 2", "login": "ada"}); rr.Code != http.StatusConflict || errorCode(rr) != "duplicate" {
		t.Fatalf("duplicate: %d %s", rr.Code, rr.Body.String())
	}
	if rr := e.adminJSON("POST", "/api/admin/students", map[string]string{"name": "", "login": "x"}); rr.Code != http.StatusBadRequest || errorCode(rr) != "invalid" {
		t.Fatalf("missing name: %d %s", rr.Code, rr.Body.String())
	}
	if rr := e.adminJSON("POST", "/api/admin/students", map[string]string{"nme": "typo"}); rr.Code != http.StatusBadRequest || errorCode(rr) != "bad_request" {
		t.Fatalf("unknown field: %d %s", rr.Code, rr.Body.String())
	}
	// CSV as JSON and as a multipart upload.
	if rr := e.adminJSON("POST", "/api/admin/students/import", map[string]string{"csv": "Alan Turing,alan"}); rr.Code != 200 || !strings.Contains(rr.Body.String(), `"added":1`) {
		t.Fatalf("json import: %d %s", rr.Code, rr.Body.String())
	}
	body, ct := multipartBody(t, nil, "csv", "s.csv", "Grace Hopper,grace\n")
	r := httptest.NewRequest("POST", "/api/admin/students/import", body)
	r.Header.Set("Content-Type", ct)
	if rr := e.admin(r); rr.Code != 200 || !strings.Contains(rr.Body.String(), `"added":1`) {
		t.Fatalf("file import: %d %s", rr.Code, rr.Body.String())
	}
	r = httptest.NewRequest("POST", "/api/admin/students/import", strings.NewReader("a,\"b"))
	r.Header.Set("Content-Type", "text/csv")
	if rr := e.admin(r); rr.Code != http.StatusBadRequest || errorCode(rr) != "bad_csv" {
		t.Fatalf("broken csv: %d %s", rr.Code, rr.Body.String())
	}
}

// studentCookie returns a valid signed-in cookie for st.
func (e *testEnv) studentCookie(t *testing.T, st *store.Student) *http.Cookie {
	t.Helper()
	rr := httptest.NewRecorder()
	e.srv.setStudentSession(rr, st)
	for _, c := range rr.Result().Cookies() {
		if c.Name == studentCookie {
			return c
		}
	}
	t.Fatal("no student cookie set")
	return nil
}

func TestPassportAccessControl(t *testing.T) {
	e := newEnv(t)
	ada, _ := e.srv.store.CreateStudent("Ada Lovelace", "ada")
	alan, _ := e.srv.store.CreateStudent("Alan Turing", "alan")

	get := func(path string, c *http.Cookie) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", path, nil)
		if c != nil {
			r.AddCookie(c)
		}
		return e.do(r)
	}
	signedOut := func(name string, rr *httptest.ResponseRecorder) {
		t.Helper()
		if rr.Code != http.StatusUnauthorized || errorCode(rr) != "signed_out" {
			t.Errorf("%s: got %d %s, want 401 signed_out", name, rr.Code, rr.Body.String())
		}
	}

	// Signed out: no passport, no QR.
	signedOut("no cookie", get("/api/me/passport", nil))
	signedOut("no cookie qr", get("/api/me/qr.png", nil))

	// Knowing someone's token (e.g. from their QR) isn't enough to sign in as them.
	signedOut("raw token cookie", get("/api/me", &http.Cookie{Name: studentCookie, Value: ada.Token}))
	good := e.studentCookie(t, ada)
	parts := strings.Split(good.Value, ".")
	forged := &http.Cookie{Name: studentCookie, Value: alan.Token + "." + parts[1] + "." + parts[2]}
	signedOut("ada's signature on alan's token", get("/api/me", forged))
	expired := &http.Cookie{Name: studentCookie, Value: ada.Token + ".1." + e.srv.studentSignature(ada.Token, 1)}
	signedOut("expired", get("/api/me", expired))

	// Each student sees only their own passport.
	var me studentJSON
	decode(t, get("/api/me", good), http.StatusOK, &me)
	if me.Login != "ada" || me.Name != "Ada Lovelace" || me.QRURL != "/api/me/qr.png" {
		t.Errorf("ada's /api/me: %+v", me)
	}
	if body := get("/api/me/passport", e.studentCookie(t, alan)).Body.String(); !strings.Contains(body, "Turing") || strings.Contains(body, "Lovelace") {
		t.Error("alan's session didn't show exactly alan's passport")
	}

	// Deleting the student ends their session.
	e.srv.store.DeleteStudent(ada.ID)
	signedOut("deleted student", get("/api/me", good))

	// Sign out clears the cookie.
	rr := e.do(httptest.NewRequest("POST", "/api/auth/signout", nil))
	cleared := false
	for _, c := range rr.Result().Cookies() {
		if c.Name == studentCookie && c.MaxAge < 0 {
			cleared = true
		}
	}
	if rr.Code != http.StatusNoContent || !cleared {
		t.Error("sign out didn't clear the session cookie")
	}
}

func TestParseToken(t *testing.T) {
	tok := strings.Repeat("ab", 16)
	for _, in := range []string{tok, " " + tok + " ", "http://x/p/" + tok, "https://x/p/" + tok + "#1", "https://x/p/" + tok + "/qr.png"} {
		if got, ok := parseToken(in); !ok || got != tok {
			t.Errorf("parseToken(%q) = %q, %v", in, got, ok)
		}
	}
	for _, in := range []string{"", "abc", tok + "ff", "http://x/q/" + tok + "x"} {
		if _, ok := parseToken(in); ok {
			t.Errorf("parseToken(%q) should fail", in)
		}
	}
}
