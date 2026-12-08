package server

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"image/png"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/CircuitCamel/reboot01-passport/internal/wallet"
)

func TestWalletDisabled(t *testing.T) {
	e := newEnv(t)
	st, _ := e.srv.store.CreateStudent("Ada Lovelace", "ada")
	for _, p := range []string{"/api/me/wallet/apple", "/api/me/wallet/google"} {
		if rr := e.get(t, p, st); rr.Code != http.StatusNotFound || !strings.Contains(rr.Body.String(), "not_configured") {
			t.Errorf("%s when off: %d", p, rr.Code)
		}
	}
	if body := e.get(t, "/api/me/passport", st).Body.String(); strings.Contains(body, "/api/me/wallet") {
		t.Error("wallet links shown while off")
	}
	img, err := png.Decode(e.get(t, "/api/wallet/logo.png", nil).Body)
	if err != nil || img.Bounds().Dx() != 660 {
		t.Fatalf("logo: %v %v", err, img)
	}
}

func TestGoogleWalletLink(t *testing.T) {
	key, _ := rsa.GenerateKey(rand.Reader, 2048)
	keyDER, _ := x509.MarshalPKCS8PrivateKey(key)
	sa, _ := json.Marshal(map[string]string{
		"client_email": "wallet@test.iam.gserviceaccount.com",
		"private_key":  string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})),
	})
	keyFile := filepath.Join(t.TempDir(), "sa.json")
	os.WriteFile(keyFile, sa, 0o600)

	e := newEnvWith(t, Config{BaseURL: "https://jawaz.example.org", Google: wallet.GoogleConfig{IssuerID: "3388000000012345678", KeyFile: keyFile}})
	st, _ := e.srv.store.CreateStudent("Ada Lovelace", "ada")

	if rr := e.get(t, "/api/me/wallet/google", nil); rr.Code != http.StatusUnauthorized {
		t.Fatalf("signed out: %d", rr.Code)
	}
	var link map[string]string
	decode(t, e.get(t, "/api/me/wallet/google", st), http.StatusOK, &link)
	if !strings.HasPrefix(link["url"], "https://pay.google.com/gp/v/save/") {
		t.Fatalf("link: %v", link)
	}
	var pp passportResponse
	decode(t, e.get(t, "/api/me/passport", st), http.StatusOK, &pp)
	if pp.Wallet.Google != "/api/me/wallet/google" || pp.Wallet.Apple != "" {
		t.Fatalf("wallet links: %+v", pp.Wallet)
	}
}
