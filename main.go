package main

import (
	"context"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
)

//go:embed templates static
var assets embed.FS

type Config struct {
	Host          string // interface to listen on; "127.0.0.1" behind a reverse proxy
	Port          string
	DBPath        string
	AdminPassword string
	BaseURL       string

	// reboot01 Gitea OAuth2 app (sign-in is disabled when unset).
	GiteaURL          string
	GiteaClientID     string
	GiteaClientSecret string

	// Phone wallet passes (each disabled when unset).
	WalletOrg            string
	ApplePassTypeID      string
	AppleTeamID          string
	ApplePassCert        string
	ApplePassKey         string
	AppleWWDRCert        string
	GoogleWalletIssuerID string
	GoogleWalletKeyFile  string

	// Reboot ID API (names, Reboot id, cohort). Off when the key is unset.
	RebootIDURL string
	RebootIDKey string
}

func (c Config) secureCookies() bool { return strings.HasPrefix(c.BaseURL, "https://") }

func loadConfig() (Config, error) {
	c := Config{
		Host:          os.Getenv("HOST"),
		Port:          getenv("PORT", "8080"),
		DBPath:        getenv("DB_PATH", "data/passport.db"),
		AdminPassword: os.Getenv("ADMIN_PASSWORD"),

		GiteaURL:          strings.TrimRight(getenv("GITEA_URL", "https://learn.reboot01.com/git"), "/"),
		GiteaClientID:     os.Getenv("GITEA_CLIENT_ID"),
		GiteaClientSecret: os.Getenv("GITEA_CLIENT_SECRET"),

		WalletOrg:            getenv("WALLET_ORG", "Student Council"),
		ApplePassTypeID:      os.Getenv("APPLE_PASS_TYPE_ID"),
		AppleTeamID:          os.Getenv("APPLE_TEAM_ID"),
		ApplePassCert:        os.Getenv("APPLE_PASS_CERT"),
		ApplePassKey:         os.Getenv("APPLE_PASS_KEY"),
		AppleWWDRCert:        os.Getenv("APPLE_WWDR_CERT"),
		GoogleWalletIssuerID: os.Getenv("GOOGLE_WALLET_ISSUER_ID"),
		GoogleWalletKeyFile:  os.Getenv("GOOGLE_WALLET_KEY_FILE"),

		RebootIDURL: getenv("REBOOT_ID_API_URL", rebootIDDefaultURL),
		RebootIDKey: os.Getenv("REBOOT_ID_API_KEY"),
	}
	c.BaseURL = strings.TrimRight(getenv("BASE_URL", "http://localhost:"+c.Port), "/")
	if len(c.AdminPassword) < 6 {
		return c, errors.New("ADMIN_PASSWORD must be set (at least 6 characters)")
	}
	return c, nil
}

// staticVersion hashes every embedded static file.
func staticVersion() (string, error) {
	h := sha256.New()
	err := fs.WalkDir(assets, "static", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := assets.ReadFile(path)
		if err != nil {
			return err
		}
		h.Write([]byte(path))
		h.Write(b)
		return nil
	})
	return hex.EncodeToString(h.Sum(nil))[:12], err
}

// asset returns a static file URL tagged with the current asset version.
func (a *App) asset(path string) string { return path + "?v=" + a.assetVersion }

func enabledWord(on bool) string {
	if on {
		return "enabled"
	}
	return "disabled"
}

func getenv(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

type App struct {
	cfg        Config
	store      *Store
	sessionKey []byte          // signs admin sessions
	studentKey []byte          // signs student sessions
	apple      *appleSigner    // nil when Apple Wallet is not configured
	google     *googleSigner   // nil when Google Wallet is not configured
	reboot     *RebootIDClient // nil when the Reboot ID API is not configured
	pages      map[string]*template.Template
	stamps     *template.Template // built-in stamp designs
	now        func() time.Time   // the clock (tests set it)
	// assetVersion is a hash of the embedded static files, added to CSS/JS
	// URLs so browsers fetch new copies after an update.
	assetVersion string
}

func NewApp(cfg Config, store *Store) (*App, error) {
	secret, err := store.Setting("session_secret", newToken)
	if err != nil {
		return nil, err
	}
	a := &App{
		cfg:        cfg,
		store:      store,
		sessionKey: sessionKey(secret, cfg.AdminPassword),
		studentKey: studentKey(secret),
		now:        time.Now,
	}
	if a.apple, err = loadAppleSigner(cfg); err != nil {
		return nil, err
	}
	a.reboot = newRebootIDClient(cfg)
	if a.google, err = loadGoogleSigner(cfg); err != nil {
		return nil, err
	}
	if a.assetVersion, err = staticVersion(); err != nil {
		return nil, err
	}
	if err := a.loadTemplates(); err != nil {
		return nil, err
	}
	return a, nil
}

var templateFuncs = template.FuncMap{
	"pad2":   func(n int) string { return fmt.Sprintf("%02d", n) },
	"upper":  strings.ToUpper,
	"passno": func(n int64) string { return fmt.Sprintf("#%05d", n) },
	"date":   func(t time.Time) string { return t.Format("2006-01-02") },
	"dmy":    dmy,
	"lower":  strings.ToLower,
	// dict builds a map for passing several values to a partial.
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

func (a *App) loadTemplates() error {
	// Stamp designs: one component file each in templates/stamps/.
	stamps, err := template.New("stamps").ParseFS(assets, "templates/stamps/*.html")
	if err != nil {
		return fmt.Errorf("stamp templates: %w", err)
	}
	a.stamps = stamps
	for _, d := range stampDesigns {
		if stamps.Lookup("stamp/"+d.Key) == nil || stamps.Lookup("stamp-icon/"+d.Key) == nil {
			return fmt.Errorf("stamp design %q has no templates/stamps/%s.html", d.Key, d.Key)
		}
	}

	funcs := template.FuncMap{"stamp": a.renderStamp, "stampIcon": a.renderStampIcon, "asset": a.asset}
	for k, v := range templateFuncs {
		funcs[k] = v
	}

	a.pages = map[string]*template.Template{}
	files, err := fs.Glob(assets, "templates/*.html")
	if err != nil {
		return err
	}
	for _, f := range files {
		name := strings.TrimSuffix(strings.TrimPrefix(f, "templates/"), ".html")
		if name == "base" {
			continue
		}
		// Every page can use the passport page components.
		t, err := template.New(name).Funcs(funcs).ParseFS(assets, "templates/base.html", f, "templates/passport/*.html", "templates/app/*.html")
		if err != nil {
			return fmt.Errorf("template %s: %w", name, err)
		}
		a.pages[name] = t
	}
	return nil
}

func (a *App) render(w http.ResponseWriter, r *http.Request, page string, data map[string]any) {
	t, ok := a.pages[page]
	if !ok {
		http.Error(w, "missing template "+page, http.StatusInternalServerError)
		return
	}
	if data == nil {
		data = map[string]any{}
	}
	data["IsAdmin"] = a.isAdmin(r)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := t.ExecuteTemplate(w, "base", data); err != nil {
		log.Printf("render %s: %v", page, err)
	}
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

func (a *App) serverError(w http.ResponseWriter, err error) {
	log.Printf("error: %v", err)
	http.Error(w, "Something went wrong.", http.StatusInternalServerError)
}

func (a *App) Routes() http.Handler {
	mux := http.NewServeMux()

	static, _ := fs.Sub(assets, "static")
	fileServer := http.StripPrefix("/static/", http.FileServerFS(static))
	mux.HandleFunc("GET /static/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("v") == a.assetVersion {
			// Versioned URL from {{asset}}: the content can't change under it.
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			w.Header().Set("Cache-Control", "public, max-age=300")
		}
		fileServer.ServeHTTP(w, r)
	})

	// Public
	mux.HandleFunc("GET /{$}", a.handleHome)
	mux.HandleFunc("GET /jawaz", a.handlePassport)
	mux.HandleFunc("GET /jawaz/shelf/{id}", a.handleShelfPassport)
	mux.HandleFunc("GET /jawaz/qr.png", a.handleMyQR)
	mux.HandleFunc("GET /jawaz/wallet.pkpass", a.handleAppleWallet)
	mux.HandleFunc("GET /jawaz/wallet/google", a.handleGoogleWallet)
	mux.HandleFunc("GET /wallet/logo.png", a.handleWalletLogo)
	mux.HandleFunc("GET /badge/{file}", a.handleBadge)
	mux.HandleFunc("GET /login", a.handleGiteaLogin)
	mux.HandleFunc("GET /auth/callback", a.handleGiteaCallback)
	mux.HandleFunc("POST /signout", a.handleSignOut)

	// Admin
	mux.HandleFunc("GET /admin/login", a.handleLoginPage)
	mux.HandleFunc("POST /admin/login", a.handleLogin)
	mux.HandleFunc("POST /admin/logout", a.handleLogout)
	mux.HandleFunc("GET /admin", a.requireAdmin(a.handleDashboard))
	mux.HandleFunc("POST /admin/students", a.requireAdmin(a.handleCreateStudent))
	mux.HandleFunc("POST /admin/students/import", a.requireAdmin(a.handleImportStudents))
	mux.HandleFunc("POST /admin/students/sync", a.requireAdmin(a.handleSyncReboot))
	mux.HandleFunc("POST /admin/students/{id}/delete", a.requireAdmin(a.handleDeleteStudent))
	mux.HandleFunc("GET /admin/students/{id}/qr.png", a.requireAdmin(a.handleStudentQR))
	mux.HandleFunc("GET /admin/students.csv", a.requireAdmin(a.handleExportStudents))
	mux.HandleFunc("GET /admin/print", a.requireAdmin(a.handlePrint))
	mux.HandleFunc("POST /admin/passports/expiry", a.requireAdmin(a.handleSetExpiry))
	mux.HandleFunc("POST /admin/passports/issue", a.requireAdmin(a.handleIssuePassports))
	mux.HandleFunc("POST /admin/events", a.requireAdmin(a.handleCreateEvent))
	mux.HandleFunc("POST /admin/events/{id}/delete", a.requireAdmin(a.handleDeleteEvent))
	mux.HandleFunc("GET /admin/scan", a.requireAdmin(a.handleScanPage))
	mux.HandleFunc("POST /admin/api/scan", a.requireAdmin(a.handleScanAPI))

	return securityHeaders(mux)
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; object-src 'none'; base-uri 'none'; frame-ancestors 'none'; form-action 'self'")
		next.ServeHTTP(w, r)
	})
}

func main() {
	if err := loadDotEnv(getenv("ENV_FILE", ".env")); err != nil {
		log.Fatal(err)
	}
	cfg, err := loadConfig()
	if err != nil {
		log.Fatal(err)
	}
	store, err := OpenStore(cfg.DBPath)
	if err != nil {
		log.Fatal(err)
	}
	defer store.Close()

	app, err := NewApp(cfg, store)
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("Apple Wallet passes: %s", enabledWord(app.apple != nil))
	log.Printf("Google Wallet passes: %s", enabledWord(app.google != nil))
	log.Printf("Reboot ID lookups: %s", enabledWord(app.reboot != nil))
	stopSync := make(chan struct{})
	defer close(stopSync)
	go app.keepRebootProfilesFilled(stopSync)
	go app.keepPassportsCurrent(stopSync)

	srv := &http.Server{
		Addr:              cfg.Host + ":" + cfg.Port,
		Handler:           app.Routes(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	if cfg.giteaEnabled() {
		log.Printf("reboot01 sign-in enabled via %s (redirect URI %s)", cfg.GiteaURL, cfg.redirectURI())
	} else {
		log.Printf("reboot01 sign-in disabled: set GITEA_CLIENT_ID and GITEA_CLIENT_SECRET")
	}
	go func() {
		log.Printf("passport listening on %s:%s (public URL %s)", cfg.Host, cfg.Port, cfg.BaseURL)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatal(err)
		}
	}()

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	<-stop
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	srv.Shutdown(ctx)
}
