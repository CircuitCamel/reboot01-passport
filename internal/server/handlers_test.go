package server

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/CircuitCamel/reboot01-passport/internal/store"
	"github.com/CircuitCamel/reboot01-passport/web"
)

type testEnv struct {
	srv    *Server
	h      http.Handler
	cookie *http.Cookie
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

	// log in
	rr := env.do(httptest.NewRequest("POST", "/admin/login", strings.NewReader("password=secret123&next=/admin")), "application/x-www-form-urlencoded")
	if rr.Code != http.StatusSeeOther {
		t.Fatalf("login status = %d", rr.Code)
	}
	for _, c := range rr.Result().Cookies() {
		if c.Name == adminCookie {
			env.cookie = c
		}
	}
	if env.cookie == nil {
		t.Fatal("no session cookie")
	}
	return env
}

func newEnv(t *testing.T) *testEnv { return newEnvWith(t, Config{}) }

// get requests path as the student (signed out when st is nil).
func (e *testEnv) get(t *testing.T, path string, st *store.Student) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest("GET", path, nil)
	if st != nil {
		r.AddCookie(e.studentCookie(t, st))
	}
	return e.do(r, "")
}

func (e *testEnv) do(r *http.Request, ctype string) *httptest.ResponseRecorder {
	if ctype != "" {
		r.Header.Set("Content-Type", ctype)
	}
	rr := httptest.NewRecorder()
	e.h.ServeHTTP(rr, r)
	return rr
}

func (e *testEnv) admin(r *http.Request, ctype string) *httptest.ResponseRecorder {
	r.AddCookie(e.cookie)
	return e.do(r, ctype)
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

func flashMsg(rr *httptest.ResponseRecorder) string {
	u, _ := url.Parse(rr.Header().Get("Location"))
	return u.Query().Get("msg")
}

func TestAuth(t *testing.T) {
	e := newEnv(t)

	rr := e.do(httptest.NewRequest("GET", "/admin", nil), "")
	if rr.Code != http.StatusSeeOther || !strings.HasPrefix(rr.Header().Get("Location"), "/admin/login") {
		t.Fatalf("unauthenticated /admin: %d %s", rr.Code, rr.Header().Get("Location"))
	}
	rr = e.do(httptest.NewRequest("POST", "/admin/api/scan", strings.NewReader("{}")), "application/json")
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated API: %d", rr.Code)
	}
	rr = e.do(httptest.NewRequest("POST", "/admin/login", strings.NewReader("password=wrong")), "application/x-www-form-urlencoded")
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("wrong password: %d", rr.Code)
	}
	r := httptest.NewRequest("GET", "/admin", nil)
	r.AddCookie(&http.Cookie{Name: adminCookie, Value: "9999999999.deadbeef"})
	if rr := e.do(r, ""); rr.Code != http.StatusSeeOther {
		t.Fatalf("forged cookie accepted: %d", rr.Code)
	}
	if rr := e.admin(httptest.NewRequest("GET", "/admin", nil), ""); rr.Code != http.StatusOK {
		t.Fatalf("admin dashboard: %d", rr.Code)
	}
	if got := safeNext("//evil.example"); got != "/admin" {
		t.Fatalf("safeNext allowed open redirect: %s", got)
	}
}

func TestFullFlow(t *testing.T) {
	e := newEnv(t)

	// Import students via pasted CSV (with header, a duplicate and an invalid row).
	body, ct := multipartBody(t, map[string]string{"csv_text": "name,student_code\nAda Lovelace,S001\nAlan Turing,S002\nAda Again,S001\nNoCode\n"}, "", "", "")
	rr := e.admin(httptest.NewRequest("POST", "/admin/students/import", body), ct)
	if msg := flashMsg(rr); !strings.Contains(msg, "2 added, 1 already existed, 1 invalid") {
		t.Fatalf("import msg = %q", msg)
	}

	// Malicious badge is rejected.
	body, ct = multipartBody(t, map[string]string{"name": "Bad", "date": "2026-12-01", "venue": "Lab"}, "badge", "b.svg", `<svg onload="alert(1)"/>`)
	rr = e.admin(httptest.NewRequest("POST", "/admin/events", body), ct)
	if msg := flashMsg(rr); !strings.HasPrefix(msg, "Badge rejected") {
		t.Fatalf("bad svg msg = %q", msg)
	}

	// Good badge is accepted.
	body, ct = multipartBody(t, map[string]string{"name": "Hackathon", "date": "2026-12-01", "venue": "Lab"}, "badge", "b.svg", sampleSVG)
	rr = e.admin(httptest.NewRequest("POST", "/admin/events", body), ct)
	if msg := flashMsg(rr); !strings.Contains(msg, "Created event Hackathon") {
		t.Fatalf("create event msg = %q", msg)
	}
	events, _ := e.srv.store.ListEvents()
	students, _ := e.srv.store.ListStudents()
	if len(events) != 1 || len(students) != 2 {
		t.Fatalf("events=%d students=%d", len(events), len(students))
	}
	ev, ada := events[0], students[0]

	scan := func(code string) scanResponse {
		b, _ := json.Marshal(scanRequest{EventID: ev.ID, Code: code})
		rr := e.admin(httptest.NewRequest("POST", "/admin/api/scan", bytes.NewReader(b)), "application/json")
		var resp scanResponse
		json.NewDecoder(rr.Body).Decode(&resp)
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

	// Signed in as Ada, /jawaz shows cover, inside cover + ID page, and a
	// spread with her Hackathon stamp (p. 02) and an empty page (p. 03).
	r := httptest.NewRequest("GET", "/jawaz", nil)
	r.AddCookie(e.studentCookie(t, &ada))
	rr = e.do(r, "")
	html := rr.Body.String()
	if rr.Code != 200 || !strings.Contains(html, "Pages 2–3") || !strings.Contains(html, "Hackathon") || !strings.Contains(html, "Space for your next stamp") || !strings.Contains(html, "Lovelace") {
		t.Fatalf("passport page: %d\n%s", rr.Code, html)
	}
	if strings.Contains(html, ada.Token) {
		t.Fatal("passport page leaks the token")
	}

	// Her QR, and the admin's copy for printing, encode just the token.
	r = httptest.NewRequest("GET", "/jawaz/qr.png", nil)
	r.AddCookie(e.studentCookie(t, &ada))
	rr = e.do(r, "")
	if rr.Code != 200 || rr.Header().Get("Content-Type") != "image/png" || rr.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("qr: %d %v", rr.Code, rr.Header())
	}
	if rr := e.admin(httptest.NewRequest("GET", "/admin/students/1/qr.png", nil), ""); rr.Code != 200 {
		t.Fatalf("admin qr: %d", rr.Code)
	}
	if rr := e.do(httptest.NewRequest("GET", "/admin/students/1/qr.png", nil), ""); rr.Code != http.StatusSeeOther {
		t.Fatalf("admin qr without login: %d", rr.Code)
	}

	rr = e.do(httptest.NewRequest("GET", "/badge/1.svg", nil), "")
	if rr.Code != 200 || rr.Header().Get("Content-Type") != "image/svg+xml" || !strings.Contains(rr.Header().Get("Content-Security-Policy"), "sandbox") {
		t.Fatalf("badge: %d %v", rr.Code, rr.Header())
	}

	// Static assets are embedded.
	for _, p := range []string{"/static/passport.js", "/static/passport.css", "/static/brand/reboot01-logo.webp", "/static/fonts/space-grotesk-latin-700-normal.woff2", "/static/theme.js", "/static/app.css", "/static/app.js", "/static/scan.js", "/static/vendor/jsQR.js"} {
		if rr := e.do(httptest.NewRequest("GET", p, nil), ""); rr.Code != 200 {
			t.Errorf("%s: %d", p, rr.Code)
		}
	}

	// Admin pages render.
	for _, p := range []string{"/admin/scan", "/admin/scan?event=1", "/admin/print", "/admin/students.csv"} {
		if rr := e.admin(httptest.NewRequest("GET", p, nil), ""); rr.Code != 200 {
			t.Errorf("%s: %d", p, rr.Code)
		}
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
		return e.do(r, "")
	}
	redirectsHome := func(name string, rr *httptest.ResponseRecorder) {
		t.Helper()
		if rr.Code != http.StatusSeeOther || rr.Header().Get("Location") != "/" {
			t.Errorf("%s: got %d %q, want redirect to /", name, rr.Code, rr.Header().Get("Location"))
		}
	}

	// Signed out: no passport, no QR.
	redirectsHome("no cookie", get("/jawaz", nil))
	redirectsHome("no cookie qr", get("/jawaz/qr.png", nil))

	// Old token URLs are gone.
	if rr := get("/p/"+ada.Token, nil); rr.Code != http.StatusNotFound {
		t.Errorf("/p/{token} still served: %d", rr.Code)
	}

	// Knowing someone's token (e.g. from their QR) isn't enough to sign in as them.
	redirectsHome("raw token cookie", get("/jawaz", &http.Cookie{Name: studentCookie, Value: ada.Token}))
	good := e.studentCookie(t, ada)
	parts := strings.Split(good.Value, ".")
	forged := &http.Cookie{Name: studentCookie, Value: alan.Token + "." + parts[1] + "." + parts[2]}
	redirectsHome("ada's signature on alan's token", get("/jawaz", forged))
	expired := &http.Cookie{Name: studentCookie, Value: ada.Token + ".1." + e.srv.studentSignature(ada.Token, 1)}
	redirectsHome("expired", get("/jawaz", expired))

	// Each student sees only their own passport.
	if body := get("/jawaz", good).Body.String(); !strings.Contains(body, "Lovelace") || strings.Contains(body, "Turing") {
		t.Error("ada's session didn't show exactly ada's passport")
	}
	if body := get("/jawaz", e.studentCookie(t, alan)).Body.String(); !strings.Contains(body, "Turing") || strings.Contains(body, "Lovelace") {
		t.Error("alan's session didn't show exactly alan's passport")
	}

	// Deleting the student ends their session.
	e.srv.store.DeleteStudent(ada.ID)
	redirectsHome("deleted student", get("/jawaz", good))

	// Sign out clears the cookie.
	r := httptest.NewRequest("POST", "/signout", nil)
	rr := e.do(r, "")
	cleared := false
	for _, c := range rr.Result().Cookies() {
		if c.Name == studentCookie && c.MaxAge < 0 {
			cleared = true
		}
	}
	if !cleared {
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

func TestOnlyIntraThemes(t *testing.T) {
	for _, f := range []string{"static/app.css", "static/passport.css", "static/theme.js", "templates/base.html"} {
		b, err := web.Files.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(strings.ToLower(string(b)), `data-theme="pixel"`) || strings.Contains(string(b), "'pixel'") || strings.Contains(string(b), "ico-pixel") {
			t.Errorf("%s still has the Pixel theme", f)
		}
	}
	for _, old := range []string{"static/fonts/VT323-Regular.ttf", "static/style.css", "static/fonts/ibm-plex-sans-latin-400-normal.woff2"} {
		if _, err := web.Files.ReadFile(old); err == nil {
			t.Errorf("%s is still bundled", old)
		}
	}
}

func TestNewDesignPages(t *testing.T) {
	e := newEnv(t)

	// Sign-in and council login use the design's stylesheet and components.
	home := e.do(httptest.NewRequest("GET", "/", nil), "").Body.String()
	if !strings.Contains(home, "/static/app.css") || !strings.Contains(home, `class="hdr"`) || strings.Contains(home, "/static/style.css") {
		t.Error("home page isn't on the new design")
	}
	rr := e.do(httptest.NewRequest("POST", "/admin/login", strings.NewReader("password=wrong")), "application/x-www-form-urlencoded")
	if body := rr.Body.String(); !strings.Contains(body, `aria-invalid="true"`) || !strings.Contains(body, "Wrong password.") || strings.Contains(body, `value="wrong"`) {
		t.Error("wrong-password state missing (or the password was echoed back)")
	}

	// Errors from the event form come back red with the form open.
	body, ct := multipartBody(t, map[string]string{"name": "X", "date": "2026-12-05", "venue": "Lab", "stamp": ""}, "", "", "")
	rr = e.admin(httptest.NewRequest("POST", "/admin/events", body), ct)
	loc := rr.Header().Get("Location")
	if !strings.Contains(loc, "t=err") || !strings.Contains(loc, "f=event") {
		t.Fatalf("event error redirect: %s", loc)
	}
	dash := e.admin(httptest.NewRequest("GET", loc, nil), "").Body.String()
	if !strings.Contains(dash, "banner banner-err") || !strings.Contains(dash, `id="new-event" data-open="true"`) {
		t.Error("error banner / open form missing")
	}

	// Successes are green; the form is closed once events exist.
	body, ct = multipartBody(t, map[string]string{"name": "Demo Day", "date": "2026-12-05", "venue": "Lab", "stamp": "demo-day"}, "", "", "")
	loc = e.admin(httptest.NewRequest("POST", "/admin/events", body), ct).Header().Get("Location")
	dash = e.admin(httptest.NewRequest("GET", loc, nil), "").Body.String()
	for _, want := range []string{"banner banner-ok", `id="new-event" data-open="false"`, "Council dashboard", `data-confirm="event" data-target="Demo Day"`, `id="confirm-dialog"`, `aria-label="Demo Day stamp"`} {
		if !strings.Contains(dash, want) {
			t.Errorf("dashboard missing %q", want)
		}
	}
	if strings.Contains(dash, ` style="`) {
		t.Error("inline styles would be blocked by the CSP")
	}
}
