// Package server is the passport JSON API: the signed-in student's passport
// (/api/me), sign-in with reboot01 (/api/auth), and the council's dashboard
// and scanner (/api/admin). It serves no HTML; a separate frontend uses it.
// API.md describes every endpoint.
package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/CircuitCamel/reboot01-passport/internal/rebootid"
	"github.com/CircuitCamel/reboot01-passport/internal/store"
	"github.com/CircuitCamel/reboot01-passport/internal/wallet"
)

type Config struct {
	AdminPassword string
	BaseURL       string // public URL of this API, e.g. https://jawaz.circuitcamel.com

	// FrontendURL is the website students come back to after signing in
	// (FrontendURL/jawaz, or FrontendURL/?signin_error=… when it fails).
	// Defaults to BaseURL.
	FrontendURL string
	// CORSOrigins may call the API from the browser (with cookies). The
	// frontend's origin is always allowed.
	CORSOrigins []string

	// reboot01 Gitea OAuth2 app (sign-in is off when the client is unset).
	GiteaURL          string
	GiteaClientID     string
	GiteaClientSecret string

	// Reboot ID API (names, Reboot id, cohort). Off when the key is unset.
	RebootIDURL string
	RebootIDKey string

	Apple  wallet.AppleConfig  // Apple Wallet passes (off when unset)
	Google wallet.GoogleConfig // Google Wallet passes (off when unset)
}

func (c Config) giteaEnabled() bool  { return c.GiteaClientID != "" && c.GiteaClientSecret != "" }
func (c Config) secureCookies() bool { return strings.HasPrefix(c.BaseURL, "https://") }

type Server struct {
	cfg        Config
	store      *store.Store
	adminKey   []byte           // signs admin sessions
	studentKey []byte           // signs student sessions
	apple      *wallet.Apple    // nil when Apple Wallet is off
	google     *wallet.Google   // nil when Google Wallet is off
	reboot     *rebootid.Client // nil when Reboot ID lookups are off
	stamps     stampTemplates   // built-in stamp designs
	origins    map[string]bool  // CORS origins
	now        func() time.Time // the clock (tests set it)
}

func New(cfg Config, st *store.Store) (*Server, error) {
	secret, err := st.SessionSecret()
	if err != nil {
		return nil, err
	}
	if cfg.FrontendURL == "" {
		cfg.FrontendURL = cfg.BaseURL
	}
	s := &Server{
		cfg:        cfg,
		store:      st,
		adminKey:   hmacSum([]byte(secret), "admin-session|"+cfg.AdminPassword), // a new password logs everyone out
		studentKey: hmacSum([]byte(secret), "student-session"),
		reboot:     rebootid.New(cfg.RebootIDURL, cfg.RebootIDKey),
		origins:    map[string]bool{},
		now:        time.Now,
	}
	for _, o := range append([]string{cfg.FrontendURL}, cfg.CORSOrigins...) {
		if o := originOf(o); o != "" && o != originOf(cfg.BaseURL) {
			s.origins[o] = true
		}
	}
	cfg.Google.BaseURL = cfg.BaseURL
	if s.apple, err = wallet.LoadApple(cfg.Apple); err != nil {
		return nil, err
	}
	if s.google, err = wallet.LoadGoogle(cfg.Google); err != nil {
		return nil, err
	}
	if s.stamps, err = loadStamps(); err != nil {
		return nil, err
	}
	return s, nil
}

// originOf is the scheme://host[:port] of a URL ("" if it has none).
func originOf(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return ""
	}
	return u.Scheme + "://" + u.Host
}

// Features lists which optional parts are on, for the startup log.
func (s *Server) Features() []string {
	onOff := func(name string, on bool) string {
		if on {
			return name + ": on"
		}
		return name + ": off"
	}
	return []string{
		onOff("reboot01 sign-in", s.cfg.giteaEnabled()),
		onOff("Reboot ID lookups", s.reboot != nil),
		onOff("Apple Wallet passes", s.apple != nil),
		onOff("Google Wallet passes", s.google != nil),
	}
}

func (s *Server) Routes() http.Handler {
	mux := http.NewServeMux()

	// Public
	mux.HandleFunc("GET /api/health", s.handleHealth)
	mux.HandleFunc("GET /api/config", s.handleConfig)
	mux.HandleFunc("GET /api/stamps", s.handleStampDesigns)
	mux.HandleFunc("GET /api/stamps/{file}", s.handleStampPreview)
	mux.HandleFunc("GET /api/stamps/{key}/icon.svg", s.handleStampIcon)
	mux.HandleFunc("GET /api/badges/{file}", s.handleBadge)
	mux.HandleFunc("GET /api/wallet/logo.png", handleWalletLogo)

	// Students: sign in with reboot01, then their own passport.
	mux.HandleFunc("GET /api/auth/login", s.handleGiteaLogin)
	mux.HandleFunc("GET /api/auth/callback", s.handleGiteaCallback)
	mux.HandleFunc("POST /api/auth/signout", s.handleSignOut)
	mux.HandleFunc("GET /api/me", s.requireStudent(s.handleMe))
	mux.HandleFunc("GET /api/me/passport", s.requireStudent(s.handleMyPassport))
	mux.HandleFunc("GET /api/me/passports", s.requireStudent(s.handleMyPassports))
	mux.HandleFunc("GET /api/me/passports/{id}", s.requireStudent(s.handleMyPassportByID))
	mux.HandleFunc("GET /api/me/qr.png", s.requireStudent(s.handleMyQR))
	mux.HandleFunc("GET /api/me/wallet/apple", s.requireStudent(s.handleAppleWallet))
	mux.HandleFunc("GET /api/me/wallet/google", s.requireStudent(s.handleGoogleWallet))

	// Council
	mux.HandleFunc("POST /api/admin/login", s.handleLogin)
	mux.HandleFunc("POST /api/admin/logout", s.handleLogout)
	mux.HandleFunc("GET /api/admin/session", s.requireAdmin(s.handleSession))
	mux.HandleFunc("GET /api/admin/overview", s.requireAdmin(s.handleOverview))
	mux.HandleFunc("GET /api/admin/students", s.requireAdmin(s.handleListStudents))
	mux.HandleFunc("POST /api/admin/students", s.requireAdmin(s.handleCreateStudent))
	mux.HandleFunc("POST /api/admin/students/import", s.requireAdmin(s.handleImportStudents))
	mux.HandleFunc("POST /api/admin/students/sync", s.requireAdmin(s.handleSyncReboot))
	mux.HandleFunc("GET /api/admin/students/export.csv", s.requireAdmin(s.handleExportStudents))
	mux.HandleFunc("GET /api/admin/students/{id}", s.requireAdmin(s.handleGetStudent))
	mux.HandleFunc("DELETE /api/admin/students/{id}", s.requireAdmin(s.handleDeleteStudent))
	mux.HandleFunc("GET /api/admin/students/{id}/qr.png", s.requireAdmin(s.handleStudentQR))
	mux.HandleFunc("GET /api/admin/events", s.requireAdmin(s.handleListEvents))
	mux.HandleFunc("POST /api/admin/events", s.requireAdmin(s.handleCreateEvent))
	mux.HandleFunc("GET /api/admin/events/{id}", s.requireAdmin(s.handleGetEvent))
	mux.HandleFunc("DELETE /api/admin/events/{id}", s.requireAdmin(s.handleDeleteEvent))
	mux.HandleFunc("GET /api/admin/editions", s.requireAdmin(s.handleEditions))
	mux.HandleFunc("POST /api/admin/editions", s.requireAdmin(s.handleIssuePassports))
	mux.HandleFunc("PATCH /api/admin/editions/current", s.requireAdmin(s.handleSetExpiry))
	mux.HandleFunc("POST /api/admin/scan", s.requireAdmin(s.handleScan))

	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusNotFound, "not_found", "No such endpoint.")
	})

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'")
		h.Set("Cache-Control", "no-store") // images that may be cached say so themselves
		if s.cors(w, r) {
			return
		}
		mux.ServeHTTP(w, r)
	})
}

// cors lets the frontend (and CORS_ORIGINS) call the API with cookies. It
// answers preflight requests itself and then reports true.
func (s *Server) cors(w http.ResponseWriter, r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" || !s.origins[origin] {
		return false
	}
	h := w.Header()
	h.Add("Vary", "Origin")
	h.Set("Access-Control-Allow-Origin", origin)
	h.Set("Access-Control-Allow-Credentials", "true")
	if r.Method != http.MethodOptions || r.Header.Get("Access-Control-Request-Method") == "" {
		return false
	}
	h.Set("Access-Control-Allow-Methods", "GET, POST, PATCH, DELETE")
	h.Set("Access-Control-Allow-Headers", "Authorization, Content-Type")
	h.Set("Access-Control-Max-Age", "600")
	w.WriteHeader(http.StatusNoContent)
	return true
}

// RenewPassports issues new passports once the current ones have expired
// (run at startup and every few minutes).
func (s *Server) RenewPassports() {
	ed, err := s.store.RenewIfExpired(s.now())
	switch {
	case err != nil:
		log.Printf("passport renewal: %v", err)
	case ed != nil:
		log.Printf("passport renewal: issued %d new passports, valid until %s", ed.Passports, dmy(ed.ExpiresOn))
	}
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	if err := s.store.Ping(); err != nil {
		log.Printf("health: %v", err)
		writeError(w, http.StatusServiceUnavailable, "unavailable", "The database is not reachable.")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// handleConfig tells the frontend which optional parts are on.
func (s *Server) handleConfig(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"signin":            s.cfg.giteaEnabled(),
		"signin_url":        "/api/auth/login",
		"reboot_id_lookups": s.reboot != nil,
		"apple_wallet":      s.apple != nil,
		"google_wallet":     s.google != nil,
	})
}

// ---- JSON helpers ----

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

// apiError is every error response: a stable code for programs and a
// message for people.
type apiError struct {
	Error   string `json:"error"`
	Message string `json:"message"`
}

func writeError(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, apiError{Error: code, Message: msg})
}

func serverError(w http.ResponseWriter, err error) {
	log.Printf("error: %v", err)
	writeError(w, http.StatusInternalServerError, "server_error", "Something went wrong.")
}

// storeError reports an error from the store: refused input is the
// client's fault (400), anything else is ours (500).
func storeError(w http.ResponseWriter, err error) {
	var bad *store.InvalidError
	switch {
	case errors.As(err, &bad):
		writeError(w, http.StatusBadRequest, "invalid", upperFirst(bad.Error())+".")
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", "Not found.")
	default:
		serverError(w, err)
	}
}

func upperFirst(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

const maxJSONBytes = 64 << 10

// decodeJSON reads a JSON request body into v. It answers the request
// itself and returns false when the body is missing or malformed.
func decodeJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	return decodeJSONLimit(w, r, v, maxJSONBytes)
}

func decodeJSONLimit(w http.ResponseWriter, r *http.Request, v any, limit int64) bool {
	if !isJSON(r) {
		writeError(w, http.StatusUnsupportedMediaType, "unsupported_media_type", "Send JSON (Content-Type: application/json).")
		return false
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		msg := "The request body is not valid JSON."
		if err != io.EOF {
			msg = "The request body is not valid: " + err.Error() + "."
		}
		writeError(w, http.StatusBadRequest, "bad_request", msg)
		return false
	}
	return true
}

func isJSON(r *http.Request) bool {
	mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	return mt == "application/json"
}

func pathID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusNotFound, "not_found", "Not found.")
		return 0, false
	}
	return id, true
}

const isoDate = "2006-01-02"

// dmy turns YYYY-MM-DD into DD.MM.YYYY.
func dmy(iso string) string {
	t, err := time.Parse(isoDate, iso)
	if err != nil {
		return iso
	}
	return t.Format("02.01.2006")
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}
