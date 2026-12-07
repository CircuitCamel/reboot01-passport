package rebootid

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// fakeRebootID serves the Reboot ID API from a fixed directory.
func fakeRebootID(t *testing.T, users map[string]User, calls *atomic.Int32, rateLimitFirst bool) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		if r.Method != "POST" || r.Header.Get("Authorization") != "Bearer test-key" {
			w.WriteHeader(http.StatusUnauthorized)
			json.NewEncoder(w).Encode(map[string]string{"error": "Missing or invalid API key."})
			return
		}
		if rateLimitFirst && n == 1 {
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusTooManyRequests)
			json.NewEncoder(w).Encode(map[string]string{"error": "Rate limited."})
			return
		}
		var req struct {
			Logins []string `json:"logins"`
		}
		json.NewDecoder(r.Body).Decode(&req)
		if len(req.Logins) > 200 {
			w.WriteHeader(http.StatusRequestEntityTooLarge)
			return
		}
		resp := map[string]any{"users": []User{}}
		var found []User
		var missing []string
		for _, l := range req.Logins {
			if u, ok := users[strings.ToLower(l)]; ok {
				u.Login = l // "as sent in the request"
				found = append(found, u)
			} else {
				missing = append(missing, l)
			}
		}
		resp["users"] = found
		if len(missing) > 0 {
			resp["notFound"] = missing
		}
		json.NewEncoder(w).Encode(resp)
	}))
	t.Cleanup(srv.Close)
	return srv
}

var rebootDirectory = map[string]User{
	"hadwan": {ID: 1785, FirstName: "Hussain", LastName: "Adwan", Cohort: "4"},
	"yhk":    {ID: 10346, FirstName: "Yousif", LastName: "Hamed", Cohort: "8"},
}

func TestRebootIDClient(t *testing.T) {
	var calls atomic.Int32
	srv := fakeRebootID(t, rebootDirectory, &calls, false)
	c := New(srv.URL, "test-key")

	got, err := c.Lookup(context.Background(), []string{"HADWAN", "yhk", "jmaki", "yhk", " "})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got["hadwan"].ID != 1785 || got["yhk"].LastName != "Hamed" || got["yhk"].Cohort != "8" {
		t.Fatalf("lookup: %+v", got)
	}
	if calls.Load() != 1 {
		t.Fatalf("expected 1 request for a small batch, got %d", calls.Load())
	}

	// More than 200 logins are split into batches of at most 200.
	calls.Store(0)
	many := make([]string, 450)
	for i := range many {
		many[i] = "user" + strings.Repeat("x", i%7) + string(rune('a'+i%26)) + string(rune('a'+i/26))
	}
	if _, err := c.Lookup(context.Background(), many); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 3 {
		t.Fatalf("450 logins should take 3 requests, took %d", calls.Load())
	}

	// A wrong key surfaces the API's error message.
	bad := New(srv.URL, "wrong")
	if _, err := bad.Lookup(context.Background(), []string{"yhk"}); err == nil || !strings.Contains(err.Error(), "Missing or invalid API key") {
		t.Fatalf("bad key: %v", err)
	}

	if New(DefaultURL, "") != nil {
		t.Fatal("no key should mean disabled")
	}
}

func TestRebootIDRetriesAfterRateLimit(t *testing.T) {
	var calls atomic.Int32
	srv := fakeRebootID(t, rebootDirectory, &calls, true)
	c := New(srv.URL, "test-key")
	got, err := c.Lookup(context.Background(), []string{"yhk"})
	if err != nil || got["yhk"].ID != 10346 || calls.Load() != 2 {
		t.Fatalf("after 429: %+v %v (calls %d)", got, err, calls.Load())
	}
}

func TestCohortAcceptsNumbers(t *testing.T) {
	var u User
	if err := json.Unmarshal([]byte(`{"login":"a","id":1,"cohort":7}`), &u); err != nil || u.Cohort != "7" {
		t.Fatalf("numeric cohort: %+v %v", u, err)
	}
	if err := json.Unmarshal([]byte(`{"login":"a","id":1,"bioid":55,"cohort":null}`), &u); err != nil {
		t.Fatal(err)
	}
}
