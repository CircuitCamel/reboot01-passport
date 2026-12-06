package main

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
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/smallstep/pkcs7"
)

// Phone wallet passes: Apple Wallet (.pkpass) and Google Wallet (Save link).
// Each is enabled only when its credentials are configured. The pass carries
// the same QR code as the passport page, so it works at the scanner.

const walletPassName = "Student Passport"

var (
	walletBG     = color.RGBA{0x1A, 0x19, 0x1C, 0xFF} // intra bgLevel1
	walletAccent = color.RGBA{0x75, 0x38, 0xFF, 0xFF} // intra purple40
)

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

// walletIcon draws a white pixel heart on the accent color, size x size px.
func walletIcon(size int) []byte {
	img := image.NewRGBA(image.Rect(0, 0, size, size))
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			img.Set(x, y, walletAccent)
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

func (a *App) handleWalletLogo(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "public, max-age=86400")
	w.Write(walletIcon(660))
}

func passFields(st *Student) (passNo, issued string) {
	return fmt.Sprintf("#%05d", st.PassportNo), st.CreatedAt.Format("2006-01-02")
}

// ---- Apple Wallet ----

type appleSigner struct {
	passTypeID string
	teamID     string
	org        string
	cert       *x509.Certificate
	key        crypto.PrivateKey
	wwdr       *x509.Certificate
}

func loadAppleSigner(c Config) (*appleSigner, error) {
	vals := []string{c.ApplePassTypeID, c.AppleTeamID, c.ApplePassCert, c.ApplePassKey, c.AppleWWDRCert}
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
		return nil, errors.New("Apple Wallet needs all of APPLE_PASS_TYPE_ID, APPLE_TEAM_ID, APPLE_PASS_CERT, APPLE_PASS_KEY and APPLE_WWDR_CERT")
	}
	cert, err := loadCertFile(c.ApplePassCert)
	if err != nil {
		return nil, fmt.Errorf("APPLE_PASS_CERT: %w", err)
	}
	key, err := loadKeyFile(c.ApplePassKey)
	if err != nil {
		return nil, fmt.Errorf("APPLE_PASS_KEY: %w", err)
	}
	wwdr, err := loadCertFile(c.AppleWWDRCert)
	if err != nil {
		return nil, fmt.Errorf("APPLE_WWDR_CERT: %w", err)
	}
	if err := cert.CheckSignatureFrom(wwdr); err != nil {
		return nil, fmt.Errorf("pass certificate isn't issued by APPLE_WWDR_CERT (use the matching WWDR intermediate, usually G4): %w", err)
	}
	return &appleSigner{passTypeID: c.ApplePassTypeID, teamID: c.AppleTeamID, org: c.WalletOrg, cert: cert, key: key, wwdr: wwdr}, nil
}

// Build returns a signed .pkpass for the student.
func (s *appleSigner) Build(st *Student) ([]byte, error) {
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
		"description":        s.org + " " + walletPassName,
		"logoText":           walletPassName,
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
		"icon.png":    walletIcon(29),
		"icon@2x.png": walletIcon(58),
		"icon@3x.png": walletIcon(87),
		"logo.png":    walletIcon(50),
		"logo@2x.png": walletIcon(100),
		"logo@3x.png": walletIcon(150),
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

func (a *App) handleAppleWallet(w http.ResponseWriter, r *http.Request) {
	if a.apple == nil {
		http.NotFound(w, r)
		return
	}
	st, ok := a.requireStudent(w, r)
	if !ok {
		return
	}
	pkpass, err := a.apple.Build(st)
	if err != nil {
		a.serverError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/vnd.apple.pkpass")
	w.Header().Set("Content-Disposition", `inline; filename="jawaz.pkpass"`)
	w.Header().Set("Cache-Control", "no-store")
	w.Write(pkpass)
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

type googleSigner struct {
	issuerID    string
	clientEmail string
	key         *rsa.PrivateKey
	org         string
	baseURL     string
}

func loadGoogleSigner(c Config) (*googleSigner, error) {
	if c.GoogleWalletIssuerID == "" && c.GoogleWalletKeyFile == "" {
		return nil, nil
	}
	if c.GoogleWalletIssuerID == "" || c.GoogleWalletKeyFile == "" {
		return nil, errors.New("Google Wallet needs both GOOGLE_WALLET_ISSUER_ID and GOOGLE_WALLET_KEY_FILE")
	}
	raw, err := os.ReadFile(c.GoogleWalletKeyFile)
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
	return &googleSigner{issuerID: c.GoogleWalletIssuerID, clientEmail: sa.ClientEmail, key: rsaKey, org: c.WalletOrg, baseURL: c.BaseURL}, nil
}

func localized(s string) map[string]any {
	return map[string]any{"defaultValue": map[string]string{"language": "en", "value": s}}
}

// SaveURL returns a "Save to Google Wallet" link carrying a signed JWT that
// defines the pass class and the student's pass object.
func (g *googleSigner) SaveURL(st *Student) (string, error) {
	passNo, issued := passFields(st)
	classID := g.issuerID + ".jawaz_passport"
	object := map[string]any{
		"id":                 g.issuerID + ".jawaz-" + st.Token,
		"classId":            classID,
		"state":              "ACTIVE",
		"cardTitle":          localized(g.org),
		"subheader":          localized(walletPassName),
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
			"sourceUri":          map[string]string{"uri": g.baseURL + "/wallet/logo.png"},
			"contentDescription": localized(walletPassName),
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

func (a *App) handleGoogleWallet(w http.ResponseWriter, r *http.Request) {
	if a.google == nil {
		http.NotFound(w, r)
		return
	}
	st, ok := a.requireStudent(w, r)
	if !ok {
		return
	}
	u, err := a.google.SaveURL(st)
	if err != nil {
		a.serverError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, u, http.StatusSeeOther)
}
