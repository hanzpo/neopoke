package daemon

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/hanzpo/neopoke/apps/agent/internal/db"
	"github.com/hanzpo/neopoke/apps/agent/internal/devices"
	"github.com/hanzpo/neopoke/apps/agent/internal/googleid"
	"github.com/hanzpo/neopoke/apps/agent/internal/media"
	"github.com/hanzpo/neopoke/apps/agent/internal/tasks"
)

// A 1x1 transparent PNG.
var png, _ = base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNkYAAAAAYAAjCB0C8AAAAASUVORK5CYII=")

// fakeVerifier accepts "good" as Hanz; the real verifier has its own tests.
type fakeVerifier struct{}

func (fakeVerifier) Verify(_ context.Context, token string) (*googleid.Identity, error) {
	if token == "good" {
		return &googleid.Identity{Email: "Hanz@Example.com"}, nil
	}
	return nil, nil
}

type fakeDurable struct {
	mu      sync.Mutex
	hooks   []int64
	steered [][]string
}

func (f *fakeDurable) OpenLogin(host string) (string, error) { return "rex attach " + host, nil }
func (f *fakeDurable) RemoveWorktree(id int64) (string, error) {
	return "removed worktree", nil
}

func (f *fakeDurable) Term(int64, int) (*tasks.Rex, string, error) {
	return nil, "", errors.New("no window")
}

func (f *fakeDurable) Authorize(id int64, token string) bool { return token == "secret" }
func (f *fakeDurable) Hook(id int64, token string, _ tasks.HookBody) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.hooks = append(f.hooks, id)
	return token == "secret"
}
func (f *fakeDurable) Pump() {}
func (f *fakeDurable) Message(id int64, text string, pics []tasks.Picture) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	row := []string{text}
	for _, p := range pics {
		row = append(row, p.Path)
	}
	f.steered = append(f.steered, row)
	return "sent", nil
}
func (f *fakeDurable) Stop(int64) (string, error)          { return "stopped", nil }
func (f *fakeDurable) Shell(int64, string) (string, error) { return "ran", nil }
func (f *fakeDurable) Keys(_ int64, pane int, keys []string) (string, error) {
	if keys[0] == "bogus" {
		return "", errors.New("bogus is not a key")
	}
	return fmt.Sprintf("keys %d %s", pane, strings.Join(keys, " ")), nil
}
func (f *fakeDurable) Dev(int64, string) (string, error) { return "dev", nil }
func (f *fakeDurable) Close(int64) string                { return "closed" }
func (f *fakeDurable) Capture(int64, int, int) (string, error) {
	return "screen", nil
}
func (f *fakeDurable) Transcript(int64, int) ([]tasks.TranscriptEntry, error) { return nil, nil }
func (f *fakeDurable) Draft(int64) (string, error)                            { return "", nil }

type fakeRunner struct{ pumped int }

func (f *fakeRunner) Pump()                                         { f.pumped++ }
func (f *fakeRunner) Message(int64, string, []tasks.Picture) string { return "steered" }
func (f *fakeRunner) Stop(int64) string                             { return "stopping" }

type fakeChat struct {
	mu      sync.Mutex
	media   *media.Store
	sent    []string
	pics    []string
	mutes   []string
	befores []int64
}

func (c *fakeChat) Turns(room string, before int64) ChatView {
	c.mu.Lock()
	defer c.mu.Unlock()
	if room == "" {
		room = "!r"
	}
	c.befores = append(c.befores, before)
	v := ChatView{Room: &room, Busy: len(c.sent) > 0, Turns: []ChatTurn{}}
	for i, s := range c.sent {
		v.Turns = append(v.Turns, ChatTurn{ID: int64(i), Role: "user", Text: s, TS: "t"})
	}
	return v
}
func (c *fakeChat) Send(text, room string, images [][]byte) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, b := range images {
		img, err := c.media.Save(b, 0)
		if err != nil {
			return err
		}
		c.pics = append(c.pics, img.ID)
	}
	if room != "" {
		text = room + ": " + text
	}
	c.sent = append(c.sent, text)
	return nil
}
func (c *fakeChat) Media(id string) *media.Image { return c.media.Read(id) }
func (c *fakeChat) Channels() []ChannelView {
	return []ChannelView{{ID: "!r", Name: "neo", Kind: "main"}}
}
func (c *fakeChat) Mute(room string, muted bool) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.mutes = append(c.mutes, fmt.Sprintf("%s=%v", room, muted))
	return room == "!jobs"
}

func newTaskStore(t *testing.T) *tasks.Store {
	d, err := db.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	s, err := tasks.NewStore(d)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

type client struct {
	t    *testing.T
	base string
}

func (c client) do(method, path string, headers map[string]string, body any) (*http.Response, []byte) {
	var rd io.Reader
	switch b := body.(type) {
	case nil:
	case string:
		rd = strings.NewReader(b)
	default:
		j, _ := json.Marshal(b)
		rd = bytes.NewReader(j)
	}
	req, _ := http.NewRequest(method, c.base+path, rd)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer res.Body.Close()
	out, _ := io.ReadAll(res.Body)
	return res, out
}

func TestBoardSignInListCORSChatPictures(t *testing.T) {
	store := newTaskStore(t)
	tk, _ := store.Create("!r", "g", "", tasks.CreateOptions{Kind: tasks.Durable})
	secret, window := "secret", "window:01a0001"
	store.SetDurable(tk.ID, tasks.DurableFields{HookToken: &secret, Window: &window})
	durable := &fakeDurable{}
	chat := &fakeChat{media: media.New(t.TempDir())}
	srv := httptest.NewServer(NewBoard(BoardDeps{
		Store: store, Runner: &fakeRunner{}, Durable: durable, Verifier: fakeVerifier{},
		ChooseKind:  func(context.Context, string, string) string { return tasks.Ephemeral },
		DefaultRoom: func() string { return "!r" }, Audit: func(map[string]any) {},
		Origins: []string{"https://hq.hanzpo.com"}, Pictures: chat.media, Chat: chat,
	}))
	defer srv.Close()
	c := client{t, srv.URL}

	if res, _ := c.do("GET", "/api/tasks", nil, nil); res.StatusCode != 401 {
		t.Fatal("unauthenticated list", res.StatusCode)
	}
	auth := map[string]string{"authorization": "Bearer good", "origin": "https://hq.hanzpo.com"}
	res, body := c.do("GET", "/api/tasks", auth, nil)
	if res.StatusCode != 200 || res.Header.Get("access-control-allow-origin") != "https://hq.hanzpo.com" {
		t.Fatal(res.StatusCode, res.Header)
	}
	var list []map[string]any
	json.Unmarshal(body, &list)
	if list[0]["id"] != float64(tk.ID) {
		t.Fatal(list)
	}
	if _, has := list[0]["hook_token"]; has {
		t.Fatal("hook token leaked")
	}
	if !strings.HasSuffix(fmt.Sprint(list[0]["attach"]), "window_id=window:01a0001") || list[0]["window"] != "window:01a0001" {
		t.Fatal(list[0]["attach"])
	}
	pre, _ := c.do("OPTIONS", "/api/tasks", map[string]string{"origin": "https://hq.hanzpo.com"}, nil)
	if pre.StatusCode != 204 || pre.Header.Get("access-control-allow-private-network") != "true" {
		t.Fatal("preflight")
	}
	evil, _ := c.do("OPTIONS", "/api/tasks", map[string]string{"origin": "https://evil.example"}, nil)
	if evil.Header.Get("access-control-allow-origin") != "" {
		t.Fatal("evil origin allowed")
	}
	_, body = c.do("POST", fmt.Sprintf("/api/tasks/%d/message", tk.ID), auth, map[string]string{"text": "hi"})
	if string(body) != `{"message":"sent"}` {
		t.Fatal(string(body))
	}
	if res, _ := c.do("POST", fmt.Sprintf("/durable/%d/hook", tk.ID), map[string]string{"x-neopoke-hook": "secret"}, "{}"); res.StatusCode != 200 {
		t.Fatal("Mac hooks come in without a Google token", res.StatusCode)
	}
	if res, _ := c.do("POST", fmt.Sprintf("/durable/%d/hook", tk.ID), map[string]string{"x-neopoke-hook": "nope"}, "{}"); res.StatusCode != 401 {
		t.Fatal("bad hook token", res.StatusCode)
	}
	if _, body := c.do("POST", fmt.Sprintf("/api/tasks/%d/keys", tk.ID), auth, map[string]any{"keys": []string{"y", "enter"}}); string(body) != `{"message":"keys 0 y enter"}` {
		t.Fatal("keys", string(body))
	}
	if _, body := c.do("POST", fmt.Sprintf("/api/tasks/%d/keys", tk.ID), auth, map[string]any{"keys": "ctrl+c", "pane": 2}); string(body) != `{"message":"keys 2 ctrl+c"}` {
		t.Fatal("one key as a string, in the dev block", string(body))
	}
	if res, body := c.do("POST", fmt.Sprintf("/api/tasks/%d/keys", tk.ID), auth, map[string]any{"keys": []string{"bogus"}}); res.StatusCode != 400 || !strings.Contains(string(body), "not a key") {
		t.Fatal("bad key", res.StatusCode, string(body))
	}
	if res, _ := c.do("POST", fmt.Sprintf("/api/tasks/%d/keys", tk.ID), auth, map[string]any{}); res.StatusCode != 400 {
		t.Fatal("keys required", res.StatusCode)
	}
	if res, _ := c.do("POST", "/api/chat", auth, map[string]string{"text": "  what's running?  "}); res.StatusCode != 202 {
		t.Fatal("chat post", res.StatusCode)
	}
	if !reflect.DeepEqual(chat.sent, []string{"what's running?"}) {
		t.Fatal(chat.sent)
	}
	_, body = c.do("GET", "/api/chat", auth, nil)
	var view map[string]any
	json.Unmarshal(body, &view)
	if view["busy"] != true || view["turns"].([]any)[0].(map[string]any)["text"] != "what's running?" {
		t.Fatal(string(body))
	}
	// Channels: a room picks the conversation; muting goes through by room id.
	c.do("POST", "/api/chat", auth, map[string]string{"text": "skip it", "room": "!jobs"})
	if chat.sent[1] != "!jobs: skip it" {
		t.Fatal(chat.sent)
	}
	_, body = c.do("GET", "/api/chat?room=!jobs", auth, nil)
	json.Unmarshal(body, &view)
	if view["room"] != "!jobs" {
		t.Fatal(string(body))
	}
	// Scrolling up asks for the page before the oldest turn shown.
	c.do("GET", "/api/chat?room=!jobs&before=7", auth, nil)
	if got := chat.befores[len(chat.befores)-1]; got != 7 {
		t.Fatal(chat.befores)
	}
	_, body = c.do("GET", "/api/channels", auth, nil)
	if !strings.Contains(string(body), `"kind":"main"`) || !strings.Contains(string(body), `"last":null`) {
		t.Fatal(string(body))
	}
	_, body = c.do("POST", "/api/channels/"+url.PathEscape("!jobs")+"/mute", auth, map[string]bool{"muted": true})
	if string(body) != `{"ok":true}` || !reflect.DeepEqual(chat.mutes, []string{"!jobs=true"}) {
		t.Fatal(string(body), chat.mutes)
	}
	// Pictures: base64 in, checked by their bytes, served back by id.
	say := func(b any) int { res, _ := c.do("POST", "/api/chat", auth, b); return res.StatusCode }
	if say(map[string]any{"images": []string{"data:image/png;base64," + base64.StdEncoding.EncodeToString(png)}}) != 202 {
		t.Fatal("picture")
	}
	if chat.sent[len(chat.sent)-1] != "" || len(chat.pics) != 1 {
		t.Fatal("a picture needs no words", chat.sent, chat.pics)
	}
	res, body = c.do("GET", "/api/chat/media/"+chat.pics[0], auth, nil)
	if res.Header.Get("content-type") != "image/png" || !bytes.Equal(body, png) || res.Header.Get("x-content-type-options") != "nosniff" {
		t.Fatal("media", res.Header)
	}
	if res, _ := c.do("GET", "/api/chat/media/"+chat.pics[0], nil, nil); res.StatusCode != 401 {
		t.Fatal("pictures need a sign-in too")
	}
	escaped := regexp.MustCompile(`[^a-zA-Z0-9]`).ReplaceAllStringFunc(chat.pics[0], func(s string) string { return fmt.Sprintf("%%%02X", s[0]) })
	if res, _ := c.do("GET", "/api/chat/media/"+escaped, auth, nil); res.StatusCode != 200 {
		t.Fatal("the iOS app escapes every non-alphanumeric", res.StatusCode)
	}
	if res, _ := c.do("GET", "/api/chat/media/..%2F..%2Fneopoke.db", auth, nil); res.StatusCode != 404 {
		t.Fatal("traversal", res.StatusCode)
	}
	if say(map[string]any{"images": []string{base64.StdEncoding.EncodeToString([]byte("<svg onload=alert(1)></svg>"))}}) != 400 {
		t.Fatal("no SVG: it could run script in the board")
	}
	five := []string{}
	for range 5 {
		five = append(five, base64.StdEncoding.EncodeToString(png))
	}
	if say(map[string]any{"images": five}) != 400 || say(map[string]string{"text": " "}) != 400 {
		t.Fatal("limits")
	}
	// A picture for a Claude task: kept by the daemon, handed over by path.
	res, _ = c.do("POST", fmt.Sprintf("/api/tasks/%d/message", tk.ID), auth, map[string]any{"text": "this one", "images": []string{base64.StdEncoding.EncodeToString(png)}})
	if res.StatusCode != 200 {
		t.Fatal(res.StatusCode)
	}
	last := durable.steered[len(durable.steered)-1]
	if last[0] != "this one" || !regexp.MustCompile(`chat-media/[0-9a-f-]{36}\.png$`).MatchString(last[1]) {
		t.Fatal(last)
	}
	// A picture with a new task: its marker goes in the goal, and the board gets it apart.
	res, body = c.do("POST", "/api/tasks", auth, map[string]any{"goal": "match this", "kind": "durable", "images": []string{base64.StdEncoding.EncodeToString(png)}})
	var made map[string]any
	json.Unmarshal(body, &made)
	if res.StatusCode != 201 || made["goal"] != "match this" || len(made["images"].([]any)) != 1 {
		t.Fatal(res.StatusCode, string(body))
	}
	stored := store.Get(int64(made["id"].(float64))).Goal
	if !regexp.MustCompile(`^match this\n\[Picture: .*chat-media/[0-9a-f-]{36}\.png\]$`).MatchString(stored) {
		t.Fatal(stored)
	}
	// Too large a body is refused outright.
	if res, _ := c.do("POST", "/api/chat", auth, strings.Repeat("x", maxBody+10)); res.StatusCode != 413 {
		t.Fatal("too large", res.StatusCode)
	}
}

func TestBoardTaskRoutes(t *testing.T) {
	store := newTaskStore(t)
	runner := &fakeRunner{}
	srv := httptest.NewServer(NewBoard(BoardDeps{
		Store: store, Runner: runner, Durable: &fakeDurable{}, Verifier: fakeVerifier{},
		ChooseKind:  func(context.Context, string, string) string { return tasks.Ephemeral },
		DefaultRoom: func() string { return "!r" }, Audit: func(map[string]any) {},
	}))
	defer srv.Close()
	c := client{t, srv.URL}
	auth := map[string]string{"authorization": "Bearer good"}
	if res, _ := c.do("POST", "/api/tasks", auth, map[string]string{}); res.StatusCode != 400 {
		t.Fatal("goal required")
	}
	res, body := c.do("POST", "/api/tasks", auth, map[string]string{"goal": "look it up"})
	var created map[string]any
	json.Unmarshal(body, &created)
	if res.StatusCode != 201 || created["kind"] != "ephemeral" || created["attach"] != nil || runner.pumped != 1 {
		t.Fatal(res.StatusCode, string(body))
	}
	_, rexBody := c.do("POST", "/api/tasks", auth, map[string]string{"goal": "on the mac", "kind": "durable", "host": "mac"})
	var inRex map[string]any
	json.Unmarshal(rexBody, &inRex)
	if inRex["host"] != "mac" || !strings.HasPrefix(fmt.Sprint(inRex["attach"]), "rex do session.select") {
		t.Fatal(string(rexBody))
	}
	_, cloudBody := c.do("POST", "/api/tasks", auth, map[string]string{"goal": "from an old client", "kind": "durable", "host": "cloud"})
	if !strings.Contains(string(cloudBody), `"host":"ec2"`) {
		t.Fatal("the removed cloud host falls back to ec2", string(cloudBody))
	}
	if inRex["agent"] != "claude" || inRex["agent_name"] != "Claude" || created["agent_name"] != nil {
		t.Fatal("the default agent, and none for a quick job", string(rexBody), string(body))
	}
	_, cxBody := c.do("POST", "/api/tasks", auth, map[string]string{"goal": "in codex", "kind": "durable", "agent": "codex"})
	if !strings.Contains(string(cxBody), `"agent":"codex"`) || !strings.Contains(string(cxBody), `"agent_name":"Codex"`) {
		t.Fatal(string(cxBody))
	}
	if res, body := c.do("POST", "/api/tasks", auth, map[string]string{"goal": "g", "kind": "durable", "agent": "gemini"}); res.StatusCode != 400 || !strings.Contains(string(body), "unknown agent") {
		t.Fatal(res.StatusCode, string(body))
	}
	_, agents := c.do("GET", "/api/agents", auth, nil)
	if string(agents) != `[{"default":true,"id":"claude","name":"Claude"},{"default":false,"id":"codex","name":"Codex"},{"default":false,"id":"opencode","name":"OpenCode"}]` {
		t.Fatal(string(agents))
	}
	id := int64(created["id"].(float64))
	store.AppendLog(id, "user", "text", "look it up")
	_, body = c.do("GET", fmt.Sprintf("/api/tasks/%d/transcript", id), auth, nil)
	if !strings.Contains(string(body), `"text":"look it up"`) {
		t.Fatal(string(body))
	}
	_, body = c.do("GET", fmt.Sprintf("/api/tasks/%d", id), auth, nil)
	if !strings.Contains(string(body), `"events":[`) {
		t.Fatal(string(body))
	}
	_, body = c.do("GET", fmt.Sprintf("/api/tasks/%d/screen", id), auth, nil)
	if string(body) != `{"screen":""}` {
		t.Fatal(string(body))
	}
	if res, body := c.do("POST", fmt.Sprintf("/api/tasks/%d/shell", id), auth, map[string]string{"command": "ls"}); res.StatusCode != 400 || !strings.Contains(string(body), "only durable tasks") {
		t.Fatal(string(body))
	}
	if res, body := c.do("POST", fmt.Sprintf("/api/tasks/%d/keys", id), auth, map[string]any{"keys": []string{"ctrl+c"}}); res.StatusCode != 400 || !strings.Contains(string(body), "only durable tasks") {
		t.Fatal(string(body))
	}
	_, body = c.do("POST", fmt.Sprintf("/api/tasks/%d/stop", id), auth, map[string]string{})
	if string(body) != `{"message":"stopping"}` {
		t.Fatal(string(body))
	}
	if res, _ := c.do("DELETE", fmt.Sprintf("/api/tasks/%d", id), auth, nil); res.StatusCode != 405 {
		t.Fatal("method", res.StatusCode)
	}
	if res, _ := c.do("GET", "/api/tasks/999", auth, nil); res.StatusCode != 404 {
		t.Fatal("missing")
	}
	store.SetStatus(id, tasks.Running, tasks.StatusFields{})
	store.SetStatus(id, tasks.Done, tasks.StatusFields{})
	_, body = c.do("POST", "/api/tasks/hide-finished", auth, map[string]string{"kind": "ephemeral"})
	if string(body) != `{"hidden":1}` {
		t.Fatal(string(body))
	}
	_, body = c.do("GET", "/api/me", auth, nil)
	if string(body) != `{"email":"Hanz@Example.com"}` {
		t.Fatal(string(body))
	}
}

func TestDevicesPairSignInRevoke(t *testing.T) {
	d, _ := db.Open(":memory:")
	defer d.Close()
	devs, _ := devices.New(d)
	srv := httptest.NewServer(NewBoard(BoardDeps{
		Store: newTaskStore(t), Runner: &fakeRunner{}, Durable: &fakeDurable{}, Verifier: fakeVerifier{},
		ChooseKind:  func(context.Context, string, string) string { return tasks.Ephemeral },
		DefaultRoom: func() string { return "!r" }, Audit: func(map[string]any) {}, Devices: devs,
	}))
	defer srv.Close()
	c := client{t, srv.URL}
	google := map[string]string{"authorization": "Bearer good", "content-type": "application/json"}
	_, body := c.do("POST", "/api/devices", google, map[string]string{"name": "iPhone"})
	var paired struct {
		ID    int64  `json:"id"`
		Token string `json:"token"`
	}
	json.Unmarshal(body, &paired)
	if !strings.HasPrefix(paired.Token, "dev_") {
		t.Fatal(string(body))
	}
	asDevice := map[string]string{"authorization": "Bearer " + paired.Token}
	if res, _ := c.do("GET", "/api/tasks", asDevice, nil); res.StatusCode != 200 {
		t.Fatal("device sign-in", res.StatusCode)
	}
	if res, _ := c.do("POST", "/api/devices", asDevice, "{}"); res.StatusCode != 403 {
		t.Fatal("a device cannot mint devices", res.StatusCode)
	}
	c.do("POST", fmt.Sprintf("/api/devices/%d/revoke", paired.ID), google, "{}")
	if res, _ := c.do("GET", "/api/tasks", asDevice, nil); res.StatusCode != 401 {
		t.Fatal("revoked", res.StatusCode)
	}
	if res, _ := c.do("GET", "/api/tasks", map[string]string{"authorization": "Bearer dev_made_up"}, nil); res.StatusCode != 401 {
		t.Fatal("made-up device token", res.StatusCode)
	}
}

func TestPushRegistrationOnlyFromPairedDevice(t *testing.T) {
	d, _ := db.Open(":memory:")
	defer d.Close()
	devs, _ := devices.New(d)
	srv := httptest.NewServer(NewBoard(BoardDeps{
		Store: newTaskStore(t), Runner: &fakeRunner{}, Durable: &fakeDurable{}, Verifier: fakeVerifier{},
		ChooseKind:  func(context.Context, string, string) string { return tasks.Ephemeral },
		DefaultRoom: func() string { return "!r" }, Audit: func(map[string]any) {}, Devices: devs,
	}))
	defer srv.Close()
	c := client{t, srv.URL}
	phone, _ := devs.Pair("iPhone")
	old, _ := devs.Pair("old iPhone")
	register := func(bearer string, b any) int {
		res, _ := c.do("POST", "/api/devices/push", map[string]string{"authorization": "Bearer " + bearer}, b)
		return res.StatusCode
	}
	tok := strings.Repeat("ab", 32)
	if register("good", map[string]string{"token": tok}) != 403 {
		t.Fatal("a Google sign-in has no device to push to")
	}
	if register(phone.Token, map[string]string{"token": "not hex"}) != 400 {
		t.Fatal("bad token")
	}
	if register(old.Token, map[string]any{"token": tok, "sandbox": true}) != 200 || register(phone.Token, map[string]any{"token": strings.ToUpper(tok), "sandbox": true}) != 200 {
		t.Fatal("register")
	}
	targets, _ := devs.PushTargets()
	if len(targets) != 1 || targets[0].ID != phone.ID || targets[0].Token != tok || !targets[0].Sandbox {
		t.Fatal("a reused token moves to the new device", targets)
	}
}

func TestTaskLink(t *testing.T) {
	if got := TaskLink(66, "https://agents.example"); got != "[Open task →](https://agents.example/?task=66)" {
		t.Fatal(got)
	}
}

func TestDecodeBase64LikeNode(t *testing.T) {
	for in, want := range map[string]string{"aGk=": "hi", "aGk": "hi", "a G k=": "hi", "aGk=zzz": "hi", "_-8": "\xff\xef"} {
		if got := string(decodeBase64(in)); got != want {
			t.Errorf("%q: %q", in, got)
		}
	}
}

func TestOpenClaudeLogin(t *testing.T) {
	srv := httptest.NewServer(NewBoard(BoardDeps{
		Store: newTaskStore(t), Runner: &fakeRunner{}, Durable: &fakeDurable{}, Verifier: fakeVerifier{},
		DefaultRoom: func() string { return "!r" }, Audit: func(map[string]any) {},
	}))
	defer srv.Close()
	c := client{t, srv.URL}
	auth := map[string]string{"authorization": "Bearer good"}
	res, body := c.do("POST", "/api/agents/login", auth, map[string]any{"host": "mac"})
	if res.StatusCode != 200 || string(body) != `{"command":"rex attach mac"}` {
		t.Fatalf("%d %s", res.StatusCode, body)
	}
	if res, _ := c.do("POST", "/api/agents/login", map[string]string{}, map[string]any{}); res.StatusCode != 401 {
		t.Fatalf("no token: %d", res.StatusCode)
	}
}
