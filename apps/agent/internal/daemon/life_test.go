package daemon

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hanzpo/neopoke/apps/agent/internal/db"
	"github.com/hanzpo/neopoke/apps/agent/internal/settings"
	"github.com/hanzpo/neopoke/apps/agent/internal/tasks"
	"github.com/hanzpo/neopoke/apps/agent/internal/vault"
)

func lifeBoard(t *testing.T, withVault bool) (client, *tasks.Store, *vault.Vault, string) {
	t.Helper()
	store := newTaskStore(t)
	sqlDB, err := db.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sqlDB.Close() })
	canvas, err := NewCanvas(sqlDB)
	if err != nil {
		t.Fatal(err)
	}
	var v *vault.Vault
	args := filepath.Join(t.TempDir(), "args")
	if withVault {
		root := t.TempDir()
		os.WriteFile(filepath.Join(root, vault.TodoFile), []byte("# To do\n## now\n- [ ] write the essay [due:: 2026-11-12] ^a1b2\n  - 1500 words\n## later\n"), 0o644)
		bin, _ := filepath.Abs("../vault/testdata/fake-nsync.sh")
		v = vault.New(root, bin)
		t.Setenv("NSYNC_ARGS", args)
	}
	srv := httptest.NewServer(NewBoard(BoardDeps{
		Store: store, Runner: &fakeRunner{}, Durable: &fakeDurable{}, Verifier: fakeVerifier{},
		ChooseKind:  func(context.Context, string, string) string { return tasks.Ephemeral },
		DefaultRoom: func() string { return "!r" }, Audit: func(map[string]any) {},
		Vault: v, Canvas: canvas,
	}))
	t.Cleanup(srv.Close)
	return client{t, srv.URL}, store, v, args
}

var hanz = map[string]string{"authorization": "Bearer good"}

func TestTodosListAndRunWithAgent(t *testing.T) {
	c, store, _, args := lifeBoard(t, true)
	res, body := c.do("GET", "/api/todos", hanz, nil)
	var list struct {
		Items    []map[string]any `json:"items"`
		Headings []string         `json:"headings"`
		Version  string           `json:"version"`
	}
	json.Unmarshal(body, &list)
	if res.StatusCode != 200 || len(list.Items) != 2 || list.Items[0]["id"] != "a1b2" || list.Items[1]["done"] != true || strings.Join(list.Headings, ",") != "now,later" || list.Version == "" {
		t.Fatalf("%d %s", res.StatusCode, body)
	}

	res, body = c.do("POST", "/api/todos/run", hanz, map[string]any{"target": "^a1b2", "kind": "ephemeral"})
	if res.StatusCode != 201 {
		t.Fatalf("%d %s", res.StatusCode, body)
	}
	var out struct {
		Task map[string]any `json:"task"`
	}
	json.Unmarshal(body, &out)
	id := int64(out.Task["id"].(float64))
	task := store.Get(id)
	if task == nil || task.Goal != "write the essay" || !strings.Contains(tasks.Str(task.Context), "To do › now") || !strings.Contains(tasks.Str(task.Context), "1500 words") {
		t.Fatalf("task = %+v", task)
	}
	calls, _ := os.ReadFile(args)
	if !strings.Contains(string(calls), "edit to do.md ^a1b2 --json --ensure-id") || !strings.Contains(string(calls), fmt.Sprintf("--field agent=%d", id)) {
		t.Fatalf("nsync calls: %s", calls)
	}
	if res, _ := c.do("POST", "/api/todos/run", hanz, map[string]any{"target": "^gone"}); res.StatusCode != 404 {
		t.Fatal("missing todo", res.StatusCode)
	}
}

func TestNotesReadSaveAndGuardPaths(t *testing.T) {
	c, _, v, _ := lifeBoard(t, true)
	res, body := c.do("POST", "/api/notes/file", hanz, map[string]any{"path": "inbox/idea.md", "text": "# Idea\n"})
	if res.StatusCode != 200 {
		t.Fatalf("%d %s", res.StatusCode, body)
	}
	var saved vault.Saved
	json.Unmarshal(body, &saved)
	res, body = c.do("GET", "/api/notes/file?path=inbox/idea.md", hanz, nil)
	var f vault.File
	json.Unmarshal(body, &f)
	if res.StatusCode != 200 || f.Text != "# Idea\n" || f.Version != saved.Version {
		t.Fatalf("%d %s", res.StatusCode, body)
	}
	if res, _ := c.do("POST", "/api/notes/file", hanz, map[string]any{"path": "inbox/idea.md", "text": "again"}); res.StatusCode != 409 {
		t.Fatal("create over existing", res.StatusCode)
	}
	if res, _ := c.do("GET", "/api/notes/file?path=../etc/passwd", hanz, nil); res.StatusCode != 400 {
		t.Fatal("escape", res.StatusCode)
	}
	if res, _ := c.do("GET", "/api/notes/file?path=nope.md", hanz, nil); res.StatusCode != 404 {
		t.Fatal("missing", res.StatusCode)
	}
	_, body = c.do("GET", "/api/notes", hanz, nil)
	if !strings.Contains(string(body), `"inbox/idea.md"`) || !strings.Contains(string(body), `"to do.md"`) {
		t.Fatalf("list %s", body)
	}
	if res, _ := c.do("POST", "/api/notes/delete", hanz, map[string]any{"path": "inbox/idea.md"}); res.StatusCode != 200 {
		t.Fatal("delete", res.StatusCode)
	}
	if _, err := os.Stat(filepath.Join(v.Root, "inbox")); !os.IsNotExist(err) {
		t.Fatal("empty folder left behind")
	}
}

func TestNoVaultSaysSoAndCanvasRoundTrips(t *testing.T) {
	c, _, _, _ := lifeBoard(t, false)
	if res, _ := c.do("GET", "/api/todos", hanz, nil); res.StatusCode != 503 {
		t.Fatal("no vault", res.StatusCode)
	}
	layout := `{"cards":{"7":{"x":40,"y":80}},"groups":[{"id":"g1","name":"School","x":0,"y":0,"w":600,"h":400}]}`
	res, body := c.do("POST", "/api/canvas", hanz, layout)
	if res.StatusCode != 200 || string(body) != layout {
		t.Fatalf("%d %s", res.StatusCode, body)
	}
	if _, body := c.do("GET", "/api/canvas", hanz, nil); string(body) != layout {
		t.Fatalf("get %s", body)
	}
	if res, _ := c.do("POST", "/api/canvas", hanz, "nope"); res.StatusCode != 400 {
		t.Fatal("bad layout", res.StatusCode)
	}
	if res, _ := c.do("GET", "/api/canvas", nil, nil); res.StatusCode != 401 {
		t.Fatal("canvas without sign-in", res.StatusCode)
	}
}

func TestStreamPushesTaskChanges(t *testing.T) {
	c, store, _, _ := lifeBoard(t, false)
	req, _ := http.NewRequest("GET", c.base+"/api/stream", nil)
	req.Header.Set("authorization", "Bearer good")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	res, err := http.DefaultClient.Do(req.WithContext(ctx))
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.Header.Get("content-type") != "text/event-stream" {
		t.Fatal(res.Header)
	}
	frames := make(chan string, 16)
	go func() {
		sc := bufio.NewScanner(res.Body)
		for sc.Scan() {
			if l := sc.Text(); strings.HasPrefix(l, "data: ") {
				frames <- l[6:]
			}
		}
	}()
	if f := <-frames; f != `{"type":"hello"}` {
		t.Fatal(f)
	}
	tk, _ := store.Create("!r", "watch me", "", tasks.CreateOptions{Kind: tasks.Ephemeral})
	for {
		select {
		case f := <-frames:
			if strings.Contains(f, `"type":"tasks"`) && strings.Contains(f, fmt.Sprintf(`"id":%d`, tk.ID)) {
				return
			}
		case <-ctx.Done():
			t.Fatal("no tasks event")
		}
	}
}

func TestLastLineSkipsPromptAndChrome(t *testing.T) {
	screen := "● Update(apps/agent/x.go)\n  ⎿ wrote 3 lines\n\n╭────╮\n│ >  │\n╰────╯\n  ? for shortcuts\n"
	if got := lastLine(screen); got != "⎿ wrote 3 lines" {
		t.Fatalf("%q", got)
	}
}

type fakeToday struct{ archived []string }

func (f *fakeToday) Deadlines(context.Context, time.Time) []map[string]any { return nil }
func (f *fakeToday) Events(context.Context, time.Time, time.Time) ([]map[string]any, error) {
	return nil, nil
}
func (f *fakeToday) Inbox(context.Context, time.Time) []map[string]any {
	return []map[string]any{{"id": "m1", "subject": "Offer"}}
}
func (f *fakeToday) CanArchive() bool { return true }

func (f *fakeToday) Archive(_ context.Context, id string) (bool, error) {
	if id != "m1" {
		return false, sql.ErrNoRows
	}
	f.archived = append(f.archived, id)
	return true, nil
}

func TestArchiveFromToday(t *testing.T) {
	today := &fakeToday{}
	srv := httptest.NewServer(NewBoard(BoardDeps{
		Store: newTaskStore(t), Runner: &fakeRunner{}, Durable: &fakeDurable{}, Verifier: fakeVerifier{},
		DefaultRoom: func() string { return "!r" }, Audit: func(map[string]any) {}, Today: today,
	}))
	defer srv.Close()
	c := client{t, srv.URL}
	res, body := c.do("POST", "/api/inbox/archive", hanz, map[string]string{"id": "m1"})
	if res.StatusCode != 200 || string(body) != `{"archived":true,"dismissed":true}` || len(today.archived) != 1 {
		t.Fatalf("%d %s", res.StatusCode, body)
	}
	if res, _ := c.do("POST", "/api/inbox/archive", hanz, map[string]string{"id": "nope"}); res.StatusCode != 404 {
		t.Fatal("unknown mail", res.StatusCode)
	}
	if res, _ := c.do("GET", "/api/inbox/archive", hanz, nil); res.StatusCode != 404 {
		t.Fatal("get", res.StatusCode)
	}
}

func TestTodoMoveAndListRoutes(t *testing.T) {
	c, _, v, _ := lifeBoard(t, true)
	res, body := c.do("POST", "/api/todos/lists", hanz, map[string]any{"op": "add", "name": "to buy"})
	if res.StatusCode != 200 || !strings.Contains(string(body), `"to buy"`) {
		t.Fatalf("%d %s", res.StatusCode, body)
	}
	if res, _ := c.do("POST", "/api/todos/move", hanz, map[string]any{"target": "^a1b2", "list": "to buy"}); res.StatusCode != 200 {
		t.Fatal("move", res.StatusCode)
	}
	text, _ := os.ReadFile(filepath.Join(v.Root, vault.TodoFile))
	if !strings.HasSuffix(string(text), "## to buy\n- [ ] write the essay [due:: 2026-11-12] ^a1b2\n  - 1500 words\n") {
		t.Fatalf("%q", text)
	}
	if res, _ := c.do("POST", "/api/todos/move", hanz, map[string]any{"target": "3", "list": "now", "version": "old"}); res.StatusCode != 409 {
		t.Fatal("stale", res.StatusCode)
	}
	if res, _ := c.do("POST", "/api/todos/lists", hanz, map[string]any{"op": "rename", "name": "nope", "to": "x"}); res.StatusCode != 404 {
		t.Fatal("missing list", res.StatusCode)
	}
	if res, _ := c.do("POST", "/api/todos/lists", hanz, map[string]any{"op": "explode", "name": "now"}); res.StatusCode != 400 {
		t.Fatal("bad op", res.StatusCode)
	}
}

func TestSettingsAndOfferedAgents(t *testing.T) {
	sqlDB, err := db.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sqlDB.Close() })
	st, err := settings.New(sqlDB)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(NewBoard(BoardDeps{
		Store: newTaskStore(t), Runner: &fakeRunner{}, Durable: &fakeDurable{}, Verifier: fakeVerifier{},
		ChooseKind:   func(context.Context, string, string) string { return tasks.Durable },
		DefaultRoom:  func() string { return "!r" }, Audit: func(map[string]any) {},
		DefaultAgent: func() string { return defaultAgent(st) }, Offered: func() []string { return offeredAgents(st) },
		Settings:     st,
	}))
	defer srv.Close()
	c := client{t, srv.URL}
	_, body := c.do("GET", "/api/agents", hanz, nil)
	if strings.Contains(string(body), "codex") || !strings.Contains(string(body), `"id":"claude"`) {
		t.Fatalf("agents %s", body)
	}
	res, body := c.do("POST", "/api/tasks", hanz, map[string]any{"goal": "x", "kind": "durable", "agent": "codex"})
	if res.StatusCode != 400 || !strings.Contains(string(body), "turned off") {
		t.Fatalf("%d %s", res.StatusCode, body)
	}
	if res, body := c.do("POST", "/api/settings", hanz, map[string]any{"key": "durable.agents", "value": []string{"opencode"}}); res.StatusCode != 200 {
		t.Fatalf("%d %s", res.StatusCode, body)
	}
	_, body = c.do("GET", "/api/agents", hanz, nil)
	if string(body) != `[{"default":true,"id":"opencode","name":"OpenCode"}]` {
		t.Fatalf("after: %s", body)
	}
	if res, _ := c.do("POST", "/api/settings", hanz, map[string]any{"key": "durable.agents", "value": []string{}}); res.StatusCode != 400 {
		t.Fatal("empty list accepted")
	}
	if res, _ := c.do("POST", "/api/settings", hanz, map[string]any{"key": "nope", "value": 1}); res.StatusCode != 400 {
		t.Fatal("unknown key accepted")
	}
	res, body = c.do("POST", "/api/settings/reset", hanz, map[string]any{"key": "durable.agents"})
	if res.StatusCode != 200 || !strings.Contains(string(body), `["claude","opencode"]`) {
		t.Fatalf("reset %d %s", res.StatusCode, body)
	}
	_, body = c.do("GET", "/api/settings", hanz, nil)
	if !strings.Contains(string(body), `"label":"Agents offered"`) {
		t.Fatalf("list %s", body)
	}
}
