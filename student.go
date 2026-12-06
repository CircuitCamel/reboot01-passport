package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Student sessions: after signing in with reboot01, the browser gets a signed
// cookie naming the student's passport. /jawaz shows the passport of whoever
// is signed in — there is no per-student URL, so nobody can open someone
// else's passport, even if they have seen that student's QR code.

const (
	studentCookie     = "jawaz_session"
	studentSessionTTL = 90 * 24 * time.Hour
)

func studentKey(dbSecret string) []byte {
	m := hmac.New(sha256.New, []byte(dbSecret))
	m.Write([]byte("student-session"))
	return m.Sum(nil)
}

func (a *App) signStudent(token string, exp int64) string {
	m := hmac.New(sha256.New, a.studentKey)
	m.Write([]byte("student|" + token + "|" + strconv.FormatInt(exp, 10)))
	return hex.EncodeToString(m.Sum(nil))
}

func (a *App) setStudentSession(w http.ResponseWriter, st *Student) {
	exp := time.Now().Add(studentSessionTTL).Unix()
	http.SetCookie(w, &http.Cookie{
		Name:     studentCookie,
		Value:    st.Token + "." + strconv.FormatInt(exp, 10) + "." + a.signStudent(st.Token, exp),
		Path:     "/",
		MaxAge:   int(studentSessionTTL.Seconds()),
		HttpOnly: true,
		Secure:   a.cfg.secureCookies(),
		SameSite: http.SameSiteLaxMode, // set during the redirect back from reboot01
	})
}

func (a *App) clearStudentSession(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name: studentCookie, Value: "", Path: "/", MaxAge: -1,
		HttpOnly: true, Secure: a.cfg.secureCookies(), SameSite: http.SameSiteLaxMode,
	})
}

// currentStudent returns the signed-in student, or nil. A deleted student or
// an invalid/expired cookie counts as signed out.
func (a *App) currentStudent(r *http.Request) (*Student, error) {
	c, err := r.Cookie(studentCookie)
	if err != nil {
		return nil, nil
	}
	parts := strings.Split(c.Value, ".")
	if len(parts) != 3 {
		return nil, nil
	}
	tok, expStr, sig := parts[0], parts[1], parts[2]
	exp, err := strconv.ParseInt(expStr, 10, 64)
	if err != nil || time.Now().Unix() > exp || !hmac.Equal([]byte(sig), []byte(a.signStudent(tok, exp))) {
		return nil, nil
	}
	st, err := a.store.StudentByToken(tok)
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	return st, err
}

// requireStudent loads the signed-in student or sends the visitor to sign in.
func (a *App) requireStudent(w http.ResponseWriter, r *http.Request) (*Student, bool) {
	st, err := a.currentStudent(r)
	if err != nil {
		a.serverError(w, err)
		return nil, false
	}
	if st == nil {
		a.clearStudentSession(w)
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return nil, false
	}
	return st, true
}

// Page is one page of the passport book.
type Page struct {
	Number int
	Kind   string // "id", "badge", "blank"
	Stamp  Stamp
}

func (a *App) handlePassport(w http.ResponseWriter, r *http.Request) {
	st, ok := a.requireStudent(w, r)
	if !ok {
		return
	}
	stamps, err := a.store.Stamps(st.ID)
	if err != nil {
		a.serverError(w, err)
		return
	}
	pages := []Page{{Kind: "id"}}
	for _, s := range stamps {
		pages = append(pages, Page{Kind: "badge", Stamp: s})
	}
	pages = append(pages, Page{Kind: "blank"})
	for i := range pages {
		pages[i].Number = i + 1
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Robots-Tag", "noindex")
	a.render(w, r, "passport", map[string]any{
		"Student":      st,
		"Pages":        pages,
		"Total":        len(pages),
		"Badges":       len(stamps),
		"AppleWallet":  a.apple != nil,
		"GoogleWallet": a.google != nil,
	})
}

// handleMyQR serves the signed-in student's QR code.
func (a *App) handleMyQR(w http.ResponseWriter, r *http.Request) {
	st, ok := a.requireStudent(w, r)
	if !ok {
		return
	}
	a.writeQR(w, st)
}

func (a *App) handleSignOut(w http.ResponseWriter, r *http.Request) {
	a.clearStudentSession(w)
	http.Redirect(w, r, "/", http.StatusSeeOther)
}
