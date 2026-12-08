// Command passport runs the event passport JSON API.
//
// Settings come from environment variables, or a .env file (see .env.example).
package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/CircuitCamel/reboot01-passport/internal/rebootid"
	"github.com/CircuitCamel/reboot01-passport/internal/server"
	"github.com/CircuitCamel/reboot01-passport/internal/store"
	"github.com/CircuitCamel/reboot01-passport/internal/wallet"
)

func main() {
	if err := loadDotEnv(getenv("ENV_FILE", ".env")); err != nil {
		log.Fatal(err)
	}
	port := getenv("PORT", "8080")
	org := getenv("WALLET_ORG", "Student Council")
	cfg := server.Config{
		AdminPassword: os.Getenv("ADMIN_PASSWORD"),
		BaseURL:       strings.TrimRight(getenv("BASE_URL", "http://localhost:"+port), "/"),
		FrontendURL:   strings.TrimRight(os.Getenv("FRONTEND_URL"), "/"),
		CORSOrigins:   strings.Fields(strings.ReplaceAll(os.Getenv("CORS_ORIGINS"), ",", " ")),

		GiteaURL:          strings.TrimRight(getenv("GITEA_URL", "https://learn.reboot01.com/git"), "/"),
		GiteaClientID:     os.Getenv("GITEA_CLIENT_ID"),
		GiteaClientSecret: os.Getenv("GITEA_CLIENT_SECRET"),

		RebootIDURL: getenv("REBOOT_ID_API_URL", rebootid.DefaultURL),
		RebootIDKey: os.Getenv("REBOOT_ID_API_KEY"),

		Apple: wallet.AppleConfig{
			PassTypeID: os.Getenv("APPLE_PASS_TYPE_ID"),
			TeamID:     os.Getenv("APPLE_TEAM_ID"),
			CertFile:   os.Getenv("APPLE_PASS_CERT"),
			KeyFile:    os.Getenv("APPLE_PASS_KEY"),
			WWDRFile:   os.Getenv("APPLE_WWDR_CERT"),
			Org:        org,
		},
		Google: wallet.GoogleConfig{
			IssuerID: os.Getenv("GOOGLE_WALLET_ISSUER_ID"),
			KeyFile:  os.Getenv("GOOGLE_WALLET_KEY_FILE"),
			Org:      org,
		},
	}
	if len(cfg.AdminPassword) < 6 {
		log.Fatal("ADMIN_PASSWORD must be set (at least 6 characters)")
	}

	db, err := store.Open(getenv("DB_PATH", "data/passport.db"))
	if err != nil {
		log.Fatal(err)
	}
	defer db.Close()

	srv, err := server.New(cfg, db)
	if err != nil {
		log.Fatal(err)
	}
	for _, f := range srv.Features() {
		log.Print(f)
	}

	// New passports on 1 January, and Reboot ID data for anyone missing it.
	go every(10*time.Minute, srv.RenewPassports)
	go every(15*time.Minute, srv.SyncMissingRebootProfiles)

	httpServer := &http.Server{
		Addr:              os.Getenv("HOST") + ":" + port, // HOST=127.0.0.1 behind a reverse proxy
		Handler:           srv.Routes(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() {
		log.Printf("passport API listening on %s (public URL %s)", httpServer.Addr, cfg.BaseURL)
		if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatal(err)
		}
	}()

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	<-stop
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	httpServer.Shutdown(ctx)
}

// every runs job now and then every interval.
func every(interval time.Duration, job func()) {
	for {
		job()
		time.Sleep(interval)
	}
}

func getenv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
