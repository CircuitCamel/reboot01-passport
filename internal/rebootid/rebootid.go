// Package rebootid is a client for the Reboot ID API, which resolves reboot01
// logins to the student's internal Reboot id, first/last name and cohort.
// Docs: reboot-id-api.md.
package rebootid

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	DefaultURL = "https://orbit.yhk.yt/api/ext/reboot-id"
	batchSize  = 200 // API maximum per request
	maxWait    = 30 * time.Second
)

// User is one entry of the API's "users" list.
type User struct {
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

type Client struct {
	url  string
	key  string
	http *http.Client
}

// New returns a client for the API at url, or nil when key is empty
// (lookups are off).
func New(url, key string) *Client {
	if key == "" {
		return nil
	}
	return &Client{url: url, key: key, http: &http.Client{Timeout: 15 * time.Second}}
}

// Lookup resolves logins in batches. The result is keyed by lower-cased login;
// logins the API doesn't know are simply absent.
func (c *Client) Lookup(ctx context.Context, logins []string) (map[string]User, error) {
	out := map[string]User{}
	seen := map[string]bool{}
	var uniq []string
	for _, l := range logins {
		l = strings.ToLower(strings.TrimSpace(l))
		if l != "" && !seen[l] {
			seen[l] = true
			uniq = append(uniq, l)
		}
	}
	for start := 0; start < len(uniq); start += batchSize {
		end := min(start+batchSize, len(uniq))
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

func (c *Client) lookupBatch(ctx context.Context, logins []string) ([]User, error) {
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
			if wait > maxWait {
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
			Users []User `json:"users"`
		}
		if err := json.Unmarshal(data, &r); err != nil {
			return nil, fmt.Errorf("reboot id: bad response: %w", err)
		}
		return r.Users, nil
	}
}
