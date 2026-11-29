package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/hanzpo/neopoke/apps/agent/internal/db"
	"github.com/hanzpo/neopoke/apps/agent/internal/google"
	"github.com/hanzpo/neopoke/apps/agent/internal/history"
	"github.com/hanzpo/neopoke/apps/agent/internal/memory"
	"github.com/hanzpo/neopoke/apps/agent/internal/scheduler"
	"github.com/hanzpo/neopoke/apps/agent/internal/settings"
	"github.com/hanzpo/neopoke/apps/agent/internal/sites"
	"github.com/hanzpo/neopoke/apps/agent/internal/tasks"
	"github.com/hanzpo/neopoke/apps/agent/internal/usage"
)

type apiFixture struct {
	c        client
	store    *tasks.Store
	runner   *fakeRunner
	audit    []map[string]any
	notified []string
	mu       sync.Mutex
}

func newAPI(t *testing.T) *apiFixture {
	d, err := db.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	f := &apiFixture{runner: &fakeRunner{}}
	f.store, _ = tasks.NewStore(d)
	st, _ := settings.New(d)
	ms, _ := memory.NewStore(d)
	hs, _ := history.NewStore(d)
	ss, _ := scheduler.NewStore(d)
	home := t.TempDir()
	auth := google.NewAuth(filepath.Join(home, "secrets"), google.Options{})
	srv := httptest.NewServer(NewAPI(APIDeps{
		Token: "tok",
		Audit: func(e map[string]any) { f.mu.Lock(); f.audit = append(f.audit, e); f.mu.Unlock() },
		Store: f.store, Runner: f.runner, Durable: &fakeDurable{}, Usage: usage.New(home),
		ChooseKind: func(context.Context, string, string) string { return tasks.Ephemeral },
		Memory:     memory.NewService(ms, memory.Options{}),
		History:    history.NewService(hs, nil, nil),
		Settings:   st,
		Scheduler:  scheduler.New(ss, f.store, f.runner, t.TempDir(), nil),
		Google:     auth, Gmail: google.NewGmail(auth), Calendar: google.NewCalendar(auth),
		Sites: sites.New(sites.Options{SecretsDir: filepath.Join(home, "secrets"), Settings: st, Sidecar: "http://127.0.0.1:1"}),
		Alert: func(string) {},
		Home:  home,
		Notify: func(room, text, source string) error {
			f.mu.Lock()
			f.notified = append(f.notified, room+"|"+text+"|"+source)
			f.mu.Unlock()
			return nil
		},
	}))
	t.Cleanup(srv.Close)
	f.c = client{t, srv.URL}
	return f
}

var bearer = map[string]string{"authorization": "Bearer tok", "x-neopoke-room": "!r"}

func TestAPIAuthHealthAndAudit(t *testing.T) {
	f := newAPI(t)
	if res, body := f.c.do("GET", "/health", nil, nil); res.StatusCode != 200 || string(body) != `{"ok":true}` {
		t.Fatal(string(body))
	}
	if res, _ := f.c.do("GET", "/tasks", map[string]string{"authorization": "Bearer nope"}, nil); res.StatusCode != 401 {
		t.Fatal("bad token accepted")
	}
	if res, _ := f.c.do("GET", "/tasks", nil, nil); res.StatusCode != 401 {
		t.Fatal("no token accepted")
	}
	f.c.do("POST", "/tasks", bearer, map[string]string{"roomId": "!r", "goal": "g"})
	if len(f.audit) != 1 || f.audit[0]["actor"] != "manager" || f.audit[0]["path"] != "/tasks" || f.audit[0]["room"] != "!r" {
		t.Fatal(f.audit)
	}
	if res, body := f.c.do("GET", "/nope", bearer, nil); res.StatusCode != 404 || string(body) != `{"error":"not found"}` {
		t.Fatal(string(body))
	}
}

func TestAPITasks(t *testing.T) {
	f := newAPI(t)
	if res, body := f.c.do("POST", "/tasks", bearer, map[string]string{"goal": "g"}); res.StatusCode != 400 || !strings.Contains(string(body), "roomId and goal required") {
		t.Fatal(string(body))
	}
	res, body := f.c.do("POST", "/tasks", bearer, map[string]string{"roomId": "!r", "goal": "find <it> & more", "context": "ctx"})
	if res.StatusCode != 201 || f.runner.pumped != 1 || strings.Contains(string(body), "hook_token") || !strings.Contains(string(body), `"goal":"find <it> & more"`) {
		t.Fatal(res.StatusCode, string(body))
	}
	res, body = f.c.do("POST", "/tasks", bearer, map[string]string{"roomId": "!r", "goal": "build", "kind": "durable", "host": "mac"})
	var durable map[string]any
	json.Unmarshal(body, &durable)
	if res.StatusCode != 201 || durable["host"] != "mac" || !strings.HasPrefix(fmt.Sprint(durable["attach"]), "rex do session.select") {
		t.Fatal(string(body))
	}
	_, body = f.c.do("GET", "/tasks?roomId=!r&active=1", bearer, nil)
	var list []map[string]any
	json.Unmarshal(body, &list)
	if len(list) != 2 {
		t.Fatal(string(body))
	}
	_, body = f.c.do("GET", "/tasks/1", bearer, nil)
	if !strings.Contains(string(body), `"events":[{`) || strings.Contains(string(body), `"attach"`) {
		t.Fatal(string(body))
	}
	if res, _ := f.c.do("GET", "/tasks/x", bearer, nil); res.StatusCode != 404 {
		t.Fatal("non-numeric id")
	}
	if res, _ := f.c.do("POST", "/tasks/1/message", bearer, map[string]string{}); res.StatusCode != 400 {
		t.Fatal("text required")
	}
	if _, body := f.c.do("POST", "/tasks/1/message", bearer, map[string]string{"text": "more"}); string(body) != `{"message":"steered"}` {
		t.Fatal(string(body))
	}
	if _, body := f.c.do("POST", "/tasks/2/stop", bearer, nil); string(body) != `{"message":"stopped"}` {
		t.Fatal("durable stop", string(body))
	}
	if _, body := f.c.do("GET", "/tasks/2/screen?pane=1", bearer, nil); string(body) != `{"screen":"screen"}` {
		t.Fatal(string(body))
	}
	if res, _ := f.c.do("POST", "/tasks/1/shell", bearer, map[string]string{"command": "ls"}); res.StatusCode != 404 {
		t.Fatal("shell on an ephemeral task", res.StatusCode)
	}
	if _, body := f.c.do("POST", "/tasks/2/keys", bearer, map[string]any{"keys": []string{"y", "enter"}, "pane": 1}); string(body) != `{"message":"keys 1 y enter"}` {
		t.Fatal("keys", string(body))
	}
	if res, _ := f.c.do("POST", "/tasks/2/keys", bearer, map[string]any{"keys": []string{}}); res.StatusCode != 400 {
		t.Fatal("keys required", res.StatusCode)
	}
	if res, body := f.c.do("POST", "/tasks/2/keys", bearer, map[string]any{"keys": []string{"bogus"}, "pane": 7}); res.StatusCode != 400 || !strings.Contains(string(body), "not a key") {
		t.Fatal("bad key", res.StatusCode, string(body))
	}
	if res, body := f.c.do("POST", "/tasks", bearer, "{not json"); res.StatusCode != 500 || !strings.Contains(string(body), "error") {
		t.Fatal("bad JSON", res.StatusCode)
	}
}

func TestAPIMemorySettingsSchedulesNotify(t *testing.T) {
	f := newAPI(t)
	res, body := f.c.do("POST", "/memory", bearer, map[string]string{"text": "Hanz prefers tea", "kind": "bogus"})
	if res.StatusCode != 201 || !strings.Contains(string(body), `"kind":"fact"`) {
		t.Fatal(string(body))
	}
	_, body = f.c.do("GET", "/memory?q=tea", bearer, nil)
	if !strings.Contains(string(body), "Hanz prefers tea") {
		t.Fatal(string(body))
	}
	if _, body := f.c.do("POST", "/memory/1/forget", bearer, nil); string(body) != `{"forgotten":true}` {
		t.Fatal(string(body))
	}
	if _, body := f.c.do("GET", "/memory", bearer, nil); string(body) != `[]` {
		t.Fatal(string(body))
	}

	if res, body := f.c.do("PUT", "/settings/d2l.remind_hours", bearer, map[string]any{"value": "48"}); res.StatusCode != 200 || string(body) != `{"key":"d2l.remind_hours","value":48}` {
		t.Fatal(string(body))
	}
	if res, body := f.c.do("PUT", "/settings/d2l.remind_hours", bearer, map[string]any{"value": "lots"}); res.StatusCode != 400 || !strings.Contains(string(body), "must be a number") {
		t.Fatal(string(body))
	}
	if _, body := f.c.do("GET", "/settings/d2l.remind_hours", bearer, nil); string(body) != `{"key":"d2l.remind_hours","value":48}` {
		t.Fatal(string(body))
	}
	if _, body := f.c.do("DELETE", "/settings/d2l.remind_hours", bearer, nil); string(body) != `{"key":"d2l.remind_hours","reset":true}` {
		t.Fatal(string(body))
	}
	if _, body := f.c.do("GET", "/settings/no.such.key", bearer, nil); string(body) != `{"key":"no.such.key"}` {
		t.Fatal("an unknown, unset key has no value", string(body))
	}
	_, body = f.c.do("GET", "/settings", bearer, nil)
	if !strings.Contains(string(body), `"key":"thread.idle_minutes"`) {
		t.Fatal(string(body))
	}

	res, body = f.c.do("POST", "/schedules", bearer, map[string]any{"name": "brief", "expression": "0 8 * * *", "timezone": "America/Toronto", "kind": "agent", "payload": map[string]string{"goal": "brief me"}, "roomId": "!r"})
	if res.StatusCode != 201 || !strings.Contains(string(body), `"name":"brief"`) {
		t.Fatal(res.StatusCode, string(body))
	}
	if res, body := f.c.do("POST", "/schedules", bearer, map[string]any{"name": "x", "expression": "nope", "kind": "agent", "roomId": "!r"}); res.StatusCode != 500 {
		t.Fatal("bad cron accepted", string(body))
	}
	_, body = f.c.do("GET", "/schedules", bearer, nil)
	if !strings.Contains(string(body), `"expression":"0 8 * * *"`) {
		t.Fatal(string(body))
	}
	if _, body := f.c.do("POST", "/schedules/1/disable", bearer, nil); string(body) != `{"updated":true}` {
		t.Fatal(string(body))
	}
	if _, body := f.c.do("GET", "/schedules/1/runs", bearer, nil); string(body) != `[]` {
		t.Fatal(string(body))
	}
	if _, body := f.c.do("DELETE", "/schedules/1", bearer, nil); string(body) != `{"removed":true}` {
		t.Fatal(string(body))
	}

	if res, _ := f.c.do("POST", "/notify", bearer, map[string]string{"roomId": "!r"}); res.StatusCode != 400 {
		t.Fatal("text required")
	}
	if _, body := f.c.do("POST", "/notify", bearer, map[string]string{"roomId": "!r", "text": "due soon", "source": "recipe:d2l"}); string(body) != `{"posted":true}` || f.notified[0] != "!r|due soon|recipe:d2l" {
		t.Fatal(string(body), f.notified)
	}
	if res, _ := f.c.do("GET", "/history", bearer, nil); res.StatusCode != 400 {
		t.Fatal("q required")
	}
	if _, body := f.c.do("GET", "/history?q=litestream", bearer, nil); !strings.Contains(string(body), `"count":0`) {
		t.Fatal(string(body))
	}
}

func TestAPIGoogleNotConnected(t *testing.T) {
	f := newAPI(t)
	_, body := f.c.do("GET", "/email/status", bearer, nil)
	if string(body) != `{"connected":false,"error":"token files not installed","scopes":[]}` {
		t.Fatal(string(body))
	}
	if res, body := f.c.do("GET", "/email/search?q=x", bearer, nil); res.StatusCode != 503 || !strings.Contains(string(body), "email not connected") {
		t.Fatal(string(body))
	}
	if res, body := f.c.do("GET", "/calendar/events", bearer, nil); res.StatusCode != 503 || !strings.Contains(string(body), "calendar not connected") {
		t.Fatal(string(body))
	}
	_, body = f.c.do("GET", "/sites", bearer, nil)
	if !strings.Contains(string(body), `"site":"uwaterloo"`) || !strings.Contains(string(body), `"credentials":false`) {
		t.Fatal(string(body))
	}
	if res, _ := f.c.do("POST", "/sites/login", bearer, map[string]string{}); res.StatusCode != 400 {
		t.Fatal("site required")
	}
	if res, body := f.c.do("POST", "/sites/login", bearer, map[string]string{"site": "nowhere"}); res.StatusCode != 404 {
		t.Fatal(res.StatusCode, string(body))
	}
	if res, _ := f.c.do("POST", "/sites/relogin", bearer, map[string]string{"site": "nowhere"}); res.StatusCode != 202 {
		t.Fatal("relogin is fire-and-forget")
	}
}

func TestAPIHooksNeedTheTaskToken(t *testing.T) {
	f := newAPI(t)
	if res, _ := f.c.do("POST", "/durable/1/hook", map[string]string{"x-neopoke-hook": "secret"}, "{}"); res.StatusCode != 200 {
		t.Fatal("hook")
	}
	if res, _ := f.c.do("POST", "/durable/1/usage", map[string]string{"x-neopoke-hook": "wrong"}, "{}"); res.StatusCode != 401 {
		t.Fatal("usage with a bad token")
	}
	if res, _ := f.c.do("POST", "/durable/1/usage", map[string]string{"x-neopoke-hook": "secret"}, `{"rate_limits":{}}`); res.StatusCode != 200 {
		t.Fatal("usage")
	}
}
