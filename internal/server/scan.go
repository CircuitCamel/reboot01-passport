package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/CircuitCamel/reboot01-passport/internal/store"
)

// ---- scanning ----

func (s *Server) handleScanPage(w http.ResponseWriter, r *http.Request) {
	events, err := s.store.ListEvents()
	if err != nil {
		serverError(w, err)
		return
	}
	// Today's events first (the ones council members are most likely scanning for).
	today := s.now().Format(isoDate)
	sort.SliceStable(events, func(i, j int) bool { return events[i].EventDate == today && events[j].EventDate != today })
	data := map[string]any{"Events": events, "Today": today}
	if idStr := r.URL.Query().Get("event"); idStr != "" {
		id, _ := strconv.ParseInt(idStr, 10, 64)
		ev, err := s.store.EventByID(id)
		if err != nil {
			http.Redirect(w, r, "/admin/scan", http.StatusSeeOther)
			return
		}
		data["Event"] = ev
	}
	s.render(w, "scan", data)
}

var (
	errNotPassportCode = errors.New("not a passport code")
	passportNoRe       = regexp.MustCompile(`(?i)^(?:#|r01-)?0*([0-9]{1,9})$`)
	usernameRe         = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,49}$`)
)

// findScannedStudent resolves what the scanner read or an admin typed: a QR
// code (token or old passport URL), a passport number (#00042, 00042,
// R01-000042) or a reboot01 username.
func (s *Server) findScannedStudent(code string) (*store.Student, error) {
	code = strings.TrimSpace(code)
	if tok, ok := parseToken(code); ok {
		return s.store.StudentByToken(tok)
	}
	if m := passportNoRe.FindStringSubmatch(code); m != nil {
		n, _ := strconv.ParseInt(m[1], 10, 64)
		st, err := s.store.StudentByPassportNo(n)
		if !errors.Is(err, store.ErrNotFound) || strings.HasPrefix(code, "#") || strings.HasPrefix(strings.ToUpper(code), "R01-") {
			return st, err
		}
		// all digits but no such passport: could still be a username
	}
	if usernameRe.MatchString(code) {
		return s.store.StudentByCode(code)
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

func (s *Server) handleScanAPI(w http.ResponseWriter, r *http.Request) {
	var req scanRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, scanResponse{Status: "bad_request", Message: "Bad request."})
		return
	}
	ev, err := s.store.EventByID(req.EventID)
	if err != nil {
		writeJSON(w, http.StatusNotFound, scanResponse{Status: "bad_event", Message: "That event no longer exists."})
		return
	}
	st, err := s.findScannedStudent(req.Code)
	if errors.Is(err, errNotPassportCode) {
		writeJSON(w, http.StatusNotFound, scanResponse{Status: "unknown", Message: "Not a passport QR code."})
		return
	} else if errors.Is(err, store.ErrNotFound) {
		writeJSON(w, http.StatusNotFound, scanResponse{Status: "unknown", Message: "No passport found for this code."})
		return
	} else if err != nil {
		serverError(w, err)
		return
	}
	awarded, err := s.store.Award(st.ID, ev.ID, s.adminName(r))
	if err != nil {
		serverError(w, err)
		return
	}
	if st, err = s.store.StudentByID(st.ID); err != nil {
		serverError(w, err)
		return
	}
	resp := scanResponse{Name: st.DisplayName(), Badges: st.StampCount}
	if awarded {
		resp.Status, resp.Message = "awarded", "Badge awarded for "+ev.Name+"!"
	} else {
		resp.Status, resp.Message = "already", "Already has the "+ev.Name+" badge."
	}
	writeJSON(w, http.StatusOK, resp)
}
