package google

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// secretsDir holds a client file and a token valid until expiry.
func secretsDir(t *testing.T, expiry time.Time) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "google-client.json"), []byte(`{"installed":{"client_id":"id","client_secret":"secret"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	tok := `{"refresh_token":"refresh","access_token":"access","expiry":` + strconv.FormatInt(expiry.UnixMilli(), 10) + `}`
	if err := os.WriteFile(filepath.Join(dir, "google-token.json"), []byte(tok), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestAPIRetries429WithBoundedExponentialBackoff(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls < 3 {
			w.WriteHeader(429)
			_, _ = io.WriteString(w, `{"error":{"message":"Too many concurrent requests for user"}}`)
			return
		}
		_, _ = io.WriteString(w, `{"ok":true}`)
	}))
	defer srv.Close()
	var delays []time.Duration
	auth := NewAuth(secretsDir(t, time.Now().Add(time.Hour)), Options{
		RetryBase:   100 * time.Millisecond,
		MaxAttempts: 4,
		Random:      func() float64 { return 0.5 },
		Sleep:       func(_ context.Context, d time.Duration) error { delays = append(delays, d); return nil },
		Client:      srv.Client(),
	})
	var out map[string]any
	if err := auth.API(context.Background(), "GET", srv.URL, nil, &out); err != nil {
		t.Fatal(err)
	}
	if out["ok"] != true || calls != 3 {
		t.Fatal(out, calls)
	}
	if len(delays) != 2 || delays[0] != 100*time.Millisecond || delays[1] != 200*time.Millisecond {
		t.Fatal(delays)
	}
}

func TestAPIStopsRetrying429AtTheBound(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.WriteHeader(429)
		_, _ = io.WriteString(w, `{"error":{"message":"still busy"}}`)
	}))
	defer srv.Close()
	auth := NewAuth(secretsDir(t, time.Now().Add(time.Hour)), Options{
		NoRetryDelay: true,
		MaxAttempts:  3,
		Sleep:        func(context.Context, time.Duration) error { return nil },
		Client:       srv.Client(),
	})
	err := auth.API(context.Background(), "GET", srv.URL, nil, nil)
	if err == nil || err.Error() != "google api 429: still busy" {
		t.Fatal(err)
	}
	var ae *AuthError
	if !errors.As(err, &ae) || ae.Status() != 502 {
		t.Fatal(err)
	}
	if calls != 3 {
		t.Fatal(calls)
	}
}

func TestAPIHonoursRetryAfterAndCaps(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		switch calls {
		case 1:
			w.Header().Set("Retry-After", "2")
			w.WriteHeader(429)
		case 2:
			w.Header().Set("Retry-After", "120")
			w.WriteHeader(429)
		case 3:
			w.Header().Set("Retry-After", "soon")
			w.WriteHeader(429)
		default:
			w.WriteHeader(204)
		}
	}))
	defer srv.Close()
	var delays []time.Duration
	auth := NewAuth(secretsDir(t, time.Now().Add(time.Hour)), Options{
		Random: func() float64 { return 0 },
		Sleep:  func(_ context.Context, d time.Duration) error { delays = append(delays, d); return nil },
		Client: srv.Client(),
	})
	out := map[string]any{"kept": true}
	if err := auth.API(context.Background(), "GET", srv.URL, nil, &out); err != nil {
		t.Fatal(err)
	}
	// 2s from the header, 120s capped to 30s, then jittered 500*4*0.75 for an unparseable header.
	want := []time.Duration{2 * time.Second, 30 * time.Second, 1500 * time.Millisecond}
	if len(delays) != 3 || delays[0] != want[0] || delays[1] != want[1] || delays[2] != want[2] {
		t.Fatal(delays)
	}
	if out["kept"] != true {
		t.Fatal("an empty success body should leave out alone")
	}
}

func TestAPIErrorFallsBackToStatusText(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(404)
		_, _ = io.WriteString(w, `{"error":"x"}`)
	}))
	defer srv.Close()
	auth := NewAuth(secretsDir(t, time.Now().Add(time.Hour)), Options{Client: srv.Client()})
	if err := auth.API(context.Background(), "GET", srv.URL, nil, nil); err == nil || err.Error() != "google api 404: Not Found" {
		t.Fatal(err)
	}
}

func TestAPISendsJSONBodyAndBearer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if r.Method != "PATCH" || r.Header.Get("authorization") != "Bearer access" || r.Header.Get("content-type") != "application/json" || string(b) != `{"a":"<&>"}` {
			t.Errorf("%s %v %s", r.Method, r.Header, b)
		}
		_, _ = io.WriteString(w, `{}`)
	}))
	defer srv.Close()
	auth := NewAuth(secretsDir(t, time.Now().Add(time.Hour)), Options{Client: srv.Client()})
	if err := auth.API(context.Background(), "PATCH", srv.URL, map[string]string{"a": "<&>"}, nil); err != nil {
		t.Fatal(err)
	}
}

func TestTokenNotConnected(t *testing.T) {
	auth := NewAuth(t.TempDir(), Options{})
	if auth.Configured() {
		t.Fatal("configured without files")
	}
	_, err := auth.Token(context.Background())
	var ae *AuthError
	if !errors.As(err, &ae) || ae.Status() != 503 || err.Error() != "google not connected: run the consent script and install the token file" {
		t.Fatal(err)
	}
	if s := auth.Scopes(); s == nil || len(s) != 0 {
		t.Fatal(s)
	}
}

func TestTokenRefreshesNearExpiryAndKeepsTheFile(t *testing.T) {
	var refreshes atomic.Int32
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		refreshes.Add(1)
		<-release
		_ = r.ParseForm()
		want := url.Values{"client_id": {"id"}, "client_secret": {"secret"}, "refresh_token": {"refresh"}, "grant_type": {"refresh_token"}}
		if r.PostForm.Encode() != want.Encode() || r.Header.Get("content-type") != "application/x-www-form-urlencoded" {
			t.Errorf("form %v", r.PostForm)
		}
		_, _ = io.WriteString(w, `{"access_token":"fresh","expires_in":1800}`)
	}))
	defer srv.Close()
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "google-client.json"), []byte(`{"web":{"client_id":"id","client_secret":"secret"}}`), 0o600)
	now := time.UnixMilli(1_000_000_000_000)
	// 30s left is inside the 60s margin. Extra keys and their order survive the rewrite.
	_ = os.WriteFile(filepath.Join(dir, "google-token.json"), []byte(`{"refresh_token":"refresh","access_token":"old","expiry":1000000030000,"scopes":["a","b"],"note":"<keep>"}`), 0o600)
	auth := NewAuth(dir, Options{Client: srv.Client(), TokenURL: srv.URL, Now: func() time.Time { return now }})

	var wg sync.WaitGroup
	tokens := make([]string, 4)
	for i := range tokens {
		wg.Add(1)
		go func() {
			defer wg.Done()
			tok, err := auth.Token(context.Background())
			if err != nil {
				t.Error(err)
			}
			tokens[i] = tok
		}()
	}
	time.Sleep(20 * time.Millisecond)
	close(release)
	wg.Wait()
	if refreshes.Load() != 1 {
		t.Fatalf("concurrent callers should share one refresh, saw %d", refreshes.Load())
	}
	for _, tok := range tokens {
		if tok != "fresh" {
			t.Fatal(tokens)
		}
	}
	got, _ := os.ReadFile(filepath.Join(dir, "google-token.json"))
	want := "{\n  \"refresh_token\": \"refresh\",\n  \"access_token\": \"fresh\",\n  \"expiry\": 1000001800000,\n  \"scopes\": [\n    \"a\",\n    \"b\"\n  ],\n  \"note\": \"<keep>\"\n}"
	if string(got) != want {
		t.Fatalf("%s", got)
	}
	// Now valid: no further refresh.
	if tok, _ := auth.Token(context.Background()); tok != "fresh" || refreshes.Load() != 1 {
		t.Fatal(tok, refreshes.Load())
	}
	if s := auth.Scopes(); len(s) != 2 {
		t.Fatal(s)
	}
}

func TestTokenRefreshAddsMissingFields(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"access_token":"fresh"}`)
	}))
	defer srv.Close()
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "google-client.json"), []byte(`{"client_id":"id","client_secret":"secret"}`), 0o600)
	_ = os.WriteFile(filepath.Join(dir, "google-token.json"), []byte(`{"refresh_token":"r"}`), 0o600)
	auth := NewAuth(dir, Options{Client: srv.Client(), TokenURL: srv.URL, Now: func() time.Time { return time.UnixMilli(5) }})
	if tok, err := auth.Token(context.Background()); err != nil || tok != "fresh" {
		t.Fatal(tok, err)
	}
	got, _ := os.ReadFile(filepath.Join(dir, "google-token.json"))
	if string(got) != "{\n  \"refresh_token\": \"r\",\n  \"access_token\": \"fresh\",\n  \"expiry\": 3600005\n}" {
		t.Fatalf("%s", got)
	}
}

func TestTokenRefreshFailure(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(400)
		_, _ = io.WriteString(w, `{"error":"invalid_grant","error_description":"Token has been expired or revoked."}`)
	}))
	defer srv.Close()
	auth := NewAuth(secretsDir(t, time.Now()), Options{Client: srv.Client(), TokenURL: srv.URL})
	_, err := auth.Token(context.Background())
	var ae *AuthError
	if !errors.As(err, &ae) || ae.Status() != 502 ||
		err.Error() != "google token refresh failed (400): Token has been expired or revoked.. Re-run the consent script if the grant was revoked." {
		t.Fatal(err)
	}
	// API surfaces the same error before any request.
	if err := auth.API(context.Background(), "GET", srv.URL, nil, nil); err == nil || err.Error() != ae.Error() {
		t.Fatal(err)
	}
}

func TestReadClientFile(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "c.json")
	_ = os.WriteFile(p, []byte(`{"installed":{"client_id":"a"}}`), 0o600)
	_, err := ReadClientFile(p)
	var ae *AuthError
	if !errors.As(err, &ae) || ae.Status() != 503 || err.Error() != "no client_id/client_secret in "+p {
		t.Fatal(err)
	}
	_ = os.WriteFile(p, []byte(`{"web":{"client_id":"a","client_secret":"b"}}`), 0o600)
	if c, err := ReadClientFile(p); err != nil || c != (ClientFile{"a", "b"}) {
		t.Fatal(c, err)
	}
	b, _ := json.Marshal(ClientFile{"a", "b"})
	if string(b) != `{"client_id":"a","client_secret":"b"}` {
		t.Fatal(string(b))
	}
}

func TestTokenRefreshKeepsAGrantInstalledMeanwhile(t *testing.T) {
	dir := t.TempDir()
	fresh := `{"refresh_token":"new","scopes":["a","b","c"]}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Consent installs a new grant while the old one is being refreshed.
		_ = os.WriteFile(filepath.Join(dir, "google-token.json"), []byte(fresh), 0o600)
		_, _ = io.WriteString(w, `{"access_token":"from-old"}`)
	}))
	defer srv.Close()
	_ = os.WriteFile(filepath.Join(dir, "google-client.json"), []byte(`{"client_id":"id","client_secret":"secret"}`), 0o600)
	_ = os.WriteFile(filepath.Join(dir, "google-token.json"), []byte(`{"refresh_token":"old"}`), 0o600)
	auth := NewAuth(dir, Options{Client: srv.Client(), TokenURL: srv.URL, Now: func() time.Time { return time.UnixMilli(5) }})
	if tok, err := auth.Token(context.Background()); err != nil || tok != "from-old" {
		t.Fatal(tok, err)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "google-token.json")); string(got) != fresh {
		t.Fatalf("the new grant was overwritten: %s", got)
	}
}
