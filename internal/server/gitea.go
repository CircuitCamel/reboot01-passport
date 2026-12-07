package server

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Sign in with reboot01: the reboot01 Gitea (learn.reboot01.com/git) is an
// OAuth2/OpenID Connect provider. Students log in there and we create or find
// their passport from the account's userinfo.

const (
	oauthCookie    = "passport_oauth"
	oauthCookieTTL = 10 * time.Minute
)

type giteaUser struct {
	Sub               string `json:"sub"`
	Name              string `json:"name"`
	PreferredUsername string `json:"preferred_username"`
}

func (c Config) redirectURI() string { return c.BaseURL + "/auth/callback" }

var httpClient = &http.Client{Timeout: 15 * time.Second}

// randomString is 43 random URL-safe characters (the shortest PKCE verifier).
func randomString() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

func pkceChallenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// handleGiteaLogin starts the OAuth flow (authorization code + PKCE).
func (s *Server) handleGiteaLogin(w http.ResponseWriter, r *http.Request) {
	if !s.cfg.giteaEnabled() {
		http.Error(w, "reboot01 sign-in is not configured.", http.StatusNotFound)
		return
	}
	state, verifier := randomString(), randomString()
	http.SetCookie(w, &http.Cookie{
		Name:     oauthCookie,
		Value:    state + "." + verifier,
		Path:     "/auth/",
		MaxAge:   int(oauthCookieTTL.Seconds()),
		HttpOnly: true,
		Secure:   s.cfg.secureCookies(),
		SameSite: http.SameSiteLaxMode, // must survive the top-level redirect back from Gitea
	})
	q := url.Values{
		"client_id":             {s.cfg.GiteaClientID},
		"redirect_uri":          {s.cfg.redirectURI()},
		"response_type":         {"code"},
		"scope":                 {"openid profile"},
		"state":                 {state},
		"code_challenge":        {pkceChallenge(verifier)},
		"code_challenge_method": {"S256"},
	}
	http.Redirect(w, r, s.cfg.GiteaURL+"/login/oauth/authorize?"+q.Encode(), http.StatusSeeOther)
}

// handleGiteaCallback finishes the flow and sends the student to their passport.
func (s *Server) handleGiteaCallback(w http.ResponseWriter, r *http.Request) {
	if !s.cfg.giteaEnabled() {
		http.NotFound(w, r)
		return
	}
	fail := func(code int, msg string) {
		w.WriteHeader(code)
		s.render(w, "home", map[string]any{"Error": msg, "GiteaEnabled": true})
	}

	c, err := r.Cookie(oauthCookie)
	http.SetCookie(w, &http.Cookie{Name: oauthCookie, Path: "/auth/", MaxAge: -1, HttpOnly: true, Secure: s.cfg.secureCookies(), SameSite: http.SameSiteLaxMode})
	if err != nil {
		fail(http.StatusBadRequest, "Your sign-in session expired. Please try again.")
		return
	}
	state, verifier, _ := strings.Cut(c.Value, ".")
	q := r.URL.Query()
	if e := q.Get("error"); e != "" {
		fail(http.StatusUnauthorized, "reboot01 sign-in was cancelled.")
		return
	}
	if state == "" || verifier == "" || q.Get("state") != state || q.Get("code") == "" {
		fail(http.StatusBadRequest, "Sign-in could not be verified. Please try again.")
		return
	}

	user, err := s.giteaExchange(r.Context(), q.Get("code"), verifier)
	if err != nil {
		log.Printf("gitea sign-in: %v", err)
		fail(http.StatusBadGateway, "Could not reach reboot01. Please try again.")
		return
	}
	st, err := s.store.StudentForGitea(user.Sub, user.PreferredUsername, user.Name)
	if err != nil {
		log.Printf("gitea sign-in for %q: %v", user.PreferredUsername, err)
		fail(http.StatusConflict, "Could not open your passport: "+err.Error())
		return
	}
	// Refresh name, Reboot id and cohort from the Reboot ID API (best effort).
	st, _, _ = s.syncRebootProfile(st)

	s.setStudentSession(w, st)
	http.Redirect(w, r, "/jawaz", http.StatusSeeOther)
}

// giteaExchange trades the authorization code for a token and fetches userinfo.
func (s *Server) giteaExchange(ctx context.Context, code, verifier string) (*giteaUser, error) {
	form := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {s.cfg.redirectURI()},
		"client_id":     {s.cfg.GiteaClientID},
		"client_secret": {s.cfg.GiteaClientSecret},
		"code_verifier": {verifier},
	}
	req, _ := http.NewRequestWithContext(ctx, "POST", s.cfg.GiteaURL+"/login/oauth/access_token", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	var tok struct {
		AccessToken string `json:"access_token"`
		Error       string `json:"error"`
		Description string `json:"error_description"`
	}
	if err := doJSON(req, &tok); err != nil {
		return nil, fmt.Errorf("token exchange: %w", err)
	}
	if tok.AccessToken == "" {
		return nil, fmt.Errorf("token exchange: %s %s", tok.Error, tok.Description)
	}

	req, _ = http.NewRequestWithContext(ctx, "GET", s.cfg.GiteaURL+"/login/oauth/userinfo", nil)
	req.Header.Set("Authorization", "Bearer "+tok.AccessToken)
	req.Header.Set("Accept", "application/json")
	var u giteaUser
	if err := doJSON(req, &u); err != nil {
		return nil, fmt.Errorf("userinfo: %w", err)
	}
	if u.Sub == "" || u.PreferredUsername == "" {
		return nil, errors.New("userinfo: missing sub or preferred_username")
	}
	return &u, nil
}

func doJSON(req *http.Request, v any) error {
	resp, err := httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d: %.200s", resp.StatusCode, body)
	}
	return json.Unmarshal(body, v)
}
