package recipes

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hanzpo/neopoke/apps/agent/internal/db"
	"github.com/hanzpo/neopoke/apps/agent/internal/jev"
	"github.com/hanzpo/neopoke/apps/agent/internal/settings"
)

// seen is one request a fake server received.
type seen struct {
	Method, Host, Path, RawQuery string
	Header                       http.Header
	Body                         string
}

func (s seen) URL() string {
	if s.RawQuery == "" {
		return s.Path
	}
	return s.Path + "?" + s.RawQuery
}

// fakeServer records requests and answers them with handle.
type fakeServer struct {
	*httptest.Server
	mu     sync.Mutex
	reqs   []seen
	handle func(r seen) (status int, body string, header map[string]string)
}

func newFake(t *testing.T, handle func(r seen) (int, string, map[string]string)) *fakeServer {
	f := &fakeServer{handle: handle}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		host := r.Header.Get("X-Orig-Host")
		if host == "" {
			host = r.Host
		}
		s := seen{r.Method, host, r.URL.EscapedPath(), r.URL.RawQuery, r.Header.Clone(), string(b)}
		f.mu.Lock()
		f.reqs = append(f.reqs, s)
		h := f.handle
		f.mu.Unlock()
		status, body, header := h(s)
		for k, v := range header {
			w.Header().Set(k, v)
		}
		w.WriteHeader(status)
		io.WriteString(w, body)
	}))
	t.Cleanup(f.Close)
	return f
}

func (f *fakeServer) requests() []seen {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]seen(nil), f.reqs...)
}

func (f *fakeServer) reset() {
	f.mu.Lock()
	f.reqs = nil
	f.mu.Unlock()
}

// rewrite sends every request to target, keeping the original host in X-Orig-Host:
// the job boards' real URLs stay in the code and still reach the fake.
type rewrite struct{ target *url.URL }

func (r rewrite) RoundTrip(req *http.Request) (*http.Response, error) {
	out := req.Clone(req.Context())
	out.Header.Set("X-Orig-Host", req.URL.Host)
	out.URL.Scheme = r.target.Scheme
	out.URL.Host = r.target.Host
	out.Host = r.target.Host
	res, err := http.DefaultTransport.RoundTrip(out)
	if res != nil {
		res.Request = req
	}
	return res, err
}

type testEnv struct {
	*Env
	out, errs *bytes.Buffer
	settings  *settings.Store
	daemon    *fakeServer
	notices   func() []map[string]any
}

// newTestEnv is a state dir with an API token, an in-memory DB, and a fake daemon.
func newTestEnv(t *testing.T, daemon func(r seen) (int, string, map[string]string)) *testEnv {
	t.Helper()
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, ".api-token"), []byte("tok\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	d, err := db.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	st, err := settings.New(d)
	if err != nil {
		t.Fatal(err)
	}
	fd := newFake(t, func(r seen) (int, string, map[string]string) {
		if r.Path == "/notify" {
			return 200, `{"ok":true}`, nil
		}
		return daemon(r)
	})
	te := &testEnv{out: &bytes.Buffer{}, errs: &bytes.Buffer{}, settings: st, daemon: fd}
	te.Env = &Env{
		Home: home, DaemonURL: fd.URL, SidecarURL: "http://127.0.0.1:1", D2LLE: "1.97", D2LLP: "1.63",
		HTTP: &http.Client{}, Now: time.Now, Stdout: te.out, Stderr: te.errs, DB: d,
		Jev: &fakeJev{}, Decisions: jev.NewDecisionLog(filepath.Join(home, "decisions.jsonl")),
	}
	te.notices = func() []map[string]any {
		var out []map[string]any
		for _, r := range fd.requests() {
			if r.Path == "/notify" {
				var m map[string]any
				json.Unmarshal([]byte(r.Body), &m)
				out = append(out, m)
			}
		}
		return out
	}
	return te
}

func (te *testEnv) set(t *testing.T, key string, v any) {
	t.Helper()
	if _, err := te.settings.Set(key, v); err != nil {
		t.Fatal(err)
	}
}

func (te *testEnv) count(t *testing.T, q string, args ...any) int {
	t.Helper()
	var n int
	if err := te.DB.QueryRow(q, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func (te *testEnv) str(t *testing.T, q string, args ...any) string {
	t.Helper()
	var s sql.NullString
	if err := te.DB.QueryRow(q, args...).Scan(&s); err != nil {
		t.Fatal(err)
	}
	return s.String
}

// fakeJev answers with fn and records the states it saw.
type fakeJev struct {
	configured bool
	fn         func(state any, q jev.Questions) (*jev.Result, error)
	mu         sync.Mutex
	states     []string
}

func (f *fakeJev) Configured() bool { return f.configured }

func (f *fakeJev) Evaluate(_ context.Context, state any, q jev.Questions) (*jev.Result, error) {
	f.mu.Lock()
	f.states = append(f.states, jsonString(state))
	f.mu.Unlock()
	return f.fn(state, q)
}

func jsonString(v any) string { return string(marshal(v)) }

func outLines(s string) []string { return strings.Split(strings.TrimRight(s, "\n"), "\n") }

func writeFile(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// Tests fetch paged boards without the production pause between pages.
func init() { PageGap = 0 }
