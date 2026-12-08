package server

import (
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/CircuitCamel/reboot01-passport/internal/store"
)

func (s *Server) handleDashboard(w http.ResponseWriter, r *http.Request) {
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
	editions, err := s.store.ListEditions()
	if err != nil {
		serverError(w, err)
		return
	}
	stampsGiven := 0
	for _, e := range events {
		stampsGiven += e.AttendeeCount
	}
	cur := editions[0]
	expiry, _ := time.Parse(isoDate, cur.ExpiresOn)
	tone := r.URL.Query().Get("t")
	if tone != "warn" && tone != "err" {
		tone = "ok"
	}
	s.render(w, "admin", map[string]any{
		"Events":      events,
		"Students":    students,
		"StampsGiven": stampsGiven,
		"Today":       s.now().Format(isoDate),
		"Msg":         r.URL.Query().Get("msg"),
		"MsgTone":     tone,
		"Designs":     stampDesigns,
		"Edition":     cur,
		"Earlier":     editions[1:],
		"RenewsOn":    expiry.AddDate(0, 0, 1).Format(isoDate),
		// Issuing early: the new passports run to the end of the year after
		// the current ones expire.
		"NextExpiry": store.EndOfYear(laterOf(s.now(), expiry).AddDate(1, 0, 0)),
		"Reboot":     s.reboot != nil,
		// Keep the new-event form open when there are no events yet or the
		// last attempt to create one failed.
		"FormOpen": len(events) == 0 || (tone == "err" && r.URL.Query().Get("f") == "event"),
	})
}

// ---- students ----

func (s *Server) handleCreateStudent(w http.ResponseWriter, r *http.Request) {
	st, err := s.store.CreateStudent(r.FormValue("name"), r.FormValue("student_code"))
	if err == nil && strings.TrimSpace(r.FormValue("cohort")) != "" {
		err = s.store.SetStudentCohort(st.ID, r.FormValue("cohort"))
	}
	switch {
	case errors.Is(err, store.ErrDuplicate):
		flash(w, r, "err", "A student with that student ID already exists.")
	case err != nil:
		flash(w, r, "err", "Could not add student: "+err.Error())
	default:
		// Fetch first/last name, Reboot ID and cohort now and store them.
		st, found, err := s.syncRebootProfile(st)
		msg := "Added " + st.DisplayName() + "."
		switch {
		case s.reboot == nil:
		case err != nil:
			msg += " Reboot ID lookup failed (" + err.Error() + "); it will be retried automatically."
		case !found:
			msg += " Not found in Reboot ID, so their name stays as entered."
		default:
			msg += fmt.Sprintf(" Reboot ID %d", st.RebootID)
			if st.Cohort != "" {
				msg += ", cohort " + st.Cohort
			}
			msg += "."
		}
		flash(w, r, "ok", msg)
	}
}

// errBadCSV is an import that stopped because the CSV couldn't be read.
var errBadCSV = errors.New("CSV error")

// importResult summarises a CSV import.
type importResult struct {
	Added, Duplicates, Invalid int
	Created                    []store.Student
}

// importStudentsCSV reads "name,student_code" rows. A header row is skipped.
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
			return res, fmt.Errorf("%w: %v", errBadCSV, err)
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

func (s *Server) handleImportStudents(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseMultipartForm(4 << 20); err != nil && !errors.Is(err, http.ErrNotMultipart) {
		flash(w, r, "err", "Upload too large or invalid.")
		return
	}
	var rd io.Reader
	if f, _, err := r.FormFile("csv"); err == nil {
		defer f.Close()
		rd = f
	} else if txt := strings.TrimSpace(r.FormValue("csv_text")); txt != "" {
		rd = strings.NewReader(txt)
	} else {
		flash(w, r, "err", "Choose a CSV file or paste CSV text.")
		return
	}
	res, err := s.importStudentsCSV(rd)
	if err != nil {
		flash(w, r, "err", fmt.Sprintf("Import stopped after %d added: %v", res.Added, err))
		return
	}
	msg := fmt.Sprintf("Import done: %d added, %d already existed, %d invalid rows.", res.Added, res.Duplicates, res.Invalid)
	if s.reboot != nil && len(res.Created) > 0 {
		ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
		defer cancel()
		sync, err := s.syncRebootProfiles(ctx, res.Created)
		msg += " " + syncMessage(sync, err)
	}
	flash(w, r, "ok", msg)
}

// handleSyncReboot refreshes every student's name, Reboot id and cohort.
func (s *Server) handleSyncReboot(w http.ResponseWriter, r *http.Request) {
	if s.reboot == nil {
		flash(w, r, "warn", "Reboot ID lookups aren't configured (set REBOOT_ID_API_KEY).")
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
	if err != nil {
		flash(w, r, "err", syncMessage(res, err))
		return
	}
	flash(w, r, "ok", syncMessage(res, err))
}

func (s *Server) handleDeleteStudent(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if err := s.store.DeleteStudent(id); err != nil {
		serverError(w, err)
		return
	}
	flash(w, r, "ok", "Student deleted.")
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
	cw.Write([]string{"passport_no", "name", "student_code", "first_name", "last_name", "reboot_id", "cohort", "badges"})
	for _, st := range students {
		rid := ""
		if st.RebootID > 0 {
			rid = strconv.FormatInt(st.RebootID, 10)
		}
		cw.Write([]string{fmt.Sprintf("%05d", st.PassportNo), st.Name, st.StudentCode, st.FirstName, st.LastName, rid, st.Cohort, strconv.Itoa(st.StampCount)})
	}
	cw.Flush()
}

// handleStudentQR serves any student's QR code, for the printable cards.
func (s *Server) handleStudentQR(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	st, err := s.store.StudentByID(id)
	if errors.Is(err, store.ErrNotFound) {
		http.NotFound(w, r)
		return
	} else if err != nil {
		serverError(w, err)
		return
	}
	writeQR(w, st)
}

func (s *Server) handlePrint(w http.ResponseWriter, r *http.Request) {
	students, err := s.store.ListStudents()
	if err != nil {
		serverError(w, err)
		return
	}
	s.render(w, "print", map[string]any{"Students": students})
}

// ---- events ----

func (s *Server) handleCreateEvent(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxSVGBytes+(64<<10))
	if err := r.ParseMultipartForm(maxSVGBytes + (64 << 10)); err != nil {
		flashEventErr(w, r, "Upload too large or invalid (badge must be under 1 MB).")
		return
	}
	in := store.EventInput{
		Name:    r.FormValue("name"),
		Date:    r.FormValue("date"),
		Tagline: r.FormValue("tagline"),
		Venue:   r.FormValue("venue"),
		Stamp:   r.FormValue("stamp"),
	}
	if in.Stamp != "" {
		if _, ok := stampDesign(in.Stamp); !ok {
			flashEventErr(w, r, "Unknown stamp design.")
			return
		}
	}
	// The SVG upload is optional when a built-in stamp design is chosen.
	var svg []byte
	if f, _, err := r.FormFile("badge"); err == nil {
		defer f.Close()
		svg, err = io.ReadAll(io.LimitReader(f, maxSVGBytes+1))
		if err != nil {
			flashEventErr(w, r, "Could not read badge file.")
			return
		}
		if err := validateSVG(svg); err != nil {
			flashEventErr(w, r, "Badge rejected: "+err.Error())
			return
		}
	} else if in.Stamp == "" {
		flashEventErr(w, r, "Choose a stamp design or upload an SVG badge.")
		return
	}
	ev, err := s.store.CreateEvent(in, svg)
	if err != nil {
		flashEventErr(w, r, "Could not create event: "+err.Error())
		return
	}
	flash(w, r, "ok", "Created event "+ev.Name+".")
}

func (s *Server) handleDeleteEvent(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if err := s.store.DeleteEvent(id); err != nil {
		serverError(w, err)
		return
	}
	flash(w, r, "ok", "Event deleted (its badges were removed from passports).")
}

// ---- yearly passports ----

// handleSetExpiry changes when the current passports expire (and so when new
// ones are issued automatically: the day after).
func (s *Server) handleSetExpiry(w http.ResponseWriter, r *http.Request) {
	if err := s.store.SetCurrentExpiry(r.FormValue("expires_on")); err != nil {
		flash(w, r, "err", "Could not change the expiry date: "+err.Error())
		return
	}
	// Moving the date into the past renews straight away.
	if ed, err := s.store.RenewIfExpired(s.now()); err != nil {
		flash(w, r, "err", "Could not issue new passports: "+err.Error())
		return
	} else if ed != nil {
		flash(w, r, "ok", fmt.Sprintf("Those passports have expired, so new ones were issued to %s, valid until %s.", plural(ed.Passports, "student", "students"), dmy(ed.ExpiresOn)))
		return
	}
	flash(w, r, "ok", "Current passports now expire on "+dmy(r.FormValue("expires_on"))+".")
}

// handleIssuePassports issues new passports to every student now, instead of
// waiting for the current ones to expire.
func (s *Server) handleIssuePassports(w http.ResponseWriter, r *http.Request) {
	ed, err := s.store.IssuePassports(s.now().Format(isoDate), r.FormValue("expires_on"))
	if err != nil {
		flash(w, r, "err", "Could not issue new passports: "+err.Error())
		return
	}
	flash(w, r, "ok", fmt.Sprintf("Issued %s, valid until %s. The previous ones are on each student's shelf.", plural(ed.Passports, "new passport", "new passports"), dmy(ed.ExpiresOn)))
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

func laterOf(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}
