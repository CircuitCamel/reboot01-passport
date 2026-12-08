package server

import (
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/CircuitCamel/reboot01-passport/internal/store"
)

// handleOverview is the dashboard's numbers.
func (s *Server) handleOverview(w http.ResponseWriter, r *http.Request) {
	events, err := s.store.ListEvents()
	if err != nil {
		serverError(w, err)
		return
	}
	students, err := s.store.ListStudents()
	if err != nil {
		serverError(w, err)
		return
	}
	stampsGiven := 0
	for _, e := range events {
		stampsGiven += e.AttendeeCount
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"today":             s.now().Format(isoDate),
		"students":          len(students),
		"events":            len(events),
		"stamps_given":      stampsGiven,
		"reboot_id_lookups": s.reboot != nil,
	})
}

// ---- students ----

func (s *Server) handleListStudents(w http.ResponseWriter, r *http.Request) {
	students, err := s.store.ListStudents()
	if err != nil {
		serverError(w, err)
		return
	}
	out := make([]studentJSON, len(students))
	for i := range students {
		out[i] = adminStudent(&students[i])
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleGetStudent(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	st, err := s.store.StudentByID(id)
	if err != nil {
		storeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, adminStudent(st))
}

type createStudentRequest struct {
	Name   string `json:"name"`
	Login  string `json:"login"`
	Cohort string `json:"cohort"`
}

// rebootLookup says what the Reboot ID API knew about a new student:
// "found", "not_found", "failed" (retried later) or "off".
type rebootLookup struct {
	Result string `json:"result"`
	Error  string `json:"error,omitempty"`
}

func (s *Server) handleCreateStudent(w http.ResponseWriter, r *http.Request) {
	var req createStudentRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	st, err := s.store.CreateStudent(req.Name, req.Login)
	if err == nil && strings.TrimSpace(req.Cohort) != "" {
		err = s.store.SetStudentCohort(st.ID, req.Cohort)
	}
	if errors.Is(err, store.ErrDuplicate) {
		writeError(w, http.StatusConflict, "duplicate", "A student with that login already exists.")
		return
	} else if err != nil {
		storeError(w, err)
		return
	}
	// Fetch first/last name, Reboot ID and cohort now and store them.
	st, found, err := s.syncRebootProfile(st)
	msg := "Added " + st.DisplayName() + "."
	lookup := rebootLookup{Result: "off"}
	switch {
	case s.reboot == nil:
	case err != nil:
		lookup = rebootLookup{Result: "failed", Error: err.Error()}
		msg += " Reboot ID lookup failed (" + err.Error() + "); it will be retried automatically."
	case !found:
		lookup.Result = "not_found"
		msg += " Not found in Reboot ID, so their name stays as entered."
	default:
		lookup.Result = "found"
		msg += fmt.Sprintf(" Reboot ID %d", st.RebootID)
		if st.Cohort != "" {
			msg += ", cohort " + st.Cohort
		}
		msg += "."
	}
	writeJSON(w, http.StatusCreated, map[string]any{"student": adminStudent(st), "reboot_id": lookup, "message": msg})
}

var errBadCSV = errors.New("the CSV could not be read")

// importResult summarises a CSV import.
type importResult struct {
	Added      int             `json:"added"`
	Duplicates int             `json:"duplicates"`
	Invalid    int             `json:"invalid"`
	Sync       *syncResult     `json:"reboot_id_sync,omitempty"`
	Message    string          `json:"message"`
	Created    []store.Student `json:"-"`
}

// importStudentsCSV reads "name,login[,cohort]" rows. A header row is skipped.
func (s *Server) importStudentsCSV(rd io.Reader) (importResult, error) {
	var res importResult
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
			return res, errBadCSV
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
		st, err := s.store.CreateStudent(strings.TrimPrefix(rec[0], "\uFEFF"), rec[1])
		if err == nil && len(rec) > 2 && strings.TrimSpace(rec[2]) != "" {
			err = s.store.SetStudentCohort(st.ID, rec[2])
		}
		switch {
		case errors.Is(err, store.ErrDuplicate):
			res.Duplicates++
		case err != nil:
			return res, err
		default:
			res.Added++
			res.Created = append(res.Created, *st)
		}
	}
	return res, nil
}

const maxCSVBytes = 4 << 20

// handleImportStudents adds students from CSV, sent as the request body
// (text/csv), as JSON {"csv": "..."}, or as a multipart upload (field "csv").
func (s *Server) handleImportStudents(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxCSVBytes)
	var rd io.Reader
	mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	switch mt {
	case "text/csv", "text/plain":
		rd = r.Body
	case "application/json":
		var req struct {
			CSV string `json:"csv"`
		}
		if !decodeJSON(w, r, &req) {
			return
		}
		rd = strings.NewReader(req.CSV)
	case "multipart/form-data":
		f, _, err := r.FormFile("csv")
		if err != nil {
			writeError(w, http.StatusBadRequest, "bad_request", "Upload the CSV file in the \"csv\" field.")
			return
		}
		defer f.Close()
		rd = f
	default:
		writeError(w, http.StatusUnsupportedMediaType, "unsupported_media_type", "Send text/csv, JSON or a multipart upload.")
		return
	}
	res, err := s.importStudentsCSV(rd)
	if err != nil {
		if errors.Is(err, errBadCSV) {
			writeError(w, http.StatusBadRequest, "bad_csv", fmt.Sprintf("Import stopped after %d added: the CSV could not be read.", res.Added))
			return
		}
		serverError(w, err)
		return
	}
	res.Message = fmt.Sprintf("Import done: %d added, %d already existed, %d invalid rows.", res.Added, res.Duplicates, res.Invalid)
	if s.reboot != nil && len(res.Created) > 0 {
		ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
		defer cancel()
		sync, err := s.syncRebootProfiles(ctx, res.Created)
		if err != nil {
			sync.Error = err.Error()
		}
		res.Sync = &sync
		res.Message += " " + syncMessage(sync, err)
	}
	writeJSON(w, http.StatusOK, res)
}

// handleSyncReboot refreshes every student's name, Reboot id and cohort.
func (s *Server) handleSyncReboot(w http.ResponseWriter, r *http.Request) {
	if s.reboot == nil {
		writeError(w, http.StatusConflict, "not_configured", "Reboot ID lookups aren't configured (set REBOOT_ID_API_KEY).")
		return
	}
	students, err := s.store.ListStudents()
	if err != nil {
		serverError(w, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	res, err := s.syncRebootProfiles(ctx, students)
	res.Message = syncMessage(res, err)
	if err != nil {
		res.Error = err.Error()
		writeJSON(w, http.StatusBadGateway, res)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleDeleteStudent(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if _, err := s.store.StudentByID(id); err != nil {
		storeError(w, err)
		return
	}
	if err := s.store.DeleteStudent(id); err != nil {
		serverError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleExportStudents(w http.ResponseWriter, r *http.Request) {
	students, err := s.store.ListStudents()
	if err != nil {
		serverError(w, err)
		return
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="passports.csv"`)
	cw := csv.NewWriter(w)
	cw.Write([]string{"passport_no", "name", "login", "first_name", "last_name", "reboot_id", "cohort", "stamps"})
	for _, st := range students {
		rid := ""
		if st.RebootID > 0 {
			rid = strconv.FormatInt(st.RebootID, 10)
		}
		cw.Write([]string{passportNumber(st.PassportNo), st.Name, st.StudentCode, st.FirstName, st.LastName, rid, st.Cohort, strconv.Itoa(st.StampCount)})
	}
	cw.Flush()
}

// handleStudentQR serves any student's QR code, for printed cards.
func (s *Server) handleStudentQR(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	st, err := s.store.StudentByID(id)
	if err != nil {
		storeError(w, err)
		return
	}
	writeQR(w, st)
}

// ---- events ----

func (s *Server) handleListEvents(w http.ResponseWriter, r *http.Request) {
	events, err := s.store.ListEvents()
	if err != nil {
		serverError(w, err)
		return
	}
	out := make([]eventJSON, len(events))
	for i := range events {
		out[i] = toEvent(&events[i])
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleGetEvent(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	ev, err := s.store.EventByID(id)
	if err != nil {
		storeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, toEvent(ev))
}

type createEventRequest struct {
	Name     string `json:"name"`
	Date     string `json:"date"`
	Tagline  string `json:"tagline"`
	Venue    string `json:"venue"`
	Stamp    string `json:"stamp"`
	BadgeSVG string `json:"badge_svg"`
}

// handleCreateEvent takes JSON (an uploaded badge goes in badge_svg) or a
// multipart form with the same fields and the badge as a file ("badge").
func (s *Server) handleCreateEvent(w http.ResponseWriter, r *http.Request) {
	const limit = maxSVGBytes + (64 << 10)
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	var req createEventRequest
	var svg []byte
	if isJSON(r) {
		if !decodeJSONLimit(w, r, &req, limit) {
			return
		}
		if req.BadgeSVG != "" {
			svg = []byte(req.BadgeSVG)
		}
	} else {
		if err := r.ParseMultipartForm(limit); err != nil {
			writeError(w, http.StatusBadRequest, "bad_request", "Send JSON or a multipart form (the badge must be under 1 MB).")
			return
		}
		req = createEventRequest{
			Name: r.FormValue("name"), Date: r.FormValue("date"), Tagline: r.FormValue("tagline"),
			Venue: r.FormValue("venue"), Stamp: r.FormValue("stamp"),
		}
		if f, _, err := r.FormFile("badge"); err == nil {
			defer f.Close()
			if svg, err = io.ReadAll(io.LimitReader(f, maxSVGBytes+1)); err != nil {
				writeError(w, http.StatusBadRequest, "bad_request", "Could not read the badge file.")
				return
			}
		}
	}
	if req.Stamp != "" {
		if _, ok := stampDesign(req.Stamp); !ok {
			writeError(w, http.StatusBadRequest, "invalid", "Unknown stamp design.")
			return
		}
	}
	// The SVG upload is optional when a built-in stamp design is chosen.
	if svg != nil {
		if err := validateSVG(svg); err != nil {
			writeError(w, http.StatusBadRequest, "bad_badge", "Badge rejected: "+err.Error()+".")
			return
		}
	} else if req.Stamp == "" {
		writeError(w, http.StatusBadRequest, "invalid", "Choose a stamp design or upload an SVG badge.")
		return
	}
	ev, err := s.store.CreateEvent(store.EventInput{Name: req.Name, Date: req.Date, Tagline: req.Tagline, Venue: req.Venue, Stamp: req.Stamp}, svg)
	if err != nil {
		storeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, toEvent(ev))
}

func (s *Server) handleDeleteEvent(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if _, err := s.store.EventByID(id); err != nil {
		storeError(w, err)
		return
	}
	// Its stamps are removed from passports too.
	if err := s.store.DeleteEvent(id); err != nil {
		serverError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ---- yearly passports ----

// handleEditions is every year's passports, newest first, with when the
// current ones renew and the expiry the next ones would get if issued now.
func (s *Server) handleEditions(w http.ResponseWriter, r *http.Request) {
	editions, err := s.store.ListEditions()
	if err != nil {
		serverError(w, err)
		return
	}
	out := make([]*editionJSON, len(editions))
	for i := range editions {
		out[i] = toEdition(&editions[i])
	}
	cur := editions[0]
	expiry, _ := time.Parse(isoDate, cur.ExpiresOn)
	writeJSON(w, http.StatusOK, map[string]any{
		"current":   out[0],
		"editions":  out,
		"renews_on": expiry.AddDate(0, 0, 1).Format(isoDate),
		// Issuing early: the new passports run to the end of the year after
		// the current ones expire.
		"next_expiry": store.EndOfYear(laterOf(s.now(), expiry).AddDate(1, 0, 0)),
	})
}

type expiryRequest struct {
	ExpiresOn string `json:"expires_on"`
}

// handleSetExpiry changes when the current passports expire (and so when new
// ones are issued automatically: the day after). A date in the past renews
// straight away; "renewed" is then the new edition.
func (s *Server) handleSetExpiry(w http.ResponseWriter, r *http.Request) {
	var req expiryRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if err := s.store.SetCurrentExpiry(req.ExpiresOn); err != nil {
		storeError(w, err)
		return
	}
	ed, err := s.store.RenewIfExpired(s.now())
	if err != nil {
		serverError(w, err)
		return
	}
	msg := "Current passports now expire on " + dmy(req.ExpiresOn) + "."
	if ed != nil {
		msg = fmt.Sprintf("Those passports have expired, so new ones were issued to %s, valid until %s.", plural(ed.Passports, "student", "students"), dmy(ed.ExpiresOn))
	}
	cur, err := s.store.CurrentEdition()
	if err != nil {
		serverError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"current": toEdition(cur), "renewed": ed != nil, "message": msg})
}

// handleIssuePassports issues new passports to every student now, instead of
// waiting for the current ones to expire.
func (s *Server) handleIssuePassports(w http.ResponseWriter, r *http.Request) {
	var req expiryRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	ed, err := s.store.IssuePassports(s.now().Format(isoDate), req.ExpiresOn)
	if err != nil {
		storeError(w, err)
		return
	}
	msg := fmt.Sprintf("Issued %s, valid until %s. The previous ones are on each student's shelf.", plural(ed.Passports, "new passport", "new passports"), dmy(ed.ExpiresOn))
	writeJSON(w, http.StatusCreated, map[string]any{"current": toEdition(ed), "message": msg})
}

func laterOf(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}
