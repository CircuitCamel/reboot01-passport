// Package server is the website: the student passport (/jawaz), sign-in with
// reboot01, and the council dashboard and scanner (/admin).
package server

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html/template"
	"io/fs"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/CircuitCamel/reboot01-passport/internal/rebootid"
	"github.com/CircuitCamel/reboot01-passport/internal/store"
	"github.com/CircuitCamel/reboot01-passport/internal/wallet"
	"github.com/CircuitCamel/reboot01-passport/web"
)

type Config struct {
	AdminPassword string
	BaseURL       string // public URL, e.g. https://jawaz.circuitcamel.com

	// reboot01 Gitea OAuth2 app (sign-in is off when the client is unset).
	GiteaURL          string
	GiteaClientID     string
	GiteaClientSecret string

	// Reboot ID API (names, Reboot id, cohort). Off when the key is unset.
	RebootIDURL string
	RebootIDKey string

	Apple  wallet.AppleConfig  // Apple Wallet passes (off when unset)
	Google wallet.GoogleConfig // Google Wallet passes (off when unset)

	// CORSOrigins may call /api from the browser (with cookies), e.g. a
	// frontend on another subdomain. Same-origin calls need nothing.
	CORSOrigins []string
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
	pages      map[string]*template.Template
	stamps     *template.Template // built-in stamp designs
	now        func() time.Time   // the clock (tests set it)
	origins    map[string]bool    // CORS origins for /api
	// assetVersion is a hash of the static files, added to CSS/JS URLs so
	// browsers fetch new copies after an update.
	assetVersion string
}

func New(cfg Config, st *store.Store) (*Server, error) {
	secret, err := st.SessionSecret()
	if err != nil {
		return nil, err
	}
	s := &Server{
		cfg:        cfg,
		store:      st,
		adminKey:   hmacSum([]byte(secret), "admin-session|"+cfg.AdminPassword), // a new password logs everyone out
		studentKey: hmacSum([]byte(secret), "student-session"),
		reboot:     rebootid.New(cfg.RebootIDURL, cfg.RebootIDKey),
		now:        time.Now,
		origins:    map[string]bool{},
	}
	for _, o := range cfg.CORSOrigins {
		if o := originOf(o); o != "" {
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
	if s.assetVersion, err = staticVersion(); err != nil {
		return nil, err
	}
	if err := s.loadTemplates(); err != nil {
		return nil, err
	}
	return s, nil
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

// staticVersion hashes every static file.
func staticVersion() (string, error) {
	h := sha256.New()
	err := fs.WalkDir(web.Files, "static", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := web.Files.ReadFile(path)
		h.Write([]byte(path))
		h.Write(b)
		return err
	})
	return hex.EncodeToString(h.Sum(nil))[:12], err
}

// loadTemplates parses every page (web/templates/*.html) together with the
// base layout and the shared components, and the stamp designs on their own.
func (s *Server) loadTemplates() error {
	stamps, err := template.New("stamps").ParseFS(web.Files, "templates/stamps/*.html")
	if err != nil {
		return fmt.Errorf("stamp templates: %w", err)
	}
	for _, d := range stampDesigns {
		if stamps.Lookup("stamp/"+d.Key) == nil || stamps.Lookup("stamp-icon/"+d.Key) == nil {
			return fmt.Errorf("stamp design %q has no templates/stamps/%s.html", d.Key, d.Key)
		}
	}
	s.stamps = stamps

	funcs := template.FuncMap{
		"asset":     func(path string) string { return path + "?v=" + s.assetVersion },
		"stamp":     s.renderStamp,
		"stampIcon": s.renderStampIcon,
		"passno":    func(n int64) string { return fmt.Sprintf("#%05d", n) },
		"dmy":       dmy,
		"lower":     strings.ToLower,
		// dict builds a map, to pass several values to a component.
		"dict": func(kv ...any) (map[string]any, error) {
			if len(kv)%2 != 0 {
				return nil, fmt.Errorf("dict needs key/value pairs")
			}
			m := map[string]any{}
			for i := 0; i < len(kv); i += 2 {
				k, ok := kv[i].(string)
				if !ok {
					return nil, fmt.Errorf("dict keys must be strings")
				}
				m[k] = kv[i+1]
			}
			return m, nil
		},
	}
	pages, err := fs.Glob(web.Files, "templates/*.html")
	if err != nil {
		return err
	}
	s.pages = map[string]*template.Template{}
	for _, f := range pages {
		name := strings.TrimSuffix(strings.TrimPrefix(f, "templates/"), ".html")
		if name == "base" {
			continue
		}
		t, err := template.New(name).Funcs(funcs).ParseFS(web.Files, "templates/base.html", f, "templates/passport/*.html", "templates/app/*.html")
		if err != nil {
			return fmt.Errorf("template %s: %w", name, err)
		}
		s.pages[name] = t
	}
	return nil
}

func (s *Server) render(w http.ResponseWriter, page string, data map[string]any) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := s.pages[page].ExecuteTemplate(w, "base", data); err != nil {
		log.Printf("render %s: %v", page, err)
	}
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

func serverError(w http.ResponseWriter, err error) {
	log.Printf("error: %v", err)
	http.Error(w, "Something went wrong.", http.StatusInternalServerError)
}

// flash goes back to the dashboard with a message; tone is "ok", "warn" or "err".
func flash(w http.ResponseWriter, r *http.Request, tone, msg string) {
	http.Redirect(w, r, "/admin?t="+tone+"&msg="+url.QueryEscape(msg), http.StatusSeeOther)
}

// flashEventErr is an error from the new-event form, which stays open.
func flashEventErr(w http.ResponseWriter, r *http.Request, msg string) {
	http.Redirect(w, r, "/admin?t=err&f=event&msg="+url.QueryEscape(msg), http.StatusSeeOther)
}

func pathID(r *http.Request) (int64, error) {
	return strconv.ParseInt(r.PathValue("id"), 10, 64)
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

func (s *Server) Routes() http.Handler {
	mux := http.NewServeMux()

	static, _ := fs.Sub(web.Files, "static")
	files := http.StripPrefix("/static/", http.FileServerFS(static))
	mux.HandleFunc("GET /static/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("v") == s.assetVersion {
			// Versioned URL from {{asset}}: the content can't change under it.
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			w.Header().Set("Cache-Control", "public, max-age=300")
		}
		files.ServeHTTP(w, r)
	})

	// Students
	mux.HandleFunc("GET /{$}", s.handleHome)
	mux.HandleFunc("GET /login", s.handleGiteaLogin)
	mux.HandleFunc("GET /auth/callback", s.handleGiteaCallback)
	mux.HandleFunc("POST /signout", s.handleSignOut)
	mux.HandleFunc("GET /jawaz", s.handlePassport)
	mux.HandleFunc("GET /jawaz/shelf/{id}", s.handleShelfPassport)
	mux.HandleFunc("GET /jawaz/qr.png", s.handleMyQR)
	mux.HandleFunc("GET /jawaz/wallet.pkpass", s.handleAppleWallet)
	mux.HandleFunc("GET /jawaz/wallet/google", s.handleGoogleWallet)
	mux.HandleFunc("GET /wallet/logo.png", handleWalletLogo)
	mux.HandleFunc("GET /badge/{file}", s.handleBadge)

	// Council
	mux.HandleFunc("GET /admin/login", s.handleLoginPage)
	mux.HandleFunc("POST /admin/login", s.handleLogin)
	mux.HandleFunc("POST /admin/logout", s.handleLogout)
	mux.HandleFunc("GET /admin", s.requireAdmin(s.handleDashboard))
	mux.HandleFunc("POST /admin/students", s.requireAdmin(s.handleCreateStudent))
	mux.HandleFunc("POST /admin/students/import", s.requireAdmin(s.handleImportStudents))
	mux.HandleFunc("POST /admin/students/sync", s.requireAdmin(s.handleSyncReboot))
	mux.HandleFunc("POST /admin/students/{id}/delete", s.requireAdmin(s.handleDeleteStudent))
	mux.HandleFunc("GET /admin/students/{id}/qr.png", s.requireAdmin(s.handleStudentQR))
	mux.HandleFunc("GET /admin/students.csv", s.requireAdmin(s.handleExportStudents))
	mux.HandleFunc("GET /admin/print", s.requireAdmin(s.handlePrint))
	mux.HandleFunc("POST /admin/passports/expiry", s.requireAdmin(s.handleSetExpiry))
	mux.HandleFunc("POST /admin/passports/issue", s.requireAdmin(s.handleIssuePassports))
	mux.HandleFunc("POST /admin/events", s.requireAdmin(s.handleCreateEvent))
	mux.HandleFunc("POST /admin/events/{id}/delete", s.requireAdmin(s.handleDeleteEvent))
	mux.HandleFunc("GET /admin/scan", s.requireAdmin(s.handleScanPage))
	mux.HandleFunc("POST /admin/api/scan", s.requireAdmin(s.handleScanAPI))

	// JSON API (api.go, documented in API.md)
	s.apiRoutes(mux)

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; object-src 'none'; base-uri 'none'; frame-ancestors 'none'; form-action 'self'")
		if strings.HasPrefix(r.URL.Path, "/api/") {
			h.Set("Cache-Control", "no-store") // stamp images that may be cached say so themselves
			if s.cors(w, r) {
				return
			}
		}
		mux.ServeHTTP(w, r)
	})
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
