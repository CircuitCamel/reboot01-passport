package server

// The JSON API, under /api, beside the website. It uses the same database,
// sessions and rules as the website; API.md describes every endpoint.
//
//   - The council logs in with POST /api/admin/login and sends the token it
//     gets as "Authorization: Bearer <token>". The website's admin cookie
//     works too, and the token works on the website's admin URLs (such as
//     /admin/students/{id}/qr.png).
//   - Students sign in on the website (/login); /api/me then answers with
//     that session's cookie.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/CircuitCamel/reboot01-passport/internal/store"
)

func (s *Server) apiRoutes(mux *http.ServeMux) {
	// Public
	mux.HandleFunc("GET /api/health", s.apiHealth)
	mux.HandleFunc("GET /api/config", s.apiConfig)
	mux.HandleFunc("GET /api/stamps", s.apiStampDesigns)
	mux.HandleFunc("GET /api/stamps/{file}", s.apiStampPreview)
	mux.HandleFunc("GET /api/stamps/{key}/icon.svg", s.apiStampIcon)

	// The signed-in student
	mux.HandleFunc("GET /api/me", s.apiStudent(s.apiMe))
	mux.HandleFunc("GET /api/me/passport", s.apiStudent(s.apiMyPassport))
	mux.HandleFunc("GET /api/me/passports", s.apiStudent(s.apiMyPassports))
	mux.HandleFunc("GET /api/me/passports/{id}", s.apiStudent(s.apiMyPassportByID))

	// Council
	mux.HandleFunc("POST /api/admin/login", s.apiLogin)
	mux.HandleFunc("POST /api/admin/logout", s.apiLogout)
	mux.HandleFunc("GET /api/admin/session", s.apiAdmin(s.apiSession))
	mux.HandleFunc("GET /api/admin/overview", s.apiAdmin(s.apiOverview))
	mux.HandleFunc("GET /api/admin/students", s.apiAdmin(s.apiListStudents))
	mux.HandleFunc("POST /api/admin/students", s.apiAdmin(s.apiCreateStudent))
	mux.HandleFunc("POST /api/admin/students/import", s.apiAdmin(s.apiImportStudents))
	mux.HandleFunc("POST /api/admin/students/sync", s.apiAdmin(s.apiSyncReboot))
	mux.HandleFunc("GET /api/admin/students/{id}", s.apiAdmin(s.apiGetStudent))
	mux.HandleFunc("DELETE /api/admin/students/{id}", s.apiAdmin(s.apiDeleteStudent))
	mux.HandleFunc("GET /api/admin/events", s.apiAdmin(s.apiListEvents))
	mux.HandleFunc("POST /api/admin/events", s.apiAdmin(s.apiCreateEvent))
	mux.HandleFunc("GET /api/admin/events/{id}", s.apiAdmin(s.apiGetEvent))
	mux.HandleFunc("DELETE /api/admin/events/{id}", s.apiAdmin(s.apiDeleteEvent))
	mux.HandleFunc("GET /api/admin/editions", s.apiAdmin(s.apiEditions))
	mux.HandleFunc("POST /api/admin/editions", s.apiAdmin(s.apiIssuePassports))
	mux.HandleFunc("PATCH /api/admin/editions/current", s.apiAdmin(s.apiSetExpiry))
	mux.HandleFunc("POST /api/admin/scan", s.apiAdmin(s.handleScanAPI))

	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusNotFound, "not_found", "No such endpoint.")
	})
}

// ---- helpers ----

// apiError is every API error: a stable code for programs and a message
// for people.
type apiError struct {
	Error   string `json:"error"`
	Message string `json:"message"`
}

func writeError(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, apiError{Error: code, Message: msg})
}

func apiServerError(w http.ResponseWriter, err error) {
	log.Printf("api error: %v", err)
	writeError(w, http.StatusInternalServerError, "server_error", "Something went wrong.")
}

// storeError reports an error from the store: refused input is the
// client's fault (400), anything else is ours (500).
func storeError(w http.ResponseWriter, err error) {
	var bad *store.InvalidError
	switch {
	case errors.As(err, &bad):
		writeError(w, http.StatusBadRequest, "invalid", upperFirst(bad.Error())+".")
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", "Not found.")
	default:
		apiServerError(w, err)
	}
}

func upperFirst(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

const maxJSONBytes = 64 << 10

// decodeJSON reads a JSON request body into v. It answers the request
// itself and returns false when the body is missing or malformed.
func decodeJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	return decodeJSONLimit(w, r, v, maxJSONBytes)
}

func decodeJSONLimit(w http.ResponseWriter, r *http.Request, v any, limit int64) bool {
	if !isJSON(r) {
		writeError(w, http.StatusUnsupportedMediaType, "unsupported_media_type", "Send JSON (Content-Type: application/json).")
		return false
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		msg := "The request body is not valid JSON."
		if err != io.EOF {
			msg = "The request body is not valid: " + err.Error() + "."
		}
		writeError(w, http.StatusBadRequest, "bad_request", msg)
		return false
	}
	return true
}

func isJSON(r *http.Request) bool {
	mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	return mt == "application/json"
}

func apiPathID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusNotFound, "not_found", "Not found.")
		return 0, false
	}
	return id, true
}

// originOf is the scheme://host[:port] of a URL ("" if it has none).
func originOf(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return ""
	}
	return u.Scheme + "://" + u.Host
}

// cors lets CORS_ORIGINS call /api with cookies. It answers preflight
// requests itself and then reports true.
func (s *Server) cors(w http.ResponseWriter, r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" || !s.origins[origin] {
		return false
	}
	h := w.Header()
	h.Add("Vary", "Origin")
	h.Set("Access-Control-Allow-Origin", origin)
	h.Set("Access-Control-Allow-Credentials", "true")
	if r.Method != http.MethodOptions || r.Header.Get("Access-Control-Request-Method") == "" {
		return false
	}
	h.Set("Access-Control-Allow-Methods", "GET, POST, PATCH, DELETE")
	h.Set("Access-Control-Allow-Headers", "Authorization, Content-Type")
	h.Set("Access-Control-Max-Age", "600")
	w.WriteHeader(http.StatusNoContent)
	return true
}

// ---- JSON shapes (dates YYYY-MM-DD, times RFC 3339; tokens never sent) ----

type studentJSON struct {
	ID         int64     `json:"id"`
	Name       string    `json:"name"`      // display name, title case
	FullName   string    `json:"full_name"` // as entered or from reboot01
	GivenName  string    `json:"given_name"`
	FirstName  string    `json:"first_name"` // from the Reboot ID API ("" until looked up)
	LastName   string    `json:"last_name"`
	Login      string    `json:"login"` // reboot01 username
	Cohort     string    `json:"cohort"`
	RebootID   *int64    `json:"reboot_id"`   // null until looked up
	PassportNo string    `json:"passport_no"` // current passport, R01-000000
	Stamps     int       `json:"stamps"`      // in all their passports
	CreatedAt  time.Time `json:"created_at"`
	QRURL      string    `json:"qr_url"`
}

func toStudent(st *store.Student, qrURL string) studentJSON {
	out := studentJSON{
		ID: st.ID, Name: st.DisplayName(), FullName: st.Name, GivenName: st.GivenName(),
		FirstName: st.FirstName, LastName: st.LastName, Login: st.StudentCode, Cohort: st.Cohort,
		PassportNo: passportNumber(st.PassportNo), Stamps: st.StampCount, CreatedAt: st.CreatedAt.UTC(), QRURL: qrURL,
	}
	if st.RebootID > 0 {
		id := st.RebootID
		out.RebootID = &id
	}
	return out
}

func adminStudent(st *store.Student) studentJSON {
	return toStudent(st, fmt.Sprintf("/admin/students/%d/qr.png", st.ID))
}

type eventJSON struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	Date      string `json:"date"`
	Tagline   string `json:"tagline"`
	Venue     string `json:"venue"`
	Stamp     string `json:"stamp"` // built-in design key, "" for an uploaded SVG
	Attendees int    `json:"attendees"`
	BadgeURL  string `json:"badge_url"`
}

func toEvent(e *store.Event) eventJSON {
	return eventJSON{
		ID: e.ID, Name: e.Name, Date: e.EventDate, Tagline: e.Tagline, Venue: e.Venue,
		Stamp: e.Stamp, Attendees: e.AttendeeCount, BadgeURL: fmt.Sprintf("/badge/%d.svg", e.ID),
	}
}

// editionJSON is one year's passports (every student gets one per edition).
type editionJSON struct {
	ID        int64  `json:"id"`
	Year      int    `json:"year"`
	IssuedOn  string `json:"issued_on"`
	ExpiresOn string `json:"expires_on"`
	Current   bool   `json:"current"`
	Passports int    `json:"passports"`
	Stamps    int    `json:"stamps"`
}

func toEdition(e *store.Edition) *editionJSON {
	return &editionJSON{
		ID: e.ID, Year: e.Year(), IssuedOn: e.IssuedOn, ExpiresOn: e.ExpiresOn,
		Current: e.Current, Passports: e.Passports, Stamps: e.Stamps,
	}
}

// passportJSON is one of a student's passports (the current one, or an
// earlier one on their shelf).
type passportJSON struct {
	ID         int64  `json:"id"`
	PassportNo string `json:"passport_no"`
	Year       int    `json:"year"`
	IssuedOn   string `json:"issued_on"`
	ExpiresOn  string `json:"expires_on"`
	Current    bool   `json:"current"`
	Stamps     int    `json:"stamps"`
	URL        string `json:"url"`
}

func toPassport(p *store.Passport) passportJSON {
	return passportJSON{
		ID: p.ID, PassportNo: passportNumber(p.No), Year: p.Year(), IssuedOn: p.IssuedAt.Format(isoDate),
		ExpiresOn: p.ExpiresOn, Current: p.Current, Stamps: p.StampCount,
		URL: fmt.Sprintf("/api/me/passports/%d", p.ID),
	}
}

// ---- public ----

func (s *Server) apiHealth(w http.ResponseWriter, r *http.Request) {
	if err := s.store.Ping(); err != nil {
		log.Printf("health: %v", err)
		writeError(w, http.StatusServiceUnavailable, "unavailable", "The database is not reachable.")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// apiConfig says which optional parts are on.
func (s *Server) apiConfig(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"signin":            s.cfg.giteaEnabled(),
		"signin_url":        "/login",
		"reboot_id_lookups": s.reboot != nil,
		"apple_wallet":      s.apple != nil,
		"google_wallet":     s.google != nil,
	})
}

// apiStampDesigns lists the built-in stamps, for creating events.
func (s *Server) apiStampDesigns(w http.ResponseWriter, r *http.Request) {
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

// apiStampPreview is a built-in stamp's artwork; ?date=DD.MM.YYYY sets the
// date printed on it (today by default).
func (s *Server) apiStampPreview(w http.ResponseWriter, r *http.Request) {
	key, ok := strings.CutSuffix(r.PathValue("file"), ".svg")
	if _, known := stampDesign(key); !ok || !known {
		writeError(w, http.StatusNotFound, "not_found", "No such stamp design.")
		return
	}
	date := r.URL.Query().Get("date")
	if date == "" {
		date = s.now().Format("02.01.2006")
	}
	svg, err := s.renderStamp(key, date)
	if err != nil {
		apiServerError(w, err)
		return
	}
	writeSVG(w, []byte(svg))
}

func (s *Server) apiStampIcon(w http.ResponseWriter, r *http.Request) {
	key := r.PathValue("key")
	if _, ok := stampDesign(key); !ok {
		writeError(w, http.StatusNotFound, "not_found", "No such stamp design.")
		return
	}
	svg, err := s.renderStampIcon(key)
	if err != nil {
		apiServerError(w, err)
		return
	}
	writeSVG(w, []byte(svg))
}

func writeSVG(w http.ResponseWriter, svg []byte) {
	h := w.Header()
	h.Set("Content-Type", "image/svg+xml")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; img-src data:; sandbox")
	h.Set("Cache-Control", "public, max-age=3600")
	w.Write(svg)
}

// ---- the signed-in student ----

type studentHandler func(w http.ResponseWriter, r *http.Request, st *store.Student)

// apiStudent loads the student signed in on the website, or answers 401.
func (s *Server) apiStudent(next studentHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		st, err := s.currentStudent(r)
		if err != nil {
			apiServerError(w, err)
			return
		}
		if st == nil {
			writeError(w, http.StatusUnauthorized, "signed_out", "Sign in with reboot01 first (/login).")
			return
		}
		next(w, r, st)
	}
}

func (s *Server) apiMe(w http.ResponseWriter, r *http.Request, st *store.Student) {
	writeJSON(w, http.StatusOK, toStudent(st, "/jawaz/qr.png"))
}

// passportResponse is one passport, laid out page by page exactly as the
// website shows it, with the student's shelf of earlier passports.
type passportResponse struct {
	Passport passportJSON `json:"passport"`
	PassportView
	Shelf  []passportJSON `json:"shelf"` // earlier passports, newest first
	QRURL  string         `json:"qr_url,omitempty"`
	Wallet walletLinks    `json:"wallet"`
}

// walletLinks are set only for the current passport, and only for wallets
// that are configured.
type walletLinks struct {
	Apple  string `json:"apple,omitempty"`
	Google string `json:"google,omitempty"`
}

func (s *Server) apiMyPassport(w http.ResponseWriter, r *http.Request, st *store.Student) {
	p, err := s.store.CurrentPassport(st.ID)
	if err != nil {
		apiServerError(w, err)
		return
	}
	s.writePassportJSON(w, st, p)
}

func (s *Server) apiMyPassports(w http.ResponseWriter, r *http.Request, st *store.Student) {
	all, err := s.store.StudentPassports(st.ID)
	if err != nil {
		apiServerError(w, err)
		return
	}
	out := make([]passportJSON, len(all))
	for i := range all {
		out[i] = toPassport(&all[i])
	}
	writeJSON(w, http.StatusOK, out)
}

// apiMyPassportByID is one of the student's passports (another student's
// passport is "not found").
func (s *Server) apiMyPassportByID(w http.ResponseWriter, r *http.Request, st *store.Student) {
	id, ok := apiPathID(w, r)
	if !ok {
		return
	}
	p, err := s.store.PassportByID(st.ID, id)
	if err != nil {
		storeError(w, err)
		return
	}
	s.writePassportJSON(w, st, p)
}

func (s *Server) writePassportJSON(w http.ResponseWriter, st *store.Student, p *store.Passport) {
	stamps, err := s.store.Stamps(p.ID)
	if err != nil {
		apiServerError(w, err)
		return
	}
	all, err := s.store.StudentPassports(st.ID)
	if err != nil {
		apiServerError(w, err)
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
		resp.QRURL = "/jawaz/qr.png"
		if s.apple != nil {
			resp.Wallet.Apple = "/jawaz/wallet.pkpass"
		}
		if s.google != nil {
			resp.Wallet.Google = "/jawaz/wallet/google"
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

// ---- council ----

func (s *Server) apiAdmin(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.isAdmin(r) {
			writeError(w, http.StatusUnauthorized, "unauthorized", "Log in as the council first.")
			return
		}
		next(w, r)
	}
}

type sessionResponse struct {
	Token     string    `json:"token,omitempty"`
	ExpiresAt time.Time `json:"expires_at"`
}

// apiLogin checks the council password and answers with a token for the
// Authorization header (also set as the website's admin cookie).
func (s *Server) apiLogin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Password string `json:"password"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if !s.checkAdminPassword(req.Password) {
		writeError(w, http.StatusUnauthorized, "wrong_password", "Wrong password.")
		return
	}
	token, exp := s.newAdminToken()
	s.setCookie(w, adminCookie, token, adminTTL, http.SameSiteStrictMode)
	writeJSON(w, http.StatusOK, sessionResponse{Token: token, ExpiresAt: exp.UTC()})
}

func (s *Server) apiLogout(w http.ResponseWriter, r *http.Request) {
	s.setCookie(w, adminCookie, "", -time.Second, http.SameSiteStrictMode)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) apiSession(w http.ResponseWriter, r *http.Request) {
	exp, _ := s.adminExpiry(r)
	writeJSON(w, http.StatusOK, sessionResponse{ExpiresAt: exp.UTC()})
}

func (s *Server) apiOverview(w http.ResponseWriter, r *http.Request) {
	events, err := s.store.ListEvents()
	if err != nil {
		apiServerError(w, err)
		return
	}
	students, err := s.store.ListStudents()
	if err != nil {
		apiServerError(w, err)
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

func (s *Server) apiListStudents(w http.ResponseWriter, r *http.Request) {
	students, err := s.store.ListStudents()
	if err != nil {
		apiServerError(w, err)
		return
	}
	out := make([]studentJSON, len(students))
	for i := range students {
		out[i] = adminStudent(&students[i])
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) apiGetStudent(w http.ResponseWriter, r *http.Request) {
	id, ok := apiPathID(w, r)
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

// rebootLookup says what the Reboot ID API knew about a new student:
// "found", "not_found", "failed" (retried later) or "off".
type rebootLookup struct {
	Result string `json:"result"`
	Error  string `json:"error,omitempty"`
}

func (s *Server) apiCreateStudent(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name   string `json:"name"`
		Login  string `json:"login"`
		Cohort string `json:"cohort"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	st, err := s.store.CreateStudent(req.Name, req.Login)
	if err == nil && strings.TrimSpace(req.Cohort) != "" {
		if err = s.store.SetStudentCohort(st.ID, req.Cohort); err == nil {
			st, err = s.store.StudentByID(st.ID)
		}
	}
	if errors.Is(err, store.ErrDuplicate) {
		writeError(w, http.StatusConflict, "duplicate", "A student with that login already exists.")
		return
	} else if err != nil {
		storeError(w, err)
		return
	}
	st, found, err := s.syncRebootProfile(st)
	lookup := rebootLookup{Result: "off"}
	switch {
	case s.reboot == nil:
	case err != nil:
		lookup = rebootLookup{Result: "failed", Error: err.Error()}
	case !found:
		lookup.Result = "not_found"
	default:
		lookup.Result = "found"
	}
	writeJSON(w, http.StatusCreated, map[string]any{"student": adminStudent(st), "reboot_id": lookup})
}

const maxCSVBytes = 4 << 20

// apiImportStudents adds students from CSV ("name,login[,cohort]"), sent
// as the body (text/csv), as JSON {"csv": "..."}, or as a multipart upload
// in the "csv" field.
func (s *Server) apiImportStudents(w http.ResponseWriter, r *http.Request) {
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
		if !decodeJSONLimit(w, r, &req, maxCSVBytes) {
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
	if errors.Is(err, errBadCSV) {
		writeError(w, http.StatusBadRequest, "bad_csv", fmt.Sprintf("Import stopped after %d added: %v.", res.Added, err))
		return
	} else if err != nil {
		apiServerError(w, err)
		return
	}
	out := map[string]any{"added": res.Added, "duplicates": res.Duplicates, "invalid": res.Invalid}
	if s.reboot != nil && len(res.Created) > 0 {
		ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
		defer cancel()
		sync, err := s.syncRebootProfiles(ctx, res.Created)
		if err != nil {
			sync.Error = err.Error()
		}
		out["reboot_id_sync"] = sync
	}
	writeJSON(w, http.StatusOK, out)
}

// apiSyncReboot refreshes every student's name, Reboot id and cohort.
func (s *Server) apiSyncReboot(w http.ResponseWriter, r *http.Request) {
	if s.reboot == nil {
		writeError(w, http.StatusConflict, "not_configured", "Reboot ID lookups aren't configured (set REBOOT_ID_API_KEY).")
		return
	}
	students, err := s.store.ListStudents()
	if err != nil {
		apiServerError(w, err)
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

func (s *Server) apiDeleteStudent(w http.ResponseWriter, r *http.Request) {
	id, ok := apiPathID(w, r)
	if !ok {
		return
	}
	if _, err := s.store.StudentByID(id); err != nil {
		storeError(w, err)
		return
	}
	if err := s.store.DeleteStudent(id); err != nil {
		apiServerError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ---- events ----

func (s *Server) apiListEvents(w http.ResponseWriter, r *http.Request) {
	events, err := s.store.ListEvents()
	if err != nil {
		apiServerError(w, err)
		return
	}
	out := make([]eventJSON, len(events))
	for i := range events {
		out[i] = toEvent(&events[i])
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) apiGetEvent(w http.ResponseWriter, r *http.Request) {
	id, ok := apiPathID(w, r)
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

// apiCreateEvent takes JSON, with an uploaded badge as the SVG text in
// badge_svg.
func (s *Server) apiCreateEvent(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name     string `json:"name"`
		Date     string `json:"date"`
		Tagline  string `json:"tagline"`
		Venue    string `json:"venue"`
		Stamp    string `json:"stamp"`
		BadgeSVG string `json:"badge_svg"`
	}
	if !decodeJSONLimit(w, r, &req, maxSVGBytes+(64<<10)) {
		return
	}
	if req.Stamp != "" {
		if _, ok := stampDesign(req.Stamp); !ok {
			writeError(w, http.StatusBadRequest, "invalid", "Unknown stamp design.")
			return
		}
	}
	var svg []byte
	if req.BadgeSVG != "" {
		svg = []byte(req.BadgeSVG)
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

func (s *Server) apiDeleteEvent(w http.ResponseWriter, r *http.Request) {
	id, ok := apiPathID(w, r)
	if !ok {
		return
	}
	if _, err := s.store.EventByID(id); err != nil {
		storeError(w, err)
		return
	}
	// Its stamps are removed from passports too.
	if err := s.store.DeleteEvent(id); err != nil {
		apiServerError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ---- yearly passports ----

// apiEditions is every year's passports, newest first, with when the
// current ones renew and the expiry new ones would get if issued now.
func (s *Server) apiEditions(w http.ResponseWriter, r *http.Request) {
	editions, err := s.store.ListEditions()
	if err != nil {
		apiServerError(w, err)
		return
	}
	out := make([]*editionJSON, len(editions))
	for i := range editions {
		out[i] = toEdition(&editions[i])
	}
	expiry, _ := time.Parse(isoDate, editions[0].ExpiresOn)
	writeJSON(w, http.StatusOK, map[string]any{
		"current":     out[0],
		"editions":    out,
		"renews_on":   expiry.AddDate(0, 0, 1).Format(isoDate),
		"next_expiry": store.EndOfYear(laterOf(s.now(), expiry).AddDate(1, 0, 0)),
	})
}

type expiryRequest struct {
	ExpiresOn string `json:"expires_on"`
}

// apiSetExpiry changes when the current passports expire. A date in the
// past issues new passports straight away ("renewed": true).
func (s *Server) apiSetExpiry(w http.ResponseWriter, r *http.Request) {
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
		apiServerError(w, err)
		return
	}
	cur, err := s.store.CurrentEdition()
	if err != nil {
		apiServerError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"current": toEdition(cur), "renewed": ed != nil})
}

// apiIssuePassports issues new passports to every student now.
func (s *Server) apiIssuePassports(w http.ResponseWriter, r *http.Request) {
	var req expiryRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	ed, err := s.store.IssuePassports(s.now().Format(isoDate), req.ExpiresOn)
	if err != nil {
		storeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"current": toEdition(ed)})
}
