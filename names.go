package main

import (
	"context"
	"log"
	"strings"
	"time"
	"unicode"
)

// titleName writes a name in title case: "FATIMA AL-KHALIFA" and
// "fatima al-khalifa" both become "Fatima Al-Khalifa". Every letter that
// follows a non-letter (space, hyphen, apostrophe) starts a new word.
// Scripts without case, such as Arabic, are left as they are.
func titleName(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	var b strings.Builder
	prevLetter := false
	for _, r := range s {
		if unicode.IsLetter(r) {
			if prevLetter {
				b.WriteRune(unicode.ToLower(r))
			} else {
				b.WriteRune(unicode.ToUpper(r))
			}
			prevLetter = true
			continue
		}
		b.WriteRune(r)
		prevLetter = false
	}
	return b.String()
}

// DisplayName is the student's name as shown everywhere: first and last name
// from the Reboot ID API when known, else the full name, in title case.
func (st Student) DisplayName() string {
	if st.FirstName != "" || st.LastName != "" {
		return titleName(strings.TrimSpace(st.FirstName + " " + st.LastName))
	}
	return titleName(st.Name)
}

// GivenName is the first given name, for greetings ("Welcome back, Fatima!").
func (st Student) GivenName() string {
	if st.FirstName != "" {
		if f := strings.Fields(titleName(st.FirstName)); len(f) > 0 {
			return f[0]
		}
	}
	_, given := splitName(st.Name)
	if f := strings.Fields(given); len(f) > 0 {
		return titleName(f[0])
	}
	return titleName(st.Name)
}

// rebootSyncEvery is how often students still missing Reboot ID data are
// looked up again (for example after the API was down when they signed up).
const rebootSyncEvery = 15 * time.Minute

// keepRebootProfilesFilled runs syncMissingRebootProfiles at startup and then
// every rebootSyncEvery, so every account ends up with its Reboot ID data
// stored without anyone pressing "Sync with Reboot ID".
func (a *App) keepRebootProfilesFilled(stop <-chan struct{}) {
	if a.reboot == nil {
		return
	}
	a.syncMissingRebootProfiles()
	t := time.NewTicker(rebootSyncEvery)
	defer t.Stop()
	for {
		select {
		case <-t.C:
			a.syncMissingRebootProfiles()
		case <-stop:
			return
		}
	}
}

// syncMissingRebootProfiles looks up every student who has no Reboot ID yet.
func (a *App) syncMissingRebootProfiles() {
	if a.reboot == nil {
		return
	}
	students, err := a.store.ListStudents()
	if err != nil {
		log.Printf("reboot id startup sync: %v", err)
		return
	}
	var missing []Student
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
	res, err := a.syncRebootProfiles(ctx, missing)
	log.Printf("reboot id startup sync: %s", syncMessage(res, err))
}
