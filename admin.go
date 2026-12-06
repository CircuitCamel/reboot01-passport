package main

import (
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

func flash(w http.ResponseWriter, r *http.Request, msg string) {
	http.Redirect(w, r, "/admin?msg="+url.QueryEscape(msg), http.StatusSeeOther)
}

func pathID(r *http.Request) (int64, error) {
	return strconv.ParseInt(r.PathValue("id"), 10, 64)
}

func (a *App) handleDashboard(w http.ResponseWriter, r *http.Request) {
	events, err := a.store.ListEvents()
	if err != nil {
		a.serverError(w, err)
		return
	}
	students, err := a.store.ListStudents()
	if err != nil {
		a.serverError(w, err)
		return
	}
	a.render(w, r, "admin", map[string]any{
		"Events":   events,
		"Students": students,
		"Msg":      r.URL.Query().Get("msg"),
		"Designs":  stampDesigns,
		"BaseURL":  a.cfg.BaseURL,
	})
}

// ---- students ----

func (a *App) handleCreateStudent(w http.ResponseWriter, r *http.Request) {
	st, err := a.store.CreateStudent(r.FormValue("name"), r.FormValue("student_code"))
	if err == nil && strings.TrimSpace(r.FormValue("cohort")) != "" {
		err = a.store.SetStudentCohort(st.ID, r.FormValue("cohort"))
	}
	switch {
	case errors.Is(err, ErrDuplicate):
		flash(w, r, "A student with that student ID already exists.")
	case err != nil:
		flash(w, r, "Could not add student: "+err.Error())
	default:
		flash(w, r, "Added "+st.Name+".")
	}
}

// ImportResult summarises a CSV import.
type ImportResult struct {
	Added, Duplicates, Invalid int
}

// importStudentsCSV reads "name,student_code" rows. A header row is skipped.
func (a *App) importStudentsCSV(rd io.Reader) (ImportResult, error) {
	var res ImportResult
	cr := csv.NewReader(rd)
	cr.FieldsPerRecord = -1
	cr.TrimLeadingSpace = true
	first := true
	for {
		rec, err := cr.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return res, fmt.Errorf("CSV error: %v", err)
		}
		if first {
			first = false
			if len(rec) > 0 && strings.EqualFold(strings.TrimSpace(strings.TrimPrefix(rec[0], "\uFEFF")), "name") {
				continue
			}
		}
		if len(rec) < 2 || strings.TrimSpace(rec[0]) == "" || strings.TrimSpace(rec[1]) == "" {
			if len(rec) == 1 && strings.TrimSpace(rec[0]) == "" {
				continue // blank line
			}
			res.Invalid++
			continue
		}
		st, err := a.store.CreateStudent(strings.TrimPrefix(rec[0], "\uFEFF"), rec[1])
		if err == nil && len(rec) > 2 && strings.TrimSpace(rec[2]) != "" {
			err = a.store.SetStudentCohort(st.ID, rec[2])
		}
		switch {
		case errors.Is(err, ErrDuplicate):
			res.Duplicates++
		case err != nil:
			return res, err
		default:
			res.Added++
		}
	}
	return res, nil
}

func (a *App) handleImportStudents(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseMultipartForm(4 << 20); err != nil && !errors.Is(err, http.ErrNotMultipart) {
		flash(w, r, "Upload too large or invalid.")
		return
	}
	var rd io.Reader
	if f, _, err := r.FormFile("csv"); err == nil {
		defer f.Close()
		rd = f
	} else if txt := strings.TrimSpace(r.FormValue("csv_text")); txt != "" {
		rd = strings.NewReader(txt)
	} else {
		flash(w, r, "Choose a CSV file or paste CSV text.")
		return
	}
	res, err := a.importStudentsCSV(rd)
	if err != nil {
		flash(w, r, fmt.Sprintf("Import stopped after %d added: %v", res.Added, err))
		return
	}
	flash(w, r, fmt.Sprintf("Import done: %d added, %d already existed, %d invalid rows.", res.Added, res.Duplicates, res.Invalid))
}

func (a *App) handleDeleteStudent(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if err := a.store.DeleteStudent(id); err != nil {
		a.serverError(w, err)
		return
	}
	flash(w, r, "Student deleted.")
}

func (a *App) handleExportStudents(w http.ResponseWriter, r *http.Request) {
	students, err := a.store.ListStudents()
	if err != nil {
		a.serverError(w, err)
		return
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="passports.csv"`)
	cw := csv.NewWriter(w)
	cw.Write([]string{"passport_no", "name", "student_code", "badges"})
	for _, s := range students {
		cw.Write([]string{fmt.Sprintf("%05d", s.PassportNo), s.Name, s.StudentCode, strconv.Itoa(s.BadgeCount)})
	}
	cw.Flush()
}

// handleStudentQR serves any student's QR code, for the printable cards.
func (a *App) handleStudentQR(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	st, err := a.store.StudentByID(id)
	if errors.Is(err, ErrNotFound) {
		http.NotFound(w, r)
		return
	} else if err != nil {
		a.serverError(w, err)
		return
	}
	a.writeQR(w, st)
}

func (a *App) handlePrint(w http.ResponseWriter, r *http.Request) {
	students, err := a.store.ListStudents()
	if err != nil {
		a.serverError(w, err)
		return
	}
	a.render(w, r, "print", map[string]any{"Students": students})
}

// ---- events ----

func (a *App) handleCreateEvent(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxSVGBytes+(64<<10))
	if err := r.ParseMultipartForm(maxSVGBytes + (64 << 10)); err != nil {
		flash(w, r, "Upload too large or invalid (badge must be under 1 MB).")
		return
	}
	in := EventInput{
		Name:      r.FormValue("name"),
		Date:      r.FormValue("date"),
		Tagline:   r.FormValue("tagline"),
		Venue:     r.FormValue("venue"),
		Organiser: r.FormValue("organiser"),
		Stamp:     r.FormValue("stamp"),
	}
	if in.Stamp != "" {
		if _, ok := stampDesign(in.Stamp); !ok {
			flash(w, r, "Unknown stamp design.")
			return
		}
	}
	// The SVG upload is optional when a built-in stamp design is chosen.
	var svg []byte
	if f, _, err := r.FormFile("badge"); err == nil {
		defer f.Close()
		svg, err = io.ReadAll(io.LimitReader(f, maxSVGBytes+1))
		if err != nil {
			flash(w, r, "Could not read badge file.")
			return
		}
		if err := ValidateSVG(svg); err != nil {
			flash(w, r, "Badge rejected: "+err.Error())
			return
		}
	} else if in.Stamp == "" {
		flash(w, r, "Choose a stamp design or upload an SVG badge.")
		return
	}
	ev, err := a.store.CreateEvent(in, svg)
	if err != nil {
		flash(w, r, "Could not create event: "+err.Error())
		return
	}
	flash(w, r, "Created event "+ev.Name+".")
}

func (a *App) handleDeleteEvent(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if err := a.store.DeleteEvent(id); err != nil {
		a.serverError(w, err)
		return
	}
	flash(w, r, "Event deleted (its badges were removed from passports).")
}

// ---- scanning ----

func (a *App) handleScanPage(w http.ResponseWriter, r *http.Request) {
	events, err := a.store.ListEvents()
	if err != nil {
		a.serverError(w, err)
		return
	}
	data := map[string]any{"Events": events}
	if idStr := r.URL.Query().Get("event"); idStr != "" {
		id, _ := strconv.ParseInt(idStr, 10, 64)
		ev, err := a.store.EventByID(id)
		if err != nil {
			http.Redirect(w, r, "/admin/scan", http.StatusSeeOther)
			return
		}
		data["Event"] = ev
	}
	a.render(w, r, "scan", data)
}

// Current QR codes hold just the token; older printed cards hold a /p/{token}
// URL, which is still accepted so those cards keep working at the scanner.
var tokenRe = regexp.MustCompile(`(?i)(?:^|/p/)([0-9a-f]{32})(?:$|[/?#])`)

// parseToken accepts either a bare token or a full passport URL.
func parseToken(code string) (string, bool) {
	m := tokenRe.FindStringSubmatch(strings.TrimSpace(code))
	if m == nil {
		return "", false
	}
	return strings.ToLower(m[1]), true
}

type scanRequest struct {
	EventID int64  `json:"event_id"`
	Code    string `json:"code"`
}

type scanResponse struct {
	Status  string `json:"status"` // awarded | already | unknown | bad_event | bad_request
	Name    string `json:"name,omitempty"`
	Badges  int    `json:"badges,omitempty"`
	Message string `json:"message"`
}

func (a *App) handleScanAPI(w http.ResponseWriter, r *http.Request) {
	var req scanRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, scanResponse{Status: "bad_request", Message: "Bad request."})
		return
	}
	ev, err := a.store.EventByID(req.EventID)
	if err != nil {
		writeJSON(w, http.StatusNotFound, scanResponse{Status: "bad_event", Message: "That event no longer exists."})
		return
	}
	tok, ok := parseToken(req.Code)
	if !ok {
		writeJSON(w, http.StatusNotFound, scanResponse{Status: "unknown", Message: "Not a passport QR code."})
		return
	}
	st, err := a.store.StudentByToken(tok)
	if errors.Is(err, ErrNotFound) {
		writeJSON(w, http.StatusNotFound, scanResponse{Status: "unknown", Message: "No passport found for this code."})
		return
	} else if err != nil {
		a.serverError(w, err)
		return
	}
	awarded, err := a.store.Award(st.ID, ev.ID)
	if err != nil {
		a.serverError(w, err)
		return
	}
	stamps, _ := a.store.Stamps(st.ID)
	resp := scanResponse{Name: st.Name, Badges: len(stamps)}
	if awarded {
		resp.Status, resp.Message = "awarded", "Badge awarded for "+ev.Name+"!"
	} else {
		resp.Status, resp.Message = "already", "Already has the "+ev.Name+" badge."
	}
	writeJSON(w, http.StatusOK, resp)
}
