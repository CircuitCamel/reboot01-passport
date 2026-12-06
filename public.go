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
		first := st.FirstName
		if first == "" {
			_, given := splitName(st.Name)
			if f := strings.Fields(given); len(f) > 0 {
				first = f[0]
			} else {
				first = st.Name
			}
		}
		data["FirstName"] = first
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
	ev, err := a.store.EventByID(id)
	if errors.Is(err, ErrNotFound) {
		http.NotFound(w, r)
		return
	} else if err != nil {
		a.serverError(w, err)
		return
	}
	var svg []byte
	if _, ok := stampDesign(ev.Stamp); ok {
		// Built-in stamp design, rendered from its component.
		html, err := a.renderStamp(ev.Stamp, dmy(ev.EventDate))
		if err != nil {
			a.serverError(w, err)
			return
		}
		svg = []byte(html)
	} else {
		if svg, err = a.store.BadgeSVG(id); err != nil {
			a.serverError(w, err)
			return
		}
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
