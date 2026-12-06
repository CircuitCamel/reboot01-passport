package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Reboot ID API: resolves Reboot logins to the student's internal Reboot id,
// first/last name and cohort. Used to fill in the passport's ID page.
// Docs: reboot-id-api.md. Off unless REBOOT_ID_API_KEY is set.

const (
	rebootIDDefaultURL = "https://orbit.yhk.yt/api/ext/reboot-id"
	rebootIDBatch      = 200 // API maximum per request
	rebootIDMaxWait    = 30 * time.Second
)

// RebootUser is one entry of the API's "users" list.
type RebootUser struct {
	Login     string     `json:"login"`
	ID        int64      `json:"id"`
	FirstName string     `json:"firstName"`
	LastName  string     `json:"lastName"`
	Cohort    flexString `json:"cohort"`
	// bioid (biometric-card id) is deliberately not decoded or stored.
}

// flexString accepts a JSON string or number ("cohort": "4" or 4).
type flexString string

func (f *flexString) UnmarshalJSON(b []byte) error {
	if string(b) == "null" {
		return nil
	}
	var s string
	if err := json.Unmarshal(b, &s); err == nil {
		*f = flexString(s)
		return nil
	}
	var n json.Number
	if err := json.Unmarshal(b, &n); err != nil {
		return err
	}
	*f = flexString(n.String())
	return nil
}

type RebootIDClient struct {
	url  string
	key  string
	http *http.Client
}

func newRebootIDClient(c Config) *RebootIDClient {
	if c.RebootIDKey == "" {
		return nil
	}
	return &RebootIDClient{url: c.RebootIDURL, key: c.RebootIDKey, http: &http.Client{Timeout: 15 * time.Second}}
}

// Lookup resolves logins in batches. The result is keyed by lower-cased login;
// logins the API doesn't know are simply absent.
func (c *RebootIDClient) Lookup(ctx context.Context, logins []string) (map[string]RebootUser, error) {
	out := map[string]RebootUser{}
	seen := map[string]bool{}
	var uniq []string
	for _, l := range logins {
		l = strings.ToLower(strings.TrimSpace(l))
		if l != "" && !seen[l] {
			seen[l] = true
			uniq = append(uniq, l)
		}
	}
	for start := 0; start < len(uniq); start += rebootIDBatch {
		end := min(start+rebootIDBatch, len(uniq))
		users, err := c.lookupBatch(ctx, uniq[start:end])
		if err != nil {
			return out, err
		}
		for _, u := range users {
			out[strings.ToLower(u.Login)] = u
		}
	}
	return out, nil
}

func (c *RebootIDClient) lookupBatch(ctx context.Context, logins []string) ([]RebootUser, error) {
	body, _ := json.Marshal(map[string][]string{"logins": logins})
	for attempt := 0; ; attempt++ {
		req, err := http.NewRequestWithContext(ctx, "POST", c.url, bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json")
		req.Header.Set("Authorization", "Bearer "+c.key)
		resp, err := c.http.Do(req)
		if err != nil {
			return nil, fmt.Errorf("reboot id: %w", err)
		}
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		resp.Body.Close()

		if resp.StatusCode == http.StatusTooManyRequests && attempt == 0 {
			wait := 5 * time.Second
			if s, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil && s >= 0 {
				wait = time.Duration(s) * time.Second
			}
			if wait > rebootIDMaxWait {
				return nil, fmt.Errorf("reboot id: rate limited for %s", wait)
			}
			select {
			case <-time.After(wait):
				continue
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		if resp.StatusCode != http.StatusOK {
			var e struct {
				Error string `json:"error"`
			}
			json.Unmarshal(data, &e)
			if e.Error == "" {
				e.Error = http.StatusText(resp.StatusCode)
			}
			return nil, fmt.Errorf("reboot id: HTTP %d: %s", resp.StatusCode, e.Error)
		}
		var r struct {
			Users []RebootUser `json:"users"`
		}
		if err := json.Unmarshal(data, &r); err != nil {
			return nil, fmt.Errorf("reboot id: bad response: %w", err)
		}
		return r.Users, nil
	}
}

// SyncResult summarises a Reboot ID sync.
type SyncResult struct {
	Updated, NotFound int
}

// syncRebootProfiles looks up the given students and stores their Reboot id,
// names and cohort. It is a no-op when the API isn't configured.
func (a *App) syncRebootProfiles(ctx context.Context, students []Student) (SyncResult, error) {
	var res SyncResult
	if a.reboot == nil || len(students) == 0 {
		return res, nil
	}
	logins := make([]string, len(students))
	for i, st := range students {
		logins[i] = st.StudentCode
	}
	found, err := a.reboot.Lookup(ctx, logins)
	for _, st := range students {
		u, ok := found[strings.ToLower(st.StudentCode)]
		if !ok {
			if err == nil {
				res.NotFound++
			}
			continue
		}
		if e := a.store.ApplyRebootProfile(st.ID, u.ID, titleName(u.FirstName), titleName(u.LastName), string(u.Cohort)); e != nil {
			return res, e
		}
		res.Updated++
	}
	return res, err
}

// syncRebootProfile refreshes one student in the background of a request
// (sign-in, admin add). Failures are logged, never shown as errors: the
// passport still works with the name it already has.
//
// It returns the student as stored afterwards and whether the API knew them.
// Students it couldn't fill in are retried by the background sync.
func (a *App) syncRebootProfile(st *Student) (*Student, bool, error) {
	if a.reboot == nil {
		return st, false, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	res, err := a.syncRebootProfiles(ctx, []Student{*st})
	if err != nil {
		log.Printf("reboot id lookup for %q: %v", st.StudentCode, err)
	}
	if fresh, e := a.store.StudentByID(st.ID); e == nil {
		st = fresh
	}
	return st, res.Updated > 0, err
}
