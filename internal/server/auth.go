package server

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/CircuitCamel/reboot01-passport/internal/store"
)

// Two kinds of signed credentials:
//
//   - council (admin): "<expiry>.<signature>", after the shared password.
//     Sent as the passport_admin cookie or as "Authorization: Bearer <token>".
//   - student: "<token>.<expiry>.<signature>" in the jawaz_session cookie,
//     after signing in with reboot01. /api/me is whoever is signed in; there
//     is no per-student endpoint, so nobody can open someone else's passport,
//     even if they have seen that student's QR code (which holds the token).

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

// adminToken is the council credential from the Authorization header or,
// failing that, the cookie.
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

// adminName is the name recorded as "Verified by" on stamps this admin
// awards. With one shared council login it is always the council.
func (s *Server) adminName(r *http.Request) string { return store.DefaultVerifier }

func (s *Server) requireAdmin(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if _, ok := s.adminExpiry(r); !ok {
			writeError(w, http.StatusUnauthorized, "unauthorized", "Log in as the council first.")
			return
		}
		next(w, r)
	}
}

type loginRequest struct {
	Password string `json:"password"`
}

type sessionResponse struct {
	Token     string    `json:"token,omitempty"`
	ExpiresAt time.Time `json:"expires_at"`
}

// handleLogin checks the council password. The answer carries a token for
// the Authorization header and also sets it as a cookie.
func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var req loginRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	// Hash both sides so the comparison takes the same time whatever the length.
	given, want := sha256.Sum256([]byte(req.Password)), sha256.Sum256([]byte(s.cfg.AdminPassword))
	if subtle.ConstantTimeCompare(given[:], want[:]) != 1 {
		time.Sleep(700 * time.Millisecond) // slow down guessing
		writeError(w, http.StatusUnauthorized, "wrong_password", "Wrong password.")
		return
	}
	exp := time.Now().Add(adminTTL).Unix()
	token := strconv.FormatInt(exp, 10) + "." + s.adminSignature(exp)
	s.setCookie(w, adminCookie, token, adminTTL, http.SameSiteStrictMode)
	writeJSON(w, http.StatusOK, sessionResponse{Token: token, ExpiresAt: time.Unix(exp, 0).UTC()})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	s.setCookie(w, adminCookie, "", -time.Second, http.SameSiteStrictMode)
	w.WriteHeader(http.StatusNoContent)
}

// handleSession says whether the council credential is still good.
func (s *Server) handleSession(w http.ResponseWriter, r *http.Request) {
	exp, _ := s.adminExpiry(r)
	writeJSON(w, http.StatusOK, sessionResponse{ExpiresAt: exp.UTC()})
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

// studentHandler is an endpoint for the signed-in student.
type studentHandler func(w http.ResponseWriter, r *http.Request, st *store.Student)

// requireStudent loads the signed-in student, or answers 401.
func (s *Server) requireStudent(next studentHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		st, err := s.currentStudent(r)
		if err != nil {
			serverError(w, err)
			return
		}
		if st == nil {
			s.clearStudentSession(w)
			writeError(w, http.StatusUnauthorized, "signed_out", "Sign in with reboot01 first.")
			return
		}
		next(w, r, st)
	}
}

func (s *Server) handleSignOut(w http.ResponseWriter, r *http.Request) {
	s.clearStudentSession(w)
	w.WriteHeader(http.StatusNoContent)
}
