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

func (s *Server) handleHome(w http.ResponseWriter, r *http.Request) {
	data := map[string]any{"GiteaEnabled": s.cfg.giteaEnabled()}
	st, err := s.currentStudent(r)
	if err != nil {
		serverError(w, err)
		return
	}
	if st != nil {
		data["Me"] = st
		data["FirstName"] = st.GivenName()
	}
	s.render(w, "home", data)
}

// handlePassport shows the signed-in student's current passport, with the
// shelf of their earlier ones.
func (s *Server) handlePassport(w http.ResponseWriter, r *http.Request) {
	st, ok := s.requireStudent(w, r)
	if !ok {
		return
	}
	p, err := s.store.CurrentPassport(st.ID)
	if err != nil {
		serverError(w, err)
		return
	}
	s.renderPassport(w, st, p)
}

// handleShelfPassport shows one of the student's earlier passports.
func (s *Server) handleShelfPassport(w http.ResponseWriter, r *http.Request) {
	st, ok := s.requireStudent(w, r)
	if !ok {
		return
	}
	id, err := pathID(r)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	p, err := s.store.PassportByID(st.ID, id)
	if errors.Is(err, store.ErrNotFound) {
		http.NotFound(w, r)
		return
	} else if err != nil {
		serverError(w, err)
		return
	}
	if p.Current {
		http.Redirect(w, r, "/jawaz", http.StatusSeeOther)
		return
	}
	s.renderPassport(w, st, p)
}

func (s *Server) renderPassport(w http.ResponseWriter, st *store.Student, p *store.Passport) {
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
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Robots-Tag", "noindex")
	s.render(w, "passport", map[string]any{
		"P":            buildPassportView(st, p, stamps),
		"Archived":     !p.Current,
		"Shelf":        shelfItems(all),
		"ShelfID":      p.ID,
		"AppleWallet":  s.apple != nil && p.Current,
		"GoogleWallet": s.google != nil && p.Current,
	})
}

// handleMyQR serves the signed-in student's QR code.
func (s *Server) handleMyQR(w http.ResponseWriter, r *http.Request) {
	if st, ok := s.requireStudent(w, r); ok {
		writeQR(w, st)
	}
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

// handleBadge serves an event's stamp as an SVG image.
func (s *Server) handleBadge(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(strings.TrimSuffix(r.PathValue("file"), ".svg"), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	ev, err := s.store.EventByID(id)
	if errors.Is(err, store.ErrNotFound) {
		http.NotFound(w, r)
		return
	} else if err != nil {
		serverError(w, err)
		return
	}
	var svg []byte
	if _, ok := stampDesign(ev.Stamp); ok {
		html, err := s.renderStamp(ev.Stamp, dmy(ev.EventDate))
		if err != nil {
			serverError(w, err)
			return
		}
		svg = []byte(html)
	} else if svg, err = s.store.BadgeSVG(id); err != nil {
		serverError(w, err)
		return
	}
	if len(svg) == 0 {
		http.NotFound(w, r)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "image/svg+xml")
	// Even if opened directly, an uploaded SVG can't run script or load anything.
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; img-src data:; sandbox")
	h.Set("Cache-Control", "public, max-age=3600")
	w.Write(svg)
}

// ---- wallet passes ----

func (s *Server) handleAppleWallet(w http.ResponseWriter, r *http.Request) {
	if s.apple == nil {
		http.NotFound(w, r)
		return
	}
	st, ok := s.requireStudent(w, r)
	if !ok {
		return
	}
	pkpass, err := s.apple.Pass(st)
	if err != nil {
		serverError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/vnd.apple.pkpass")
	w.Header().Set("Content-Disposition", `inline; filename="jawaz.pkpass"`)
	w.Header().Set("Cache-Control", "no-store")
	w.Write(pkpass)
}

func (s *Server) handleGoogleWallet(w http.ResponseWriter, r *http.Request) {
	if s.google == nil {
		http.NotFound(w, r)
		return
	}
	st, ok := s.requireStudent(w, r)
	if !ok {
		return
	}
	u, err := s.google.SaveURL(st)
	if err != nil {
		serverError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, u, http.StatusSeeOther)
}

// handleWalletLogo is the pass logo (Google Wallet fetches it from here).
func handleWalletLogo(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "public, max-age=86400")
	w.Write(wallet.Icon(660))
}
