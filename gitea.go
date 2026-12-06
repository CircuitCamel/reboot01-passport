package main

import (
	"context"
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
	studentCookie  = "passport_me"
	oauthCookieTTL = 10 * time.Minute
)

type GiteaUser struct {
	Sub               string `json:"sub"`
	Name              string `json:"name"`
	PreferredUsername string `json:"preferred_username"`
}

func (c Config) giteaEnabled() bool  { return c.GiteaClientID != "" && c.GiteaClientSecret != "" }
func (c Config) redirectURI() string { return c.BaseURL + "/auth/callback" }

var httpClient = &http.Client{Timeout: 15 * time.Second}

func randomString() string { return base64.RawURLEncoding.EncodeToString([]byte(newToken())) }

func pkceChallenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// handleGiteaLogin starts the OAuth flow (authorization code + PKCE).
func (a *App) handleGiteaLogin(w http.ResponseWriter, r *http.Request) {
	if !a.cfg.giteaEnabled() {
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
		Secure:   a.cfg.secureCookies(),
		SameSite: http.SameSiteLaxMode, // must survive the top-level redirect back from Gitea
	})
	q := url.Values{
		"client_id":             {a.cfg.GiteaClientID},
		"redirect_uri":          {a.cfg.redirectURI()},
		"response_type":         {"code"},
		"scope":                 {"openid profile"},
		"state":                 {state},
		"code_challenge":        {pkceChallenge(verifier)},
		"code_challenge_method": {"S256"},
	}
	http.Redirect(w, r, a.cfg.GiteaURL+"/login/oauth/authorize?"+q.Encode(), http.StatusSeeOther)
}

// handleGiteaCallback finishes the flow and sends the student to their passport.
func (a *App) handleGiteaCallback(w http.ResponseWriter, r *http.Request) {
	if !a.cfg.giteaEnabled() {
		http.NotFound(w, r)
		return
	}
	fail := func(code int, msg string) {
		w.WriteHeader(code)
		a.render(w, r, "home", map[string]any{"Error": msg, "GiteaEnabled": true})
	}

	c, err := r.Cookie(oauthCookie)
	http.SetCookie(w, &http.Cookie{Name: oauthCookie, Path: "/auth/", MaxAge: -1, HttpOnly: true, Secure: a.cfg.secureCookies(), SameSite: http.SameSiteLaxMode})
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

	user, err := a.giteaExchange(r.Context(), q.Get("code"), verifier)
	if err != nil {
		log.Printf("gitea sign-in: %v", err)
		fail(http.StatusBadGateway, "Could not reach reboot01. Please try again.")
		return
	}
	st, err := a.store.StudentForGitea(user.Sub, user.PreferredUsername, user.Name)
	if err != nil {
		log.Printf("gitea sign-in for %q: %v", user.PreferredUsername, err)
		fail(http.StatusConflict, "Could not open your passport: "+err.Error())
		return
	}

	// Remember the passport on this device so the home page can link to it.
	http.SetCookie(w, &http.Cookie{
		Name:     studentCookie,
		Value:    st.Token,
		Path:     "/",
		MaxAge:   int((365 * 24 * time.Hour).Seconds()),
		HttpOnly: true,
		Secure:   a.cfg.secureCookies(),
		SameSite: http.SameSiteLaxMode,
	})
	http.Redirect(w, r, "/p/"+st.Token, http.StatusSeeOther)
}

// giteaExchange trades the authorization code for a token and fetches userinfo.
func (a *App) giteaExchange(ctx context.Context, code, verifier string) (*GiteaUser, error) {
	form := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {a.cfg.redirectURI()},
		"client_id":     {a.cfg.GiteaClientID},
		"client_secret": {a.cfg.GiteaClientSecret},
		"code_verifier": {verifier},
	}
	req, _ := http.NewRequestWithContext(ctx, "POST", a.cfg.GiteaURL+"/login/oauth/access_token", strings.NewReader(form.Encode()))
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

	req, _ = http.NewRequestWithContext(ctx, "GET", a.cfg.GiteaURL+"/login/oauth/userinfo", nil)
	req.Header.Set("Authorization", "Bearer "+tok.AccessToken)
	req.Header.Set("Accept", "application/json")
	var u GiteaUser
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

// handleSignOut forgets the remembered passport on this device.
func (a *App) handleSignOut(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{Name: studentCookie, Path: "/", MaxAge: -1, HttpOnly: true, Secure: a.cfg.secureCookies(), SameSite: http.SameSiteLaxMode})
	http.Redirect(w, r, "/", http.StatusSeeOther)
}
