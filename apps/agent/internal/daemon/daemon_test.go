package daemon

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hanzpo/neopoke/apps/agent/internal/matrix"
	"github.com/hanzpo/neopoke/apps/agent/internal/tasks"
)

// homeserver is a fake Matrix homeserver: it hands queued events to /sync and
// records what the bot sends.
type homeserver struct {
	mu     sync.Mutex
	events []map[string]any
	sent   []string // "room|body"
	wake   chan struct{}
	seq    int
}

func newHomeserver() *homeserver { return &homeserver{wake: make(chan struct{}, 1)} }

func (h *homeserver) say(room, sender, body string) {
	h.mu.Lock()
	h.seq++
	h.events = append(h.events, map[string]any{"room": room, "event": map[string]any{
		"type": "m.room.message", "event_id": fmt.Sprintf("$e%d", h.seq), "sender": sender,
		"origin_server_ts": time.Now().UnixMilli(), "content": map[string]any{"msgtype": "m.text", "body": body},
	}})
	h.mu.Unlock()
	select {
	case h.wake <- struct{}{}:
	default:
	}
}

func (h *homeserver) bodies() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.sent...)
}

func (h *homeserver) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Path
	switch {
	case strings.HasSuffix(p, "/account/whoami"):
		io.WriteString(w, `{"user_id":"@neopoke:test"}`)
	case strings.HasSuffix(p, "/sync"):
		if r.URL.Query().Get("since") == "" {
			io.WriteString(w, `{"next_batch":"s0"}`)
			return
		}
		select {
		case <-h.wake:
		case <-time.After(200 * time.Millisecond):
		case <-r.Context().Done():
			return
		}
		h.mu.Lock()
		join := map[string]any{}
		for _, e := range h.events {
			room := e["room"].(string)
			if join[room] == nil {
				join[room] = map[string]any{"timeline": map[string]any{"events": []any{}}}
			}
			tl := join[room].(map[string]any)["timeline"].(map[string]any)
			tl["events"] = append(tl["events"].([]any), e["event"])
		}
		h.events = nil
		h.mu.Unlock()
		json.NewEncoder(w).Encode(map[string]any{"next_batch": "s1", "rooms": map[string]any{"join": join}})
	case strings.Contains(p, "/send/m.room.message/"):
		var content map[string]any
		json.NewDecoder(r.Body).Decode(&content)
		parts := strings.Split(p, "/")
		room := parts[5]
		h.mu.Lock()
		h.sent = append(h.sent, room+"|"+fmt.Sprint(content["body"]))
		h.mu.Unlock()
		io.WriteString(w, `{"event_id":"$sent"}`)
	case strings.HasSuffix(p, "/createRoom"):
		h.mu.Lock()
		h.seq++
		fmt.Fprintf(w, `{"room_id":"!created%d:test"}`, h.seq)
		h.mu.Unlock()
	default:
		io.WriteString(w, `{}`)
	}
}

func freePort(t *testing.T) int {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func contains(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}

// TestDaemonEndToEnd runs the real daemon against a fake homeserver and a fake pi:
// built-in commands, a manager turn, a notice the manager sees on its next turn,
// and messages from strangers ignored.
func TestDaemonEndToEnd(t *testing.T) {
	hs := newHomeserver()
	mxSrv := httptest.NewServer(hs)
	defer mxSrv.Close()

	home := t.TempDir()
	bin, _ := filepath.Abs("testdata/bin")
	piLog := filepath.Join(home, "pi.log")
	apiPort := freePort(t)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("FAKEPI_LOG", piLog)
	t.Setenv("NEOPOKE_HOME", home)
	t.Setenv("NEOPOKE_WORKSPACE", filepath.Join(home, "workspace"))
	t.Setenv("NEOPOKE_API_PORT", fmt.Sprint(apiPort))
	t.Setenv("NEOPOKE_BOARD_EMAILS", "")
	t.Setenv("NEOPOKE_OWNERS", "@hanz:test")
	t.Setenv("NEOPOKE_DECISIONS", filepath.Join(home, "decisions.jsonl"))
	t.Setenv("TYPESAFE_API_KEY", "")
	t.Setenv("NEOPOKE_MAC_HOST", "")
	cfgJSON, _ := json.Marshal(matrix.MatrixConfig{Homeserver: mxSrv.URL, UserID: "@neopoke:test", AccessToken: "x"})
	os.WriteFile(filepath.Join(home, "matrix.json"), cfgJSON, 0o600)

	cfg, err := matrix.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	d, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- d.Run() }()
	defer func() {
		d.Shutdown()
		<-done
	}()

	tokenFile := filepath.Join(home, ".api-token")
	waitFor(t, "api token", func() bool { _, err := os.Stat(tokenFile); return err == nil })
	waitFor(t, "api", func() bool {
		res, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/health", apiPort))
		if err == nil {
			res.Body.Close()
		}
		return err == nil
	})

	hs.say("!dm:test", "@hanz:test", "/ping")
	waitFor(t, "pong", func() bool { return contains(hs.bodies(), "!dm:test|pong") })

	hs.say("!dm:test", "@stranger:test", "hello?")
	hs.say("!dm:test", "@hanz:test", "what's up")
	want := "!dm:test|neo heard: what's up"
	waitFor(t, "a reply", func() bool { return contains(hs.bodies(), want) })
	for _, b := range hs.bodies() {
		if strings.Contains(b, "hello?") {
			t.Fatal("answered a stranger")
		}
	}

	// A recipe posts a notice through the API; the manager sees it on its next turn.
	tok, _ := os.ReadFile(tokenFile)
	req, _ := http.NewRequest("POST", fmt.Sprintf("http://127.0.0.1:%d/notify", apiPort), strings.NewReader(`{"roomId":"!dm:test","text":"ECON 371 quiz due in 24h","source":"recipe:d2l"}`))
	req.Header.Set("authorization", "Bearer "+string(tok))
	res, err := http.DefaultClient.Do(req)
	if err != nil || res.StatusCode != 200 {
		t.Fatal(err, res.StatusCode)
	}
	waitFor(t, "the notice in the room", func() bool { return contains(hs.bodies(), "!dm:test|ECON 371 quiz due in 24h") })
	hs.say("!dm:test", "@hanz:test", "thanks")
	waitFor(t, "a reply that saw the notice", func() bool {
		for _, b := range hs.bodies() {
			if strings.HasPrefix(b, "!dm:test|neo heard: ") && strings.Contains(b, "ECON 371 quiz due in 24h") && strings.HasSuffix(b, "thanks") {
				return true
			}
		}
		return false
	})

	// A worker task runs, finishes, and neo relays it with a link to the task.
	req, _ = http.NewRequest("POST", fmt.Sprintf("http://127.0.0.1:%d/tasks", apiPort), strings.NewReader(`{"roomId":"!dm:test","goal":"look up the due date","kind":"ephemeral"}`))
	req.Header.Set("authorization", "Bearer "+string(tok))
	if res, err := http.DefaultClient.Do(req); err != nil || res.StatusCode != 201 {
		t.Fatal(err, res.StatusCode)
	}
	waitFor(t, "the task relayed with its link", func() bool {
		for _, b := range hs.bodies() {
			if strings.Contains(b, "[system] Task #1") && strings.HasSuffix(b, "[Open task →](https://agents.hanzpo.com/?task=1)") {
				return true
			}
		}
		return false
	})
	if task := d.store.Get(1); task.Status != "done" || !strings.HasPrefix(*task.Result, "neo heard: Do the task.") {
		t.Fatalf("%+v %q", task, *task.Result)
	}

	// A follow-up sent while neo is answering joins that answer: one reply, not two.
	hs.say("!dm:test", "@hanz:test", "look this up")
	waitFor(t, "the turn to start", func() bool {
		b, _ := os.ReadFile(piLog)
		return strings.Contains(string(b), `look this up"`)
	})
	hs.say("!dm:test", "@hanz:test", "for 4 ppl please")
	waitFor(t, "one reply to both", func() bool {
		for _, b := range hs.bodies() {
			if strings.HasPrefix(b, "!dm:test|neo heard: ") && strings.HasSuffix(b, "look this up + for 4 ppl please") {
				return true
			}
		}
		return false
	})
	time.Sleep(300 * time.Millisecond)
	for _, b := range hs.bodies() {
		if strings.HasSuffix(b, "neo heard: for 4 ppl please") {
			t.Fatal("the follow-up got a reply of its own")
		}
	}

	hs.say("!dm:test", "@hanz:test", "/new")
	waitFor(t, "fresh thread", func() bool { return contains(hs.bodies(), "!dm:test|Started a fresh thread.") })

	// The new thread's first prompt carries the end of the chat; the next one does not.
	hs.say("!dm:test", "@hanz:test", "where were we")
	waitFor(t, "a reply that saw the earlier conversation", func() bool {
		for _, b := range hs.bodies() {
			if strings.HasPrefix(b, "!dm:test|neo heard: [earlier conversation]") && strings.Contains(b, "Hanz: for 4 ppl please") &&
				strings.Contains(b, "[/earlier conversation]") && strings.HasSuffix(b, "where were we") {
				return true
			}
		}
		return false
	})
	hs.say("!dm:test", "@hanz:test", "and then")
	waitFor(t, "a plain reply", func() bool { return contains(hs.bodies(), "!dm:test|neo heard: and then") })

	// The manager ran with the room in its environment, and history holds the conversation.
	b, _ := os.ReadFile(piLog)
	if !strings.Contains(string(b), `"env_room": "!dm:test"`) {
		t.Fatal(string(b))
	}
	turns := d.history.Store.ChatTurns("!dm:test", 50)
	var roles []string
	for _, tr := range turns {
		roles = append(roles, tr.Role)
	}
	if len(turns) < 5 || turns[0].Text != "what's up" {
		t.Fatalf("history: %v %+v", roles, turns[0])
	}
}

// Without a notify.room setting, daemon notices go to the first room neo met, every time.
func TestNotifyRoomFallsBackToTheFirstRoomSeen(t *testing.T) {
	d := &Daemon{rooms: map[string]*room{}}
	for _, id := range []string{"!a", "!b", "!c", "!d", "!e"} {
		d.room(id)
	}
	for range 20 {
		d.mu.Lock()
		first := d.order[0]
		d.mu.Unlock()
		if first != "!a" {
			t.Fatal(first)
		}
	}
	d.room("!b")
	if len(d.order) != 5 {
		t.Fatal("a known room was added twice", d.order)
	}
}

func TestDurableFinishedPush(t *testing.T) {
	report, title := "Cheapest is CA$7,748 for 4.", "Flights to Beijing"
	msg, ok := durableFinishedPush(&tasks.Task{ID: 85, Goal: "Find cheap flights", Title: &title, Status: tasks.Awaiting, Result: &report})
	if !ok || msg.Title != "Finished: Flights to Beijing" || msg.Body != report || msg.Data["task"] != int64(85) {
		t.Fatalf("%+v", msg)
	}
	if _, ok := durableFinishedPush(&tasks.Task{ID: 1, Goal: "x", Status: tasks.Stopped}); ok {
		t.Fatal("pushed a stop")
	}
}
