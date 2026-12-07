package main

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// flash redirects to the dashboard with a message; tone is "ok", "warn" or "err".
func flashTone(w http.ResponseWriter, r *http.Request, tone, msg string) {
	http.Redirect(w, r, "/admin?t="+tone+"&msg="+url.QueryEscape(msg), http.StatusSeeOther)
}

func flash(w http.ResponseWriter, r *http.Request, msg string)    { flashTone(w, r, "ok", msg) }
func flashErr(w http.ResponseWriter, r *http.Request, msg string) { flashTone(w, r, "err", msg) }

// flashEventErr is an error from the new-event form, which stays open.
func flashEventErr(w http.ResponseWriter, r *http.Request, msg string) {
	http.Redirect(w, r, "/admin?t=err&f=event&msg="+url.QueryEscape(msg), http.StatusSeeOther)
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
	editions, err := a.store.ListEditions()
	if err != nil {
		a.serverError(w, err)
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
	a.render(w, r, "admin", map[string]any{
		"Events":      events,
		"Students":    students,
		"StampsGiven": stampsGiven,
		"Today":       time.Now().Format("2006-01-02"),
		"Msg":         r.URL.Query().Get("msg"),
		"MsgTone":     tone,
		"Designs":     stampDesigns,
		"Edition":     cur,
		"Earlier":     editions[1:],
		"RenewsOn":    expiry.AddDate(0, 0, 1).Format(isoDate),
		// Issuing early: the new passports run to the end of the year after
		// the current ones expire.
		"NextExpiry": endOfYear(laterOf(a.now(), expiry).AddDate(1, 0, 0)),
		"Reboot":     a.reboot != nil,
		// Keep the new-event form open when there are no events yet or the
		// last attempt to create one failed.
		"FormOpen": len(events) == 0 || (tone == "err" && r.URL.Query().Get("f") == "event"),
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
		flashErr(w, r, "A student with that student ID already exists.")
	case err != nil:
		flashErr(w, r, "Could not add student: "+err.Error())
	default:
		// Fetch first/last name, Reboot ID and cohort now and store them.
		st, found, err := a.syncRebootProfile(st)
		msg := "Added " + st.DisplayName() + "."
		switch {
		case a.reboot == nil:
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
		flash(w, r, msg)
	}
}

// ImportResult summarises a CSV import.
type ImportResult struct {
	Added, Duplicates, Invalid int
	Created                    []Student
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
			res.Created = append(res.Created, *st)
		}
	}
	return res, nil
}

func (a *App) handleImportStudents(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseMultipartForm(4 << 20); err != nil && !errors.Is(err, http.ErrNotMultipart) {
		flashErr(w, r, "Upload too large or invalid.")
		return
	}
	var rd io.Reader
	if f, _, err := r.FormFile("csv"); err == nil {
		defer f.Close()
		rd = f
	} else if txt := strings.TrimSpace(r.FormValue("csv_text")); txt != "" {
		rd = strings.NewReader(txt)
	} else {
		flashErr(w, r, "Choose a CSV file or paste CSV text.")
		return
	}
	res, err := a.importStudentsCSV(rd)
	if err != nil {
		flashErr(w, r, fmt.Sprintf("Import stopped after %d added: %v", res.Added, err))
		return
	}
	msg := fmt.Sprintf("Import done: %d added, %d already existed, %d invalid rows.", res.Added, res.Duplicates, res.Invalid)
	if a.reboot != nil && len(res.Created) > 0 {
		ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
		defer cancel()
		sync, err := a.syncRebootProfiles(ctx, res.Created)
		msg += " " + syncMessage(sync, err)
	}
	flash(w, r, msg)
}

// handleSyncReboot refreshes every student's name, Reboot id and cohort.
func (a *App) handleSyncReboot(w http.ResponseWriter, r *http.Request) {
	if a.reboot == nil {
		flashTone(w, r, "warn", "Reboot ID lookups aren't configured (set REBOOT_ID_API_KEY).")
		return
	}
	students, err := a.store.ListStudents()
	if err != nil {
		a.serverError(w, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	res, err := a.syncRebootProfiles(ctx, students)
	if err != nil {
		flashErr(w, r, syncMessage(res, err))
		return
	}
	flash(w, r, syncMessage(res, err))
}

func syncMessage(res SyncResult, err error) string {
	if err != nil {
		return fmt.Sprintf("Reboot ID sync stopped after %d updated: %v", res.Updated, err)
	}
	return fmt.Sprintf("Reboot ID sync: %d updated, %d not found.", res.Updated, res.NotFound)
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
	cw.Write([]string{"passport_no", "name", "student_code", "first_name", "last_name", "reboot_id", "cohort", "badges"})
	for _, s := range students {
		rid := ""
		if s.RebootID > 0 {
			rid = strconv.FormatInt(s.RebootID, 10)
		}
		cw.Write([]string{fmt.Sprintf("%05d", s.PassportNo), s.Name, s.StudentCode, s.FirstName, s.LastName, rid, s.Cohort, strconv.Itoa(s.BadgeCount)})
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
		flashEventErr(w, r, "Upload too large or invalid (badge must be under 1 MB).")
		return
	}
	in := EventInput{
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
		if err := ValidateSVG(svg); err != nil {
			flashEventErr(w, r, "Badge rejected: "+err.Error())
			return
		}
	} else if in.Stamp == "" {
		flashEventErr(w, r, "Choose a stamp design or upload an SVG badge.")
		return
	}
	ev, err := a.store.CreateEvent(in, svg)
	if err != nil {
		flashEventErr(w, r, "Could not create event: "+err.Error())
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
	// Today's events first (the ones council members are most likely scanning for).
	today := time.Now().Format("2006-01-02")
	sort.SliceStable(events, func(i, j int) bool { return events[i].EventDate == today && events[j].EventDate != today })
	data := map[string]any{"Events": events, "Today": today}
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

var (
	errNotPassportCode = errors.New("not a passport code")
	passportNoRe       = regexp.MustCompile(`(?i)^(?:#|r01-)?0*([0-9]{1,9})$`)
	usernameRe         = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,49}$`)
)

// findScannedStudent resolves what the scanner read or an admin typed: a QR
// code (token or old passport URL), a passport number (#00042, 00042,
// R01-000042) or a reboot01 username.
func (a *App) findScannedStudent(code string) (*Student, error) {
	code = strings.TrimSpace(code)
	if tok, ok := parseToken(code); ok {
		return a.store.StudentByToken(tok)
	}
	if m := passportNoRe.FindStringSubmatch(code); m != nil {
		n, _ := strconv.ParseInt(m[1], 10, 64)
		st, err := a.store.StudentByPassportNo(n)
		if !errors.Is(err, ErrNotFound) || strings.HasPrefix(code, "#") || strings.HasPrefix(strings.ToUpper(code), "R01-") {
			return st, err
		}
		// all digits but no such passport: could still be a username
	}
	if usernameRe.MatchString(code) {
		return a.store.StudentByCode(code)
	}
	return nil, errNotPassportCode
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
	st, err := a.findScannedStudent(req.Code)
	if errors.Is(err, errNotPassportCode) {
		writeJSON(w, http.StatusNotFound, scanResponse{Status: "unknown", Message: "Not a passport QR code."})
		return
	} else if errors.Is(err, ErrNotFound) {
		writeJSON(w, http.StatusNotFound, scanResponse{Status: "unknown", Message: "No passport found for this code."})
		return
	} else if err != nil {
		a.serverError(w, err)
		return
	}
	awarded, err := a.store.Award(st.ID, ev.ID, a.adminName(r))
	if err != nil {
		a.serverError(w, err)
		return
	}
	stamps, _ := a.store.Stamps(st.ID)
	resp := scanResponse{Name: st.DisplayName(), Badges: len(stamps)}
	if awarded {
		resp.Status, resp.Message = "awarded", "Badge awarded for "+ev.Name+"!"
	} else {
		resp.Status, resp.Message = "already", "Already has the "+ev.Name+" badge."
	}
	writeJSON(w, http.StatusOK, resp)
}

// ---- yearly passports ----

// handleSetExpiry changes when the current passports expire (and so when new
// ones are issued automatically: the day after).
func (a *App) handleSetExpiry(w http.ResponseWriter, r *http.Request) {
	if err := a.store.SetCurrentExpiry(r.FormValue("expires_on")); err != nil {
		flashErr(w, r, "Could not change the expiry date: "+err.Error())
		return
	}
	// Moving the date into the past renews straight away.
	if ed, err := a.renewPassportsIfExpired(a.now()); err != nil {
		flashErr(w, r, "Could not issue new passports: "+err.Error())
		return
	} else if ed != nil {
		flash(w, r, fmt.Sprintf("Those passports have expired, so new ones were issued to %s, valid until %s.", plural(ed.Passports, "student", "students"), dmy(ed.ExpiresOn)))
		return
	}
	flash(w, r, "Current passports now expire on "+dmy(r.FormValue("expires_on"))+".")
}

// handleIssuePassports issues new passports to every student now, instead of
// waiting for the current ones to expire.
func (a *App) handleIssuePassports(w http.ResponseWriter, r *http.Request) {
	ed, err := a.store.IssuePassports(a.now().Format(isoDate), r.FormValue("expires_on"))
	if err != nil {
		flashErr(w, r, "Could not issue new passports: "+err.Error())
		return
	}
	flash(w, r, fmt.Sprintf("Issued %s, valid until %s. The previous ones are on each student's shelf.", plural(ed.Passports, "new passport", "new passports"), dmy(ed.ExpiresOn)))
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
