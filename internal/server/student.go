package server

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	qrcode "github.com/skip2/go-qrcode"

	"github.com/CircuitCamel/reboot01-passport/internal/store"
	"github.com/CircuitCamel/reboot01-passport/internal/wallet"
)

// ---- the signed-in student ----

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request, st *store.Student) {
	writeJSON(w, http.StatusOK, toStudent(st, "/api/me/qr.png"))
}

// passportResponse is one passport, laid out page by page, with the
// student's shelf of earlier passports.
type passportResponse struct {
	Passport     passportJSON   `json:"passport"`
	PassportView                // id_page, spreads, stamps
	Shelf        []passportJSON `json:"shelf"` // earlier passports, newest first
	QRURL        string         `json:"qr_url,omitempty"`
	Wallet       walletLinks    `json:"wallet"`
}

// walletLinks are set only for the current passport, and only for wallets
// that are configured.
type walletLinks struct {
	Apple  string `json:"apple,omitempty"`
	Google string `json:"google,omitempty"`
}

// handleMyPassport is the student's current passport.
func (s *Server) handleMyPassport(w http.ResponseWriter, r *http.Request, st *store.Student) {
	p, err := s.store.CurrentPassport(st.ID)
	if err != nil {
		serverError(w, err)
		return
	}
	s.writePassport(w, st, p)
}

// handleMyPassports lists all the student's passports, current first.
func (s *Server) handleMyPassports(w http.ResponseWriter, r *http.Request, st *store.Student) {
	all, err := s.store.StudentPassports(st.ID)
	if err != nil {
		serverError(w, err)
		return
	}
	out := make([]passportJSON, len(all))
	for i := range all {
		out[i] = toPassport(&all[i])
	}
	writeJSON(w, http.StatusOK, out)
}

// handleMyPassportByID is one of the student's passports (another
// student's passport is "not found").
func (s *Server) handleMyPassportByID(w http.ResponseWriter, r *http.Request, st *store.Student) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	p, err := s.store.PassportByID(st.ID, id)
	if err != nil {
		storeError(w, err)
		return
	}
	s.writePassport(w, st, p)
}

func (s *Server) writePassport(w http.ResponseWriter, st *store.Student, p *store.Passport) {
	stamps, err := s.store.Stamps(p.ID)
	if err != nil {
		serverError(w, err)
		return
	}
	all, err := s.store.StudentPassports(st.ID)
	if err != nil {
		serverError(w, err)
		return
	}
	resp := passportResponse{
		Passport:     toPassport(p),
		PassportView: buildPassportView(st, p, stamps),
		Shelf:        []passportJSON{},
	}
	for i := range all {
		if !all[i].Current {
			resp.Shelf = append(resp.Shelf, toPassport(&all[i]))
		}
	}
	if p.Current {
		resp.QRURL = "/api/me/qr.png"
		if s.apple != nil {
			resp.Wallet.Apple = "/api/me/wallet/apple"
		}
		if s.google != nil {
			resp.Wallet.Google = "/api/me/wallet/google"
		}
	}
	w.Header().Set("X-Robots-Tag", "noindex")
	writeJSON(w, http.StatusOK, resp)
}

// handleMyQR serves the signed-in student's QR code.
func (s *Server) handleMyQR(w http.ResponseWriter, r *http.Request, st *store.Student) {
	writeQR(w, st)
}

// writeQR renders a student's QR code. It holds only the scan code (the
// student's token), not a link: scanning it can award a stamp but can't
// open the passport, which needs the student's own sign-in.
func writeQR(w http.ResponseWriter, st *store.Student) {
	png, err := qrcode.Encode(st.Token, qrcode.Medium, 512)
	if err != nil {
		serverError(w, err)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	// Same URL for every student on a shared device, so never cache it.
	w.Header().Set("Cache-Control", "no-store")
	w.Write(png)
}

// ---- wallet passes ----

func (s *Server) handleAppleWallet(w http.ResponseWriter, r *http.Request, st *store.Student) {
	if s.apple == nil {
		writeError(w, http.StatusNotFound, "not_configured", "Apple Wallet passes are not set up.")
		return
	}
	pkpass, err := s.apple.Pass(st)
	if err != nil {
		serverError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/vnd.apple.pkpass")
	w.Header().Set("Content-Disposition", `inline; filename="jawaz.pkpass"`)
	w.Write(pkpass)
}

// handleGoogleWallet answers with the "Add to Google Wallet" link.
func (s *Server) handleGoogleWallet(w http.ResponseWriter, r *http.Request, st *store.Student) {
	if s.google == nil {
		writeError(w, http.StatusNotFound, "not_configured", "Google Wallet passes are not set up.")
		return
	}
	u, err := s.google.SaveURL(st)
	if err != nil {
		serverError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"url": u})
}

// handleWalletLogo is the pass logo (Google Wallet fetches it from here).
func handleWalletLogo(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "public, max-age=86400")
	w.Write(wallet.Icon(660))
}

// ---- stamp artwork (public) ----

// handleStampDesigns lists the built-in stamps, for the new-event form.
func (s *Server) handleStampDesigns(w http.ResponseWriter, r *http.Request) {
	type design struct {
		StampDesign
		ImageURL string `json:"image_url"`
		IconURL  string `json:"icon_url"`
	}
	out := make([]design, len(stampDesigns))
	for i, d := range stampDesigns {
		out[i] = design{d, "/api/stamps/" + d.Key + ".svg", "/api/stamps/" + d.Key + "/icon.svg"}
	}
	writeJSON(w, http.StatusOK, out)
}

// handleStampPreview is a built-in stamp's artwork; ?date=DD.MM.YYYY sets
// the date printed on it (today by default).
func (s *Server) handleStampPreview(w http.ResponseWriter, r *http.Request) {
	key, ok := strings.CutSuffix(r.PathValue("file"), ".svg")
	if _, known := stampDesign(key); !ok || !known {
		writeError(w, http.StatusNotFound, "not_found", "No such stamp design.")
		return
	}
	date := r.URL.Query().Get("date")
	if date == "" {
		date = s.now().Format("02.01.2006")
	}
	svg, err := s.stamps.render(key, date)
	if err != nil {
		serverError(w, err)
		return
	}
	writeSVG(w, svg)
}

func (s *Server) handleStampIcon(w http.ResponseWriter, r *http.Request) {
	key := r.PathValue("key")
	if _, ok := stampDesign(key); !ok {
		writeError(w, http.StatusNotFound, "not_found", "No such stamp design.")
		return
	}
	svg, err := s.stamps.icon(key)
	if err != nil {
		serverError(w, err)
		return
	}
	writeSVG(w, svg)
}

// handleBadge serves an event's stamp as an SVG image.
func (s *Server) handleBadge(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(strings.TrimSuffix(r.PathValue("file"), ".svg"), 10, 64)
	if err != nil {
		writeError(w, http.StatusNotFound, "not_found", "No such badge.")
		return
	}
	ev, err := s.store.EventByID(id)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "No such badge.")
		return
	} else if err != nil {
		serverError(w, err)
		return
	}
	var svg []byte
	if _, ok := stampDesign(ev.Stamp); ok {
		svg, err = s.stamps.render(ev.Stamp, dmy(ev.EventDate))
	} else {
		svg, err = s.store.BadgeSVG(id)
	}
	if err != nil {
		serverError(w, err)
		return
	}
	if len(svg) == 0 {
		writeError(w, http.StatusNotFound, "not_found", "No such badge.")
		return
	}
	writeSVG(w, svg)
}

func writeSVG(w http.ResponseWriter, svg []byte) {
	h := w.Header()
	h.Set("Content-Type", "image/svg+xml")
	// Even if opened directly, an uploaded SVG can't run script or load anything.
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; img-src data:; sandbox")
	h.Set("Cache-Control", "public, max-age=3600")
	// Frontends on another origin may show it with <img>.
	h.Set("Cross-Origin-Resource-Policy", "cross-origin")
	w.Write(svg)
}
