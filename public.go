package main

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	qrcode "github.com/skip2/go-qrcode"
)

func (a *App) passportURL(token string) string { return a.cfg.BaseURL + "/p/" + token }

func (a *App) handleHome(w http.ResponseWriter, r *http.Request) {
	data := map[string]any{"GiteaEnabled": a.cfg.giteaEnabled()}
	if c, err := r.Cookie(studentCookie); err == nil {
		if tok, ok := parseToken(c.Value); ok {
			if st, err := a.store.StudentByToken(tok); err == nil {
				data["Me"] = st
			}
		}
	}
	a.render(w, r, "home", data)
}

// Page is one page of the passport book.
type Page struct {
	Number int
	Kind   string // "id", "badge", "blank"
	Stamp  Stamp
}

func (a *App) lookupStudent(w http.ResponseWriter, r *http.Request) (*Student, bool) {
	tok, ok := parseToken(r.PathValue("token"))
	if !ok {
		http.NotFound(w, r)
		return nil, false
	}
	st, err := a.store.StudentByToken(tok)
	if errors.Is(err, ErrNotFound) {
		http.NotFound(w, r)
		return nil, false
	} else if err != nil {
		a.serverError(w, err)
		return nil, false
	}
	return st, true
}

func (a *App) handlePassport(w http.ResponseWriter, r *http.Request) {
	st, ok := a.lookupStudent(w, r)
	if !ok {
		return
	}
	stamps, err := a.store.Stamps(st.ID)
	if err != nil {
		a.serverError(w, err)
		return
	}
	pages := []Page{{Kind: "id"}}
	for _, s := range stamps {
		pages = append(pages, Page{Kind: "badge", Stamp: s})
	}
	pages = append(pages, Page{Kind: "blank"})
	for i := range pages {
		pages[i].Number = i + 1
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Robots-Tag", "noindex")
	a.render(w, r, "passport", map[string]any{
		"Student": st,
		"Pages":   pages,
		"Total":   len(pages),
		"Badges":  len(stamps),
	})
}

func (a *App) handleQR(w http.ResponseWriter, r *http.Request) {
	st, ok := a.lookupStudent(w, r)
	if !ok {
		return
	}
	png, err := qrcode.Encode(a.passportURL(st.Token), qrcode.Medium, 512)
	if err != nil {
		a.serverError(w, err)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "private, max-age=86400")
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
