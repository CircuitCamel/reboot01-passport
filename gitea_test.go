package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestStudentForGitea(t *testing.T) {
	s := testStore(t)

	// Pre-imported by an admin; username matches case-insensitively.
	pre, _ := s.CreateStudent("Ada Lovelace", "ADA")
	st, err := s.StudentForGitea("101", "ada", "Ada L.")
	if err != nil || st.ID != pre.ID || st.Name != "Ada Lovelace" {
		t.Fatalf("expected to link pre-imported student, got %+v, %v", st, err)
	}
	// Same account again -> same passport, even if the username changed.
	st, err = s.StudentForGitea("101", "ada-renamed", "Ada")
	if err != nil || st.ID != pre.ID {
		t.Fatalf("expected same student by sub, got %+v, %v", st, err)
	}
	// New account -> new passport, name falls back to username.
	st, err = s.StudentForGitea("202", "alan", "")
	if err != nil || st.StudentCode != "alan" || st.Name != "alan" {
		t.Fatalf("expected new student, got %+v, %v", st, err)
	}
	// A different account can't take over a linked username.
	if _, err := s.StudentForGitea("303", "alan", "Imposter"); err == nil {
		t.Fatal("expected error when username is linked to another account")
	}
	if _, err := s.StudentForGitea("", "x", "x"); err == nil {
		t.Fatal("expected error for missing sub")
	}
}

func TestMigrateAddsGiteaColumnToOldDB(t *testing.T) {
	path := t.TempDir() + "/old.db"
	s, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	// Simulate a database from before the Gitea integration.
	if _, err := s.db.Exec(`DROP INDEX students_gitea_sub; ALTER TABLE students DROP COLUMN gitea_sub`); err != nil {
		t.Fatal(err)
	}
	s.Close()
	s, err = OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if ok, _ := s.hasColumn("students", "gitea_sub"); !ok {
		t.Fatal("gitea_sub column not re-added")
	}
}

func fakeGitea(t *testing.T, user GiteaUser, seen *url.Values) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("POST /login/oauth/access_token", func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		*seen = r.PostForm
		if r.PostForm.Get("code") != "good-code" {
			w.WriteHeader(http.StatusBadRequest)
			json.NewEncoder(w).Encode(map[string]string{"error": "invalid_grant"})
			return
		}
		json.NewEncoder(w).Encode(map[string]string{"access_token": "tok123", "token_type": "bearer"})
	})
	mux.HandleFunc("GET /login/oauth/userinfo", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok123" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		json.NewEncoder(w).Encode(user)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func TestGiteaSignIn(t *testing.T) {
	var seen url.Values
	gitea := fakeGitea(t, GiteaUser{Sub: "42", PreferredUsername: "grace", Name: "Grace Hopper"}, &seen)

	s := testStore(t)
	app, err := NewApp(Config{
		AdminPassword: "secret123", BaseURL: "http://passport.test",
		GiteaURL: gitea.URL, GiteaClientID: "cid", GiteaClientSecret: "csecret",
	}, s)
	if err != nil {
		t.Fatal(err)
	}
	h := app.Routes()
	serve := func(r *http.Request) *httptest.ResponseRecorder {
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, r)
		return rr
	}

	// Home offers the sign-in button.
	if rr := serve(httptest.NewRequest("GET", "/", nil)); !strings.Contains(rr.Body.String(), `href="/login"`) {
		t.Fatal("home page has no sign-in link")
	}

	// /login redirects to Gitea with PKCE and sets the state cookie.
	rr := serve(httptest.NewRequest("GET", "/login", nil))
	loc, _ := url.Parse(rr.Header().Get("Location"))
	q := loc.Query()
	if !strings.HasPrefix(loc.String(), gitea.URL+"/login/oauth/authorize?") ||
		q.Get("client_id") != "cid" || q.Get("redirect_uri") != "http://passport.test/auth/callback" ||
		q.Get("code_challenge_method") != "S256" || q.Get("state") == "" {
		t.Fatalf("bad authorize redirect: %s", loc)
	}
	var stateCookie *http.Cookie
	for _, c := range rr.Result().Cookies() {
		if c.Name == oauthCookie {
			stateCookie = c
		}
	}
	if stateCookie == nil {
		t.Fatal("no oauth state cookie")
	}
	_, verifier, _ := strings.Cut(stateCookie.Value, ".")
	if pkceChallenge(verifier) != q.Get("code_challenge") {
		t.Fatal("PKCE challenge doesn't match verifier")
	}

	callback := func(query string, withCookie bool) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "/auth/callback?"+query, nil)
		if withCookie {
			r.AddCookie(stateCookie)
		}
		return serve(r)
	}

	// Wrong state, missing cookie and a bad code are all rejected.
	if rr := callback("code=good-code&state=wrong", true); rr.Code != http.StatusBadRequest {
		t.Fatalf("wrong state: %d", rr.Code)
	}
	if rr := callback("code=good-code&state="+q.Get("state"), false); rr.Code != http.StatusBadRequest {
		t.Fatalf("missing cookie: %d", rr.Code)
	}
	if rr := callback("code=bad-code&state="+q.Get("state"), true); rr.Code != http.StatusBadGateway {
		t.Fatalf("bad code: %d", rr.Code)
	}

	// Happy path: passport is created and the student is redirected to it.
	rr = callback("code=good-code&state="+q.Get("state"), true)
	if rr.Code != http.StatusSeeOther || !strings.HasPrefix(rr.Header().Get("Location"), "/p/") {
		t.Fatalf("callback: %d %s %s", rr.Code, rr.Header().Get("Location"), rr.Body.String())
	}
	if seen.Get("code_verifier") != verifier || seen.Get("client_secret") != "csecret" {
		t.Fatalf("token request missing PKCE verifier or secret: %v", seen)
	}
	students, _ := s.ListStudents()
	if len(students) != 1 || students[0].Name != "Grace Hopper" || students[0].StudentCode != "grace" {
		t.Fatalf("students = %+v", students)
	}

	// Home page now remembers the passport.
	var me *http.Cookie
	for _, c := range rr.Result().Cookies() {
		if c.Name == studentCookie {
			me = c
		}
	}
	r := httptest.NewRequest("GET", "/", nil)
	r.AddCookie(me)
	if body := serve(r).Body.String(); !strings.Contains(body, "/p/"+students[0].Token) {
		t.Fatal("home page doesn't link to remembered passport")
	}
}

func TestGiteaDisabledWithoutCredentials(t *testing.T) {
	e := newEnv(t) // no Gitea config
	if rr := e.do(httptest.NewRequest("GET", "/login", nil), ""); rr.Code != http.StatusNotFound {
		t.Fatalf("/login without config: %d", rr.Code)
	}
	if rr := e.do(httptest.NewRequest("GET", "/", nil), ""); strings.Contains(rr.Body.String(), `href="/login"`) {
		t.Fatal("home shows sign-in when disabled")
	}
}
