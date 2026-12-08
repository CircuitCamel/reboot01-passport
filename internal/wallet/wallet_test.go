package wallet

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
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/CircuitCamel/reboot01-passport/internal/store"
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

var ada = &store.Student{ID: 1, PassportNo: 0, Token: "0123456789abcdef0123456789abcdef", Name: "Ada Lovelace", StudentCode: "ada", CreatedAt: time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)}

func TestApplePass(t *testing.T) {
	certPath, keyPath, wwdrPath := testAppleCerts(t, t.TempDir())
	apple, err := LoadApple(AppleConfig{
		PassTypeID: "pass.test.jawaz", TeamID: "TEAM123456",
		CertFile: certPath, KeyFile: keyPath, WWDRFile: wwdrPath, Org: "Student Council",
	})
	if err != nil {
		t.Fatal(err)
	}
	pkpass, err := apple.Pass(ada)
	if err != nil {
		t.Fatal(err)
	}

	zr, err := zip.NewReader(bytes.NewReader(pkpass), int64(len(pkpass)))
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
	if pass.PassTypeIdentifier != "pass.test.jawaz" || pass.TeamIdentifier != "TEAM123456" || pass.SerialNumber != "jawaz-"+ada.Token {
		t.Fatalf("pass ids: %+v", pass)
	}
	if len(pass.Barcodes) != 1 || pass.Barcodes[0].Message != ada.Token || pass.Barcodes[0].Format != "PKBarcodeFormatQR" || pass.Barcodes[0].AltText != "#00000" {
		t.Fatalf("barcode: %+v", pass.Barcodes)
	}
	if len(pass.Generic.PrimaryFields) != 1 || pass.Generic.PrimaryFields[0].Value != "Ada Lovelace" {
		t.Fatalf("primary fields: %+v", pass.Generic.PrimaryFields)
	}
}

func TestAppleConfigErrors(t *testing.T) {
	certPath, keyPath, _ := testAppleCerts(t, t.TempDir())
	_, _, otherWWDR := testAppleCerts(t, t.TempDir()) // a different, unrelated CA

	if _, err := LoadApple(AppleConfig{PassTypeID: "x"}); err == nil {
		t.Error("partial config should fail")
	}
	cfg := AppleConfig{PassTypeID: "x", TeamID: "y", CertFile: certPath, KeyFile: keyPath, WWDRFile: otherWWDR}
	if _, err := LoadApple(cfg); err == nil || !strings.Contains(err.Error(), "WWDR") {
		t.Errorf("wrong WWDR should fail clearly, got %v", err)
	}
	if a, err := LoadApple(AppleConfig{}); a != nil || err != nil {
		t.Error("no config should mean disabled, not an error")
	}
}

// GoogleKeyFile writes a service account key file and returns its path.
func googleKeyFile(t *testing.T) (string, *rsa.PrivateKey) {
	key, _ := rsa.GenerateKey(rand.Reader, 2048)
	keyDER, _ := x509.MarshalPKCS8PrivateKey(key)
	sa, _ := json.Marshal(map[string]string{
		"type": "service_account", "client_email": "wallet@test.iam.gserviceaccount.com",
		"private_key": string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})),
	})
	path := filepath.Join(t.TempDir(), "sa.json")
	os.WriteFile(path, sa, 0o600)
	return path, key
}

func TestGoogleSaveURL(t *testing.T) {
	keyFile, key := googleKeyFile(t)
	if g, err := LoadGoogle(GoogleConfig{}); g != nil || err != nil {
		t.Error("no config should mean disabled, not an error")
	}
	if _, err := LoadGoogle(GoogleConfig{IssuerID: "x"}); err == nil {
		t.Error("partial config should fail")
	}
	g, err := LoadGoogle(GoogleConfig{IssuerID: "3388000000012345678", KeyFile: keyFile, Org: "Student Council", BaseURL: "https://jawaz.example.org"})
	if err != nil {
		t.Fatal(err)
	}
	loc, err := g.SaveURL(ada)
	const prefix = "https://pay.google.com/gp/v/save/"
	if err != nil || !strings.HasPrefix(loc, prefix) {
		t.Fatalf("save url: %s %v", loc, err)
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
	if obj.ID != "3388000000012345678.jawaz-"+ada.Token || obj.Barcode.Type != "QR_CODE" || obj.Barcode.Value != ada.Token || obj.Barcode.AlternateText != "#00000" {
		t.Fatalf("object: %+v", obj)
	}
	if obj.Logo == nil || obj.Logo.SourceURI.URI != "https://jawaz.example.org/api/wallet/logo.png" {
		t.Fatalf("logo: %+v", obj.Logo)
	}
}

func TestIcon(t *testing.T) {
	img, err := png.Decode(bytes.NewReader(Icon(660)))
	if err != nil || img.Bounds().Dx() != 660 {
		t.Fatalf("icon: %v %v", err, img)
	}
}
