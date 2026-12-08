package server

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/CircuitCamel/reboot01-passport/internal/store"
)

// Two signed cookies:
//
//   - council (admin): "<expiry>.<signature>", after the shared password;
//   - student: "<token>.<expiry>.<signature>", after signing in with reboot01.
//     /jawaz shows the passport of whoever is signed in. There is no
//     per-student URL, so nobody can open someone else's passport, even if
//     they have seen that student's QR code (which holds the token).

const (
	adminCookie   = "passport_admin"
	adminTTL      = 7 * 24 * time.Hour
	studentCookie = "jawaz_session"
	studentTTL    = 90 * 24 * time.Hour
)

func hmacSum(key []byte, msg string) []byte {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(msg))
	return m.Sum(nil)
}

func (s *Server) setCookie(w http.ResponseWriter, name, value string, ttl time.Duration, sameSite http.SameSite) {
	http.SetCookie(w, &http.Cookie{
		Name: name, Value: value, Path: "/", MaxAge: int(ttl.Seconds()),
		HttpOnly: true, Secure: s.cfg.secureCookies(), SameSite: sameSite,
	})
}

// ---- council ----

func (s *Server) adminSignature(exp int64) string {
	return hex.EncodeToString(hmacSum(s.adminKey, "admin|"+strconv.FormatInt(exp, 10)))
}

// adminToken is the council credential: "Authorization: Bearer <token>"
// (API clients) or the session cookie (the website). Both hold the same
// "<expiry>.<signature>" value.
func adminToken(r *http.Request) string {
	if tok, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); ok {
		return strings.TrimSpace(tok)
	}
	if c, err := r.Cookie(adminCookie); err == nil {
		return c.Value
	}
	return ""
}

// adminExpiry checks the council credential and returns when it expires.
func (s *Server) adminExpiry(r *http.Request) (time.Time, bool) {
	expStr, sig, _ := strings.Cut(adminToken(r), ".")
	exp, err := strconv.ParseInt(expStr, 10, 64)
	if err != nil || time.Now().Unix() > exp || !hmac.Equal([]byte(sig), []byte(s.adminSignature(exp))) {
		return time.Time{}, false
	}
	return time.Unix(exp, 0), true
}

func (s *Server) isAdmin(r *http.Request) bool {
	_, ok := s.adminExpiry(r)
	return ok
}

// newAdminToken starts a council session that lasts adminTTL.
func (s *Server) newAdminToken() (string, time.Time) {
	exp := time.Now().Add(adminTTL).Unix()
	return strconv.FormatInt(exp, 10) + "." + s.adminSignature(exp), time.Unix(exp, 0)
}

// adminName is the name recorded as "Verified by" on stamps this admin
// awards. With one shared council login it is always the council.
func (s *Server) adminName(r *http.Request) string { return store.DefaultVerifier }

// requireAdmin protects admin pages (redirect to login) and APIs (401).
func (s *Server) requireAdmin(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.isAdmin(r) {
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

func (s *Server) handleLoginPage(w http.ResponseWriter, r *http.Request) {
	if s.isAdmin(r) {
		http.Redirect(w, r, safeNext(r.URL.Query().Get("next")), http.StatusSeeOther)
		return
	}
	s.render(w, "login", map[string]any{"Next": r.URL.Query().Get("next")})
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	next := safeNext(r.FormValue("next"))
	if !s.checkAdminPassword(r.FormValue("password")) {
		w.WriteHeader(http.StatusUnauthorized)
		s.render(w, "login", map[string]any{"Next": next, "Error": "Wrong password."})
		return
	}
	token, _ := s.newAdminToken()
	s.setCookie(w, adminCookie, token, adminTTL, http.SameSiteStrictMode)
	http.Redirect(w, r, next, http.StatusSeeOther)
}

// checkAdminPassword compares in constant time and is slow on failure, to
// slow down guessing.
func (s *Server) checkAdminPassword(password string) bool {
	// Hash both sides so the comparison takes the same time whatever the length.
	given, want := sha256.Sum256([]byte(password)), sha256.Sum256([]byte(s.cfg.AdminPassword))
	if subtle.ConstantTimeCompare(given[:], want[:]) != 1 {
		time.Sleep(700 * time.Millisecond)
		return false
	}
	return true
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	s.setCookie(w, adminCookie, "", -time.Second, http.SameSiteStrictMode)
	http.Redirect(w, r, "/admin/login", http.StatusSeeOther)
}

// safeNext only allows local admin paths as redirect targets.
func safeNext(next string) string {
	if strings.HasPrefix(next, "/admin") && !strings.HasPrefix(next, "//") && !strings.Contains(next, `\`) {
		return next
	}
	return "/admin"
}

// ---- students ----

func (s *Server) studentSignature(token string, exp int64) string {
	return hex.EncodeToString(hmacSum(s.studentKey, "student|"+token+"|"+strconv.FormatInt(exp, 10)))
}

func (s *Server) setStudentSession(w http.ResponseWriter, st *store.Student) {
	exp := time.Now().Add(studentTTL).Unix()
	// Lax: it is set during the redirect back from reboot01.
	s.setCookie(w, studentCookie, st.Token+"."+strconv.FormatInt(exp, 10)+"."+s.studentSignature(st.Token, exp), studentTTL, http.SameSiteLaxMode)
}

func (s *Server) clearStudentSession(w http.ResponseWriter) {
	s.setCookie(w, studentCookie, "", -time.Second, http.SameSiteLaxMode)
}

// currentStudent returns the signed-in student, or nil. A deleted student or
// an invalid or expired cookie counts as signed out.
func (s *Server) currentStudent(r *http.Request) (*store.Student, error) {
	c, err := r.Cookie(studentCookie)
	if err != nil {
		return nil, nil
	}
	parts := strings.Split(c.Value, ".")
	if len(parts) != 3 {
		return nil, nil
	}
	token, sig := parts[0], parts[2]
	exp, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil || time.Now().Unix() > exp || !hmac.Equal([]byte(sig), []byte(s.studentSignature(token, exp))) {
		return nil, nil
	}
	st, err := s.store.StudentByToken(token)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	}
	return st, err
}

// requireStudent loads the signed-in student or sends the visitor to sign in.
func (s *Server) requireStudent(w http.ResponseWriter, r *http.Request) (*store.Student, bool) {
	st, err := s.currentStudent(r)
	if err != nil {
		serverError(w, err)
		return nil, false
	}
	if st == nil {
		s.clearStudentSession(w)
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return nil, false
	}
	return st, true
}

func (s *Server) handleSignOut(w http.ResponseWriter, r *http.Request) {
	s.clearStudentSession(w)
	http.Redirect(w, r, "/", http.StatusSeeOther)
}
