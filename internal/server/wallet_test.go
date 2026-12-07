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
	for _, p := range []string{"/jawaz/wallet.pkpass", "/jawaz/wallet/google"} {
		if rr := e.get(t, p, st); rr.Code != http.StatusNotFound {
			t.Errorf("%s when off: %d", p, rr.Code)
		}
	}
	if body := e.get(t, "/jawaz", st).Body.String(); strings.Contains(body, "/jawaz/wallet") {
		t.Error("wallet buttons shown while off")
	}
	img, err := png.Decode(e.get(t, "/wallet/logo.png", nil).Body)
	if err != nil || img.Bounds().Dx() != 660 {
		t.Fatalf("logo: %v %v", err, img)
	}
}

func TestGoogleWalletButton(t *testing.T) {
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

	if rr := e.get(t, "/jawaz/wallet/google", nil); rr.Code != http.StatusSeeOther || rr.Header().Get("Location") != "/" {
		t.Fatalf("signed out: %d %s", rr.Code, rr.Header().Get("Location"))
	}
	if rr := e.get(t, "/jawaz/wallet/google", st); rr.Code != http.StatusSeeOther || !strings.HasPrefix(rr.Header().Get("Location"), "https://pay.google.com/gp/v/save/") {
		t.Fatalf("redirect: %d %s", rr.Code, rr.Header().Get("Location"))
	}
	if body := e.get(t, "/jawaz", st).Body.String(); !strings.Contains(body, "/jawaz/wallet/google") || strings.Contains(body, "wallet.pkpass") {
		t.Fatal("passport page should show only the Google Wallet button")
	}
}
