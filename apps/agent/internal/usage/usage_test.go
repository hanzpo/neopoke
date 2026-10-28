package usage

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
)

var ctx = context.Background()

func env(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

// board.test.ts "usage".
func TestKeepsAgentLimitsFetchesGoWithPiKey(t *testing.T) {
	home := t.TempDir()
	os.MkdirAll(filepath.Join(home, "pi"), 0o755)
	os.WriteFile(filepath.Join(home, "pi", "auth.json"), []byte(`{"opencode-go":{"type":"api_key","key":"k1"}}`), 0o600)
	var auth atomic.Value
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		auth.Store(r.Header.Get("authorization"))
		w.Write([]byte(`{"usage":{"rolling":{"status":"ok","percent":12,"resetsAt":"x"}}}`))
	}))
	defer srv.Close()
	mk := func() *Service {
		u := New(home)
		u.GoURL = srv.URL
		u.Getenv = env(map[string]string{"PI_CODING_AGENT_DIR": filepath.Join(home, "pi")})
		return u
	}
	u := mk()
	u.Report("claude", &Limits{Windows: map[string]Window{"five_hour": {UsedPercentage: 40, ResetsAt: 1, Minutes: 300}}})
	u.Report("codex", &Limits{Windows: map[string]Window{"primary": {UsedPercentage: 1, ResetsAt: 2, Minutes: 43200}}, At: "then"})
	snap := u.Snapshot(ctx)
	if c := snap.Agents["claude"]; c == nil || c.Windows["five_hour"].UsedPercentage != 40 || c.At == "" {
		t.Fatalf("%+v", c)
	}
	var rolling struct{ Percent float64 }
	json.Unmarshal(snap.Go.Rolling, &rolling)
	if rolling.Percent != 12 || auth.Load() != "Bearer k1" {
		t.Fatal(rolling, auth.Load())
	}
	out, _ := json.Marshal(snap)
	var back map[string]map[string]any
	json.Unmarshal(out, &back)
	if _, ok := back["claude"]["seven_day"]; ok || back["claude"]["five_hour"].(map[string]any)["window_minutes"] != 300.0 {
		t.Fatal("windows sit beside at", string(out))
	}
	if back["codex"]["at"] != "then" || back["codex"]["primary"].(map[string]any)["used_percentage"] != 1.0 {
		t.Fatal("codex", string(out))
	}
	if back["go"]["rolling"].(map[string]any)["status"] != "ok" {
		t.Fatal("go windows pass through", string(out))
	}
	if s := mk().Snapshot(ctx); s.Agents["claude"] == nil || s.Agents["claude"].Windows["five_hour"].UsedPercentage != 40 || s.Agents["codex"].At != "then" {
		t.Fatal("survives a restart")
	}
	// cached for a minute
	u.Snapshot(ctx)
	if hits.Load() != 2 {
		t.Fatal("hits", hits.Load())
	}
}

func TestNoKeyNoGo(t *testing.T) {
	u := New(t.TempDir())
	u.Getenv = env(map[string]string{"PI_CODING_AGENT_DIR": t.TempDir()})
	u.Report("claude", nil)
	u.Report("claude", &Limits{})
	s := u.Snapshot(ctx)
	if len(s.Agents) != 0 || s.Go != nil {
		t.Fatal(s)
	}
	if b, _ := json.Marshal(s); string(b) != `{"go":null}` {
		t.Fatal(string(b))
	}
}

func TestGoKeyEnvWins(t *testing.T) {
	if GoKey(env(map[string]string{"OPENCODE_API_KEY": "e", "PI_CODING_AGENT_DIR": "/nope"})) != "e" {
		t.Fatal("env")
	}
	if GoKey(env(map[string]string{"PI_CODING_AGENT_DIR": "/nope"})) != "" {
		t.Fatal("missing")
	}
}

func TestGoErrorKeepsCache(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(500) }))
	defer srv.Close()
	u := New(t.TempDir())
	u.GoURL = srv.URL
	u.Getenv = env(map[string]string{"OPENCODE_API_KEY": "k"})
	if u.Snapshot(ctx).Go != nil {
		t.Fatal("nothing cached yet")
	}
}
