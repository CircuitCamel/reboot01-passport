// Package wallet builds phone wallet passes: Apple Wallet (.pkpass) and
// Google Wallet ("Save to Google Wallet" links). The pass carries the same QR
// code as the passport page, so it works at the scanner.
package wallet

import (
	"archive/zip"
	"bytes"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"strings"
	"time"

	"github.com/CircuitCamel/reboot01-passport/internal/store"

	"github.com/smallstep/pkcs7"
)

const passName = "Student Passport"

var accent = color.RGBA{0x75, 0x38, 0xFF, 0xFF} // intra purple40

// ---- icon (pixel heart, drawn in code) ----

var heartRows = []string{
	"........",
	".##..##.",
	"########",
	"########",
	".######.",
	"..####..",
	"...##...",
	"........",
}

// Icon draws a white pixel heart on the accent color, size x size px (PNG).
func Icon(size int) []byte {
	img := image.NewRGBA(image.Rect(0, 0, size, size))
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			img.Set(x, y, accent)
		}
	}
	// The 8x8 heart fills ~70% of the icon, centred.
	cell := size * 7 / 10 / 8
	if cell < 1 {
		cell = 1
	}
	off := (size - cell*8) / 2
	for gy, row := range heartRows {
		for gx, c := range row {
			if c != '#' {
				continue
			}
			for y := 0; y < cell; y++ {
				for x := 0; x < cell; x++ {
					img.Set(off+gx*cell+x, off+gy*cell+y, color.White)
				}
			}
		}
	}
	var buf bytes.Buffer
	png.Encode(&buf, img)
	return buf.Bytes()
}

func passFields(st *store.Student) (passNo, issued string) {
	return fmt.Sprintf("#%05d", st.PassportNo), st.CreatedAt.Format("2006-01-02")
}

// ---- Apple Wallet ----

// AppleConfig is the Apple Wallet setup; all fields are needed.
type AppleConfig struct {
	PassTypeID string
	TeamID     string
	CertFile   string // pass type certificate (PEM or DER)
	KeyFile    string // its private key (unencrypted PEM)
	WWDRFile   string // Apple WWDR intermediate certificate
	Org        string
}

// Apple builds signed .pkpass files.
type Apple struct {
	passTypeID string
	teamID     string
	org        string
	cert       *x509.Certificate
	key        crypto.PrivateKey
	wwdr       *x509.Certificate
}

// LoadApple reads the certificates. It returns nil (Apple Wallet off) when
// nothing is configured, and an error when only part of it is.
func LoadApple(c AppleConfig) (*Apple, error) {
	vals := []string{c.PassTypeID, c.TeamID, c.CertFile, c.KeyFile, c.WWDRFile}
	set := 0
	for _, v := range vals {
		if v != "" {
			set++
		}
	}
	if set == 0 {
		return nil, nil
	}
	if set != len(vals) {
		return nil, errors.New("incomplete Apple Wallet setup: set all of APPLE_PASS_TYPE_ID, APPLE_TEAM_ID, APPLE_PASS_CERT, APPLE_PASS_KEY and APPLE_WWDR_CERT")
	}
	cert, err := loadCertFile(c.CertFile)
	if err != nil {
		return nil, fmt.Errorf("APPLE_PASS_CERT: %w", err)
	}
	key, err := loadKeyFile(c.KeyFile)
	if err != nil {
		return nil, fmt.Errorf("APPLE_PASS_KEY: %w", err)
	}
	wwdr, err := loadCertFile(c.WWDRFile)
	if err != nil {
		return nil, fmt.Errorf("APPLE_WWDR_CERT: %w", err)
	}
	if err := cert.CheckSignatureFrom(wwdr); err != nil {
		return nil, fmt.Errorf("pass certificate isn't issued by APPLE_WWDR_CERT (use the matching WWDR intermediate, usually G4): %w", err)
	}
	return &Apple{passTypeID: c.PassTypeID, teamID: c.TeamID, org: c.Org, cert: cert, key: key, wwdr: wwdr}, nil
}

// Pass returns a signed .pkpass for the student.
func (s *Apple) Pass(st *store.Student) ([]byte, error) {
	passNo, issued := passFields(st)
	field := func(key, label, value string) map[string]string {
		return map[string]string{"key": key, "label": label, "value": value}
	}
	pass := map[string]any{
		"formatVersion":      1,
		"passTypeIdentifier": s.passTypeID,
		"teamIdentifier":     s.teamID,
		"serialNumber":       "jawaz-" + st.Token,
		"organizationName":   s.org,
		"description":        s.org + " " + passName,
		"logoText":           passName,
		"foregroundColor":    "rgb(255, 255, 255)",
		"backgroundColor":    "rgb(26, 25, 28)",
		"labelColor":         "rgb(202, 173, 255)",
		"sharingProhibited":  true,
		"generic": map[string]any{
			"headerFields":    []any{field("passport_no", "PASSPORT NO.", passNo)},
			"primaryFields":   []any{field("name", "NAME", st.Name)},
			"secondaryFields": []any{field("username", "USERNAME", st.StudentCode), field("issued", "ISSUED", issued)},
		},
		"barcodes": []any{map[string]string{
			"format":          "PKBarcodeFormatQR",
			"message":         st.Token,
			"messageEncoding": "iso-8859-1",
			"altText":         passNo,
		}},
	}
	passJSON, err := json.Marshal(pass)
	if err != nil {
		return nil, err
	}
	files := map[string][]byte{
		"pass.json":   passJSON,
		"icon.png":    Icon(29),
		"icon@2x.png": Icon(58),
		"icon@3x.png": Icon(87),
		"logo.png":    Icon(50),
		"logo@2x.png": Icon(100),
		"logo@3x.png": Icon(150),
	}

	manifest := map[string]string{}
	for name, data := range files {
		sum := sha1.Sum(data)
		manifest[name] = hex.EncodeToString(sum[:])
	}
	manifestJSON, err := json.Marshal(manifest)
	if err != nil {
		return nil, err
	}

	sd, err := pkcs7.NewSignedData(manifestJSON)
	if err != nil {
		return nil, err
	}
	sd.SetDigestAlgorithm(pkcs7.OIDDigestAlgorithmSHA256)
	if err := sd.AddSignerChain(s.cert, s.key, []*x509.Certificate{s.wwdr}, pkcs7.SignerInfoConfig{}); err != nil {
		return nil, fmt.Errorf("sign manifest: %w", err)
	}
	sd.Detach()
	signature, err := sd.Finish()
	if err != nil {
		return nil, err
	}

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	add := func(name string, data []byte) error {
		f, err := zw.Create(name)
		if err != nil {
			return err
		}
		_, err = f.Write(data)
		return err
	}
	for name, data := range files {
		if err := add(name, data); err != nil {
			return nil, err
		}
	}
	if err := add("manifest.json", manifestJSON); err != nil {
		return nil, err
	}
	if err := add("signature", signature); err != nil {
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func loadCertFile(path string) (*x509.Certificate, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if b, _ := pem.Decode(raw); b != nil {
		raw = b.Bytes
	}
	return x509.ParseCertificate(raw) // PEM or DER (Apple's .cer files are DER)
}

func loadKeyFile(path string) (crypto.PrivateKey, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return parsePrivateKeyPEM(raw)
}

func parsePrivateKeyPEM(raw []byte) (crypto.PrivateKey, error) {
	for {
		var b *pem.Block
		b, raw = pem.Decode(raw)
		if b == nil {
			return nil, errors.New("no private key found (expected an unencrypted PEM key)")
		}
		switch b.Type {
		case "PRIVATE KEY":
			return x509.ParsePKCS8PrivateKey(b.Bytes)
		case "RSA PRIVATE KEY":
			return x509.ParsePKCS1PrivateKey(b.Bytes)
		case "EC PRIVATE KEY":
			return x509.ParseECPrivateKey(b.Bytes)
		case "ENCRYPTED PRIVATE KEY":
			return nil, errors.New("key is encrypted; export it without a passphrase (openssl ... -nodes)")
		}
	}
}

// ---- Google Wallet ----

// GoogleConfig is the Google Wallet setup; IssuerID and KeyFile are needed.
type GoogleConfig struct {
	IssuerID string
	KeyFile  string // service account JSON key
	Org      string
	BaseURL  string // public URL of the site (Google fetches the logo there)
}

// Google makes "Save to Google Wallet" links.
type Google struct {
	issuerID    string
	clientEmail string
	key         *rsa.PrivateKey
	org         string
	baseURL     string
}

// LoadGoogle reads the service account key. It returns nil (Google Wallet
// off) when nothing is configured, and an error when only part of it is.
func LoadGoogle(c GoogleConfig) (*Google, error) {
	if c.IssuerID == "" && c.KeyFile == "" {
		return nil, nil
	}
	if c.IssuerID == "" || c.KeyFile == "" {
		return nil, errors.New("incomplete Google Wallet setup: set both GOOGLE_WALLET_ISSUER_ID and GOOGLE_WALLET_KEY_FILE")
	}
	raw, err := os.ReadFile(c.KeyFile)
	if err != nil {
		return nil, fmt.Errorf("GOOGLE_WALLET_KEY_FILE: %w", err)
	}
	var sa struct {
		ClientEmail string `json:"client_email"`
		PrivateKey  string `json:"private_key"`
	}
	if err := json.Unmarshal(raw, &sa); err != nil || sa.ClientEmail == "" || sa.PrivateKey == "" {
		return nil, errors.New("GOOGLE_WALLET_KEY_FILE must be a service account JSON key (with client_email and private_key)")
	}
	key, err := parsePrivateKeyPEM([]byte(sa.PrivateKey))
	if err != nil {
		return nil, fmt.Errorf("GOOGLE_WALLET_KEY_FILE: %w", err)
	}
	rsaKey, ok := key.(*rsa.PrivateKey)
	if !ok {
		return nil, errors.New("GOOGLE_WALLET_KEY_FILE: expected an RSA key")
	}
	return &Google{issuerID: c.IssuerID, clientEmail: sa.ClientEmail, key: rsaKey, org: c.Org, baseURL: c.BaseURL}, nil
}

func localized(s string) map[string]any {
	return map[string]any{"defaultValue": map[string]string{"language": "en", "value": s}}
}

// SaveURL returns a "Save to Google Wallet" link carrying a signed JWT that
// defines the pass class and the student's pass object.
func (g *Google) SaveURL(st *store.Student) (string, error) {
	passNo, issued := passFields(st)
	classID := g.issuerID + ".jawaz_passport"
	object := map[string]any{
		"id":                 g.issuerID + ".jawaz-" + st.Token,
		"classId":            classID,
		"state":              "ACTIVE",
		"cardTitle":          localized(g.org),
		"subheader":          localized(passName),
		"header":             localized(st.Name),
		"hexBackgroundColor": "#1A191C",
		"barcode": map[string]string{
			"type":          "QR_CODE",
			"value":         st.Token,
			"alternateText": passNo,
		},
		"textModulesData": []map[string]string{
			{"id": "passport_no", "header": "Passport No.", "body": passNo},
			{"id": "username", "header": "Username", "body": st.StudentCode},
			{"id": "issued", "header": "Issued", "body": issued},
		},
	}
	// Google fetches the logo itself, so it must be a public https URL.
	if strings.HasPrefix(g.baseURL, "https://") {
		object["logo"] = map[string]any{
			"sourceUri":          map[string]string{"uri": g.baseURL + "/api/wallet/logo.png"},
			"contentDescription": localized(passName),
		}
	}
	claims := map[string]any{
		"iss":     g.clientEmail,
		"aud":     "google",
		"typ":     "savetowallet",
		"iat":     time.Now().Unix(),
		"origins": []string{g.baseURL},
		"payload": map[string]any{
			"genericClasses": []any{map[string]string{"id": classID}},
			"genericObjects": []any{object},
		},
	}
	jwt, err := signJWT(g.key, claims)
	if err != nil {
		return "", err
	}
	return "https://pay.google.com/gp/v/save/" + jwt, nil
}

func signJWT(key *rsa.PrivateKey, claims any) (string, error) {
	enc := base64.RawURLEncoding
	header := enc.EncodeToString([]byte(`{"alg":"RS256","typ":"JWT"}`))
	body, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	signingInput := header + "." + enc.EncodeToString(body)
	sum := sha256.Sum256([]byte(signingInput))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
	if err != nil {
		return "", err
	}
	return signingInput + "." + enc.EncodeToString(sig), nil
}
