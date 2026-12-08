package server

import (
	"context"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/CircuitCamel/reboot01-passport/internal/store"
)

// Students' first/last name, Reboot id and cohort come from the Reboot ID API:
// fetched when an account is created, on every sign-in, with the dashboard's
// "Sync with Reboot ID" button, and in the background for anyone still
// missing them.

type syncResult struct {
	Updated  int    `json:"updated"`
	NotFound int    `json:"not_found"`
	Error    string `json:"error,omitempty"`
	Message  string `json:"message,omitempty"`
}

func syncMessage(res syncResult, err error) string {
	if err != nil {
		return fmt.Sprintf("Reboot ID sync stopped after %d updated: %v", res.Updated, err)
	}
	return fmt.Sprintf("Reboot ID sync: %d updated, %d not found.", res.Updated, res.NotFound)
}

// syncRebootProfiles looks up the students and stores what the API knows,
// with names in title case. It does nothing when lookups are off.
func (s *Server) syncRebootProfiles(ctx context.Context, students []store.Student) (syncResult, error) {
	var res syncResult
	if s.reboot == nil || len(students) == 0 {
		return res, nil
	}
	logins := make([]string, len(students))
	for i, st := range students {
		logins[i] = st.StudentCode
	}
	found, err := s.reboot.Lookup(ctx, logins)
	for _, st := range students {
		u, ok := found[strings.ToLower(st.StudentCode)]
		if !ok {
			if err == nil {
				res.NotFound++
			}
			continue
		}
		if e := s.store.ApplyRebootProfile(st.ID, u.ID, store.TitleName(u.FirstName), store.TitleName(u.LastName), string(u.Cohort)); e != nil {
			return res, e
		}
		res.Updated++
	}
	return res, err
}

// syncRebootProfile looks up one student during a request (sign-in, admin
// add). It returns the student as stored afterwards and whether the API knew
// them. Failures are only logged: the background sync tries again later.
func (s *Server) syncRebootProfile(st *store.Student) (*store.Student, bool, error) {
	if s.reboot == nil {
		return st, false, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	res, err := s.syncRebootProfiles(ctx, []store.Student{*st})
	if err != nil {
		log.Printf("reboot id lookup for %q: %v", st.StudentCode, err)
	}
	if fresh, e := s.store.StudentByID(st.ID); e == nil {
		st = fresh
	}
	return st, res.Updated > 0, err
}

// SyncMissingRebootProfiles looks up every student who has no Reboot ID yet
// (run at startup and every few minutes).
func (s *Server) SyncMissingRebootProfiles() {
	if s.reboot == nil {
		return
	}
	students, err := s.store.ListStudents()
	if err != nil {
		log.Printf("reboot id sync: %v", err)
		return
	}
	var missing []store.Student
	for _, st := range students {
		if st.RebootID == 0 {
			missing = append(missing, st)
		}
	}
	if len(missing) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	res, err := s.syncRebootProfiles(ctx, missing)
	log.Printf("reboot id sync: %s", syncMessage(res, err))
}
