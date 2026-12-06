package main

import (
	"archive/zip"
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"image/png"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/smallstep/pkcs7"
)

// testAppleCerts writes a fake WWDR CA, a pass cert it issued, and the pass
// key into dir, returning their paths.
func testAppleCerts(t *testing.T, dir string) (certPath, keyPath, wwdrPath string) {
	t.Helper()
	caKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	caTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "Test WWDR"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign,
	}
	caDER, _ := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	ca, _ := x509.ParseCertificate(caDER)

	passKey, _ := rsa.GenerateKey(rand.Reader, 2048)
	passTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "Pass Type ID: pass.test.jawaz"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature,
	}
	passDER, _ := x509.CreateCertificate(rand.Reader, passTmpl, ca, &passKey.PublicKey, caKey)

	certPath = filepath.Join(dir, "pass-cert.pem")
	keyPath = filepath.Join(dir, "pass-key.pem")
	wwdrPath = filepath.Join(dir, "wwdr.cer")
	os.WriteFile(certPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: passDER}), 0o600)
	keyDER, _ := x509.MarshalPKCS8PrivateKey(passKey)
	os.WriteFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}), 0o600)
	os.WriteFile(wwdrPath, caDER, 0o600) // Apple ships WWDR as DER .cer
	return
}

func walletEnv(t *testing.T, cfg Config) (*App, http.Handler, *Student) {
	t.Helper()
	s := testStore(t)
	cfg.AdminPassword = "secret123"
	if cfg.BaseURL == "" {
		cfg.BaseURL = "http://test"
	}
	if cfg.WalletOrg == "" {
		cfg.WalletOrg = "Student Council"
	}
	app, err := NewApp(cfg, s)
	if err != nil {
		t.Fatal(err)
	}
	st, _ := s.CreateStudent("Ada Lovelace", "ada")
	return app, app.Routes(), st
}

func signedInGet(t *testing.T, app *App, h http.Handler, st *Student, path string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest("GET", path, nil)
	if st != nil {
		rr := httptest.NewRecorder()
		app.setStudentSession(rr, st)
		for _, c := range rr.Result().Cookies() {
			r.AddCookie(c)
		}
	}
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, r)
	return rr
}

func TestAppleWalletPass(t *testing.T) {
	certPath, keyPath, wwdrPath := testAppleCerts(t, t.TempDir())
	app, h, st := walletEnv(t, Config{
		ApplePassTypeID: "pass.test.jawaz", AppleTeamID: "TEAM123456",
		ApplePassCert: certPath, ApplePassKey: keyPath, AppleWWDRCert: wwdrPath,
	})

	if rr := signedInGet(t, app, h, nil, "/jawaz/wallet.pkpass"); rr.Code != http.StatusSeeOther {
		t.Fatalf("signed out: %d", rr.Code)
	}
	rr := signedInGet(t, app, h, st, "/jawaz/wallet.pkpass")
	if rr.Code != 200 || rr.Header().Get("Content-Type") != "application/vnd.apple.pkpass" {
		t.Fatalf("pkpass: %d %v", rr.Code, rr.Header())
	}

	zr, err := zip.NewReader(bytes.NewReader(rr.Body.Bytes()), int64(rr.Body.Len()))
	if err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{}
	for _, f := range zr.File {
		rc, _ := f.Open()
		files[f.Name], _ = io.ReadAll(rc)
		rc.Close()
	}
	for _, name := range []string{"pass.json", "manifest.json", "signature", "icon.png", "icon@2x.png"} {
		if files[name] == nil {
			t.Fatalf("pkpass missing %s", name)
		}
	}

	// Every file is listed in the manifest with the right SHA-1.
	var manifest map[string]string
	json.Unmarshal(files["manifest.json"], &manifest)
	for name, data := range files {
		if name == "manifest.json" || name == "signature" {
			continue
		}
		sum := sha1.Sum(data)
		if manifest[name] != hex.EncodeToString(sum[:]) {
			t.Errorf("manifest hash mismatch for %s", name)
		}
	}

	// The signature is a valid detached PKCS#7 over the manifest, carrying the WWDR cert.
	p7, err := pkcs7.Parse(files["signature"])
	if err != nil {
		t.Fatal(err)
	}
	p7.Content = files["manifest.json"]
	if err := p7.Verify(); err != nil {
		t.Fatalf("signature doesn't verify: %v", err)
	}
	if len(p7.Certificates) != 2 {
		t.Fatalf("signature should include pass cert + WWDR, got %d certs", len(p7.Certificates))
	}

	var pass struct {
		PassTypeIdentifier string `json:"passTypeIdentifier"`
		TeamIdentifier     string `json:"teamIdentifier"`
		SerialNumber       string `json:"serialNumber"`
		Barcodes           []struct {
			Format, Message, AltText string
		} `json:"barcodes"`
		Generic struct {
			PrimaryFields []struct{ Value string } `json:"primaryFields"`
		} `json:"generic"`
	}
	json.Unmarshal(files["pass.json"], &pass)
	if pass.PassTypeIdentifier != "pass.test.jawaz" || pass.TeamIdentifier != "TEAM123456" || pass.SerialNumber != "jawaz-"+st.Token {
		t.Fatalf("pass ids: %+v", pass)
	}
	if len(pass.Barcodes) != 1 || pass.Barcodes[0].Message != st.Token || pass.Barcodes[0].Format != "PKBarcodeFormatQR" || pass.Barcodes[0].AltText != "#00000" {
		t.Fatalf("barcode: %+v", pass.Barcodes)
	}
	if tok, ok := parseToken(pass.Barcodes[0].Message); !ok || tok != st.Token {
		t.Fatal("scanner can't read the wallet barcode")
	}
	if len(pass.Generic.PrimaryFields) != 1 || pass.Generic.PrimaryFields[0].Value != "Ada Lovelace" {
		t.Fatalf("primary fields: %+v", pass.Generic.PrimaryFields)
	}

	// The passport page offers the button.
	if body := signedInGet(t, app, h, st, "/jawaz").Body.String(); !strings.Contains(body, "/jawaz/wallet.pkpass") || strings.Contains(body, "/jawaz/wallet/google") {
		t.Fatal("passport page should show only the Apple Wallet button")
	}
}

func TestAppleWalletConfigErrors(t *testing.T) {
	dir := t.TempDir()
	certPath, keyPath, _ := testAppleCerts(t, dir)
	_, _, otherWWDR := testAppleCerts(t, t.TempDir()) // a different, unrelated CA

	if _, err := loadAppleSigner(Config{ApplePassTypeID: "x"}); err == nil {
		t.Error("partial config should fail")
	}
	cfg := Config{ApplePassTypeID: "x", AppleTeamID: "y", ApplePassCert: certPath, ApplePassKey: keyPath, AppleWWDRCert: otherWWDR}
	if _, err := loadAppleSigner(cfg); err == nil || !strings.Contains(err.Error(), "WWDR") {
		t.Errorf("wrong WWDR should fail clearly, got %v", err)
	}
	if s, err := loadAppleSigner(Config{}); s != nil || err != nil {
		t.Error("no config should mean disabled, not an error")
	}
}

func TestGoogleWalletLink(t *testing.T) {
	key, _ := rsa.GenerateKey(rand.Reader, 2048)
	keyDER, _ := x509.MarshalPKCS8PrivateKey(key)
	sa, _ := json.Marshal(map[string]string{
		"type": "service_account", "client_email": "wallet@test.iam.gserviceaccount.com",
		"private_key": string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})),
	})
	keyFile := filepath.Join(t.TempDir(), "sa.json")
	os.WriteFile(keyFile, sa, 0o600)

	app, h, st := walletEnv(t, Config{
		BaseURL: "https://jawaz.example.org", GoogleWalletIssuerID: "3388000000012345678", GoogleWalletKeyFile: keyFile,
	})

	if rr := signedInGet(t, app, h, nil, "/jawaz/wallet/google"); rr.Code != http.StatusSeeOther || rr.Header().Get("Location") != "/" {
		t.Fatalf("signed out: %d %s", rr.Code, rr.Header().Get("Location"))
	}
	rr := signedInGet(t, app, h, st, "/jawaz/wallet/google")
	loc := rr.Header().Get("Location")
	const prefix = "https://pay.google.com/gp/v/save/"
	if rr.Code != http.StatusSeeOther || !strings.HasPrefix(loc, prefix) {
		t.Fatalf("redirect: %d %s", rr.Code, loc)
	}

	parts := strings.Split(strings.TrimPrefix(loc, prefix), ".")
	if len(parts) != 3 {
		t.Fatalf("not a JWT: %s", loc)
	}
	sig, _ := base64.RawURLEncoding.DecodeString(parts[2])
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err := rsa.VerifyPKCS1v15(&key.PublicKey, crypto.SHA256, sum[:], sig); err != nil {
		t.Fatalf("JWT signature invalid: %v", err)
	}
	body, _ := base64.RawURLEncoding.DecodeString(parts[1])
	var claims struct {
		Iss, Aud, Typ string
		Origins       []string
		Payload       struct {
			GenericObjects []struct {
				ID, ClassID string
				Barcode     struct{ Type, Value, AlternateText string }
				Logo        *struct {
					SourceURI struct{ URI string } `json:"sourceUri"`
				}
			}
		}
	}
	if err := json.Unmarshal(body, &claims); err != nil {
		t.Fatal(err)
	}
	if claims.Iss != "wallet@test.iam.gserviceaccount.com" || claims.Aud != "google" || claims.Typ != "savetowallet" || claims.Origins[0] != "https://jawaz.example.org" {
		t.Fatalf("claims: %+v", claims)
	}
	obj := claims.Payload.GenericObjects[0]
	if obj.ID != "3388000000012345678.jawaz-"+st.Token || obj.Barcode.Type != "QR_CODE" || obj.Barcode.Value != st.Token || obj.Barcode.AlternateText != "#00000" {
		t.Fatalf("object: %+v", obj)
	}
	if obj.Logo == nil || obj.Logo.SourceURI.URI != "https://jawaz.example.org/wallet/logo.png" {
		t.Fatalf("logo: %+v", obj.Logo)
	}

	if body := signedInGet(t, app, h, st, "/jawaz").Body.String(); !strings.Contains(body, "/jawaz/wallet/google") || strings.Contains(body, "wallet.pkpass") {
		t.Fatal("passport page should show only the Google Wallet button")
	}
}

func TestWalletDisabledAndLogo(t *testing.T) {
	app, h, st := walletEnv(t, Config{})
	for _, p := range []string{"/jawaz/wallet.pkpass", "/jawaz/wallet/google"} {
		if rr := signedInGet(t, app, h, st, p); rr.Code != http.StatusNotFound {
			t.Errorf("%s when disabled: %d", p, rr.Code)
		}
	}
	if body := signedInGet(t, app, h, st, "/jawaz").Body.String(); strings.Contains(body, "wallet-row") {
		t.Error("wallet buttons shown while disabled")
	}
	rr := signedInGet(t, app, h, nil, "/wallet/logo.png")
	img, err := png.Decode(rr.Body)
	if err != nil || img.Bounds().Dx() != 660 {
		t.Fatalf("logo: %v %v", err, img)
	}
}
