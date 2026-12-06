package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	sessionCookie = "passport_admin"
	sessionTTL    = 7 * 24 * time.Hour
)

// sessionKey derives the cookie signing key from a random secret stored in the
// DB and the admin password, so changing the password logs everyone out.
func sessionKey(dbSecret, password string) []byte {
	m := hmac.New(sha256.New, []byte(dbSecret))
	m.Write([]byte("admin-session|" + password))
	return m.Sum(nil)
}

func (a *App) sign(exp int64) string {
	m := hmac.New(sha256.New, a.sessionKey)
	m.Write([]byte("admin|" + strconv.FormatInt(exp, 10)))
	return hex.EncodeToString(m.Sum(nil))
}

func (a *App) setSession(w http.ResponseWriter) {
	exp := time.Now().Add(sessionTTL).Unix()
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookie,
		Value:    strconv.FormatInt(exp, 10) + "." + a.sign(exp),
		Path:     "/",
		MaxAge:   int(sessionTTL.Seconds()),
		HttpOnly: true,
		Secure:   a.cfg.secureCookies(),
		SameSite: http.SameSiteStrictMode,
	})
}

func (a *App) clearSession(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookie, Value: "", Path: "/", MaxAge: -1,
		HttpOnly: true, Secure: a.cfg.secureCookies(), SameSite: http.SameSiteStrictMode,
	})
}

func (a *App) isAdmin(r *http.Request) bool {
	c, err := r.Cookie(sessionCookie)
	if err != nil {
		return false
	}
	expStr, sig, ok := strings.Cut(c.Value, ".")
	if !ok {
		return false
	}
	exp, err := strconv.ParseInt(expStr, 10, 64)
	if err != nil || time.Now().Unix() > exp {
		return false
	}
	return hmac.Equal([]byte(sig), []byte(a.sign(exp)))
}

// defaultVerifier is who verifies stamps while there is one shared admin
// login. With separate admin accounts, adminName will return the account's name.
const defaultVerifier = "Event Organisers"

// adminName is the name recorded as "Verified by" on stamps this admin awards.
func (a *App) adminName(r *http.Request) string { return defaultVerifier }

func (a *App) checkPassword(pw string) bool {
	// Hash both sides so the comparison is constant-time regardless of length.
	x := sha256.Sum256([]byte(pw))
	y := sha256.Sum256([]byte(a.cfg.AdminPassword))
	return subtle.ConstantTimeCompare(x[:], y[:]) == 1
}

// requireAdmin protects admin pages (redirect to login) and APIs (401).
func (a *App) requireAdmin(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if a.isAdmin(r) {
			next(w, r)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/admin/api/") {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"status": "unauthorized", "message": "Log in again."})
			return
		}
		http.Redirect(w, r, "/admin/login?next="+url.QueryEscape(r.URL.RequestURI()), http.StatusSeeOther)
	}
}

func (a *App) handleLoginPage(w http.ResponseWriter, r *http.Request) {
	if a.isAdmin(r) {
		http.Redirect(w, r, safeNext(r.URL.Query().Get("next")), http.StatusSeeOther)
		return
	}
	a.render(w, r, "login", map[string]any{"Next": r.URL.Query().Get("next")})
}

func (a *App) handleLogin(w http.ResponseWriter, r *http.Request) {
	next := safeNext(r.FormValue("next"))
	if !a.checkPassword(r.FormValue("password")) {
		time.Sleep(700 * time.Millisecond) // slow down guessing
		w.WriteHeader(http.StatusUnauthorized)
		a.render(w, r, "login", map[string]any{"Next": next, "Error": "Wrong password."})
		return
	}
	a.setSession(w)
	http.Redirect(w, r, next, http.StatusSeeOther)
}

func (a *App) handleLogout(w http.ResponseWriter, r *http.Request) {
	a.clearSession(w)
	http.Redirect(w, r, "/admin/login", http.StatusSeeOther)
}

// safeNext only allows local admin paths as redirect targets.
func safeNext(next string) string {
	if strings.HasPrefix(next, "/admin") && !strings.HasPrefix(next, "//") && !strings.Contains(next, `\`) {
		return next
	}
	return "/admin"
}
