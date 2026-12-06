package main

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	qrcode "github.com/skip2/go-qrcode"
)

func (a *App) handleHome(w http.ResponseWriter, r *http.Request) {
	data := map[string]any{"GiteaEnabled": a.cfg.giteaEnabled()}
	st, err := a.currentStudent(r)
	if err != nil {
		a.serverError(w, err)
		return
	}
	if st != nil {
		data["Me"] = st
	}
	a.render(w, r, "home", data)
}

// writeQR renders a student's QR code. It holds only the scan code (the
// passport token), not a link: scanning it can award a badge but can't be
// used to open the passport, which needs the student's own sign-in.
func (a *App) writeQR(w http.ResponseWriter, st *Student) {
	png, err := qrcode.Encode(st.Token, qrcode.Medium, 512)
	if err != nil {
		a.serverError(w, err)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	// Same URL for every student on a shared device, so never cache it.
	w.Header().Set("Cache-Control", "no-store")
	w.Write(png)
}

func (a *App) handleBadge(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(strings.TrimSuffix(r.PathValue("file"), ".svg"), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	svg, err := a.store.BadgeSVG(id)
	if errors.Is(err, ErrNotFound) {
		http.NotFound(w, r)
		return
	} else if err != nil {
		a.serverError(w, err)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "image/svg+xml")
	// Even if opened directly, an uploaded SVG can't run script or load anything.
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; img-src data:; sandbox")
	h.Set("Cache-Control", "public, max-age=3600")
	w.Write(svg)
}
