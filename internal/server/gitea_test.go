package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func fakeGitea(t *testing.T, user giteaUser, seen *url.Values) *httptest.Server {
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
	gitea := fakeGitea(t, giteaUser{Sub: "42", PreferredUsername: "grace", Name: "Grace Hopper"}, &seen)

	e := newEnvWith(t, Config{BaseURL: "http://passport.test", FrontendURL: "https://jawaz.test", GiteaURL: gitea.URL, GiteaClientID: "cid", GiteaClientSecret: "csecret"})
	s, h := e.srv.store, e.h
	serve := func(r *http.Request) *httptest.ResponseRecorder {
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, r)
		return rr
	}

	var cfg map[string]any
	decode(t, serve(httptest.NewRequest("GET", "/api/config", nil)), http.StatusOK, &cfg)
	if cfg["signin"] != true || cfg["signin_url"] != "/api/auth/login" {
		t.Fatalf("config: %v", cfg)
	}

	// /api/auth/login redirects to Gitea with PKCE and sets the state cookie.
	rr := serve(httptest.NewRequest("GET", "/api/auth/login", nil))
	loc, _ := url.Parse(rr.Header().Get("Location"))
	q := loc.Query()
	if !strings.HasPrefix(loc.String(), gitea.URL+"/login/oauth/authorize?") ||
		q.Get("client_id") != "cid" || q.Get("redirect_uri") != "http://passport.test/api/auth/callback" ||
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
		r := httptest.NewRequest("GET", "/api/auth/callback?"+query, nil)
		if withCookie {
			r.AddCookie(stateCookie)
		}
		return serve(r)
	}

	// Wrong state, missing cookie and a bad code all go back to the frontend
	// with the reason.
	for query, want := range map[string]string{
		"code=good-code&state=wrong":                  "unverified",
		"error=access_denied&state=" + q.Get("state"): "cancelled",
		"code=bad-code&state=" + q.Get("state"):       "unreachable",
	} {
		rr := callback(query, true)
		if rr.Code != http.StatusSeeOther || rr.Header().Get("Location") != "https://jawaz.test/?signin_error="+want {
			t.Errorf("%s: %d %s", query, rr.Code, rr.Header().Get("Location"))
		}
	}
	if rr := callback("code=good-code&state="+q.Get("state"), false); rr.Header().Get("Location") != "https://jawaz.test/?signin_error=expired" {
		t.Fatalf("missing cookie: %s", rr.Header().Get("Location"))
	}

	// Happy path: passport is created and the student is sent to it.
	rr = callback("code=good-code&state="+q.Get("state"), true)
	if rr.Code != http.StatusSeeOther || rr.Header().Get("Location") != "https://jawaz.test/jawaz" {
		t.Fatalf("callback: %d %s %s", rr.Code, rr.Header().Get("Location"), rr.Body.String())
	}
	if seen.Get("code_verifier") != verifier || seen.Get("client_secret") != "csecret" {
		t.Fatalf("token request missing PKCE verifier or secret: %v", seen)
	}
	students, _ := s.ListStudents()
	if len(students) != 1 || students[0].Name != "Grace Hopper" || students[0].StudentCode != "grace" {
		t.Fatalf("students = %+v", students)
	}

	// The session cookie signs them in to the API.
	var me *http.Cookie
	for _, c := range rr.Result().Cookies() {
		if c.Name == studentCookie {
			me = c
		}
	}
	r := httptest.NewRequest("GET", "/api/me", nil)
	r.AddCookie(me)
	if body := serve(r).Body.String(); !strings.Contains(body, `"login":"grace"`) {
		t.Fatalf("/api/me after sign-in: %s", body)
	}
}

func TestGiteaDisabledWithoutCredentials(t *testing.T) {
	e := newEnv(t) // no Gitea config
	for _, p := range []string{"/api/auth/login", "/api/auth/callback"} {
		if rr := e.do(httptest.NewRequest("GET", p, nil)); rr.Code != http.StatusNotFound || errorCode(rr) != "not_configured" {
			t.Fatalf("%s without config: %d", p, rr.Code)
		}
	}
}
