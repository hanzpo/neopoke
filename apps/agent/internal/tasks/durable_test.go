package tasks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hanzpo/neopoke/apps/agent/internal/db"
	"github.com/hanzpo/neopoke/apps/agent/internal/jev"
)

const readyScreen = "❯ \n  ⏵⏵ bypass permissions on (shift+tab to cycle)"

var testHost = HostConfig{Name: "ec2", Prefix: []string{}, Rex: "rex", WorkRoot: "/home/ubuntu/projects", HookURL: "http://127.0.0.1:7331", Repo: "/opt/neopoke"}

// The IDs the fake gives the first task's window and blocks.
const (
	win1   = "window:01a0001"
	agent1 = "block:01a0002"
	shell1 = "block:01a0003"
	dev1   = "block:01a0004"
)

type rexCall struct {
	args  []string
	input string
}

// fakeRex is the rex CLI: one session, its windows and their blocks.
type fakeRex struct {
	mu      sync.Mutex
	calls   []rexCall
	session bool
	windows map[string][]string
	order   []string
	next    int
	rows    int
	// screens are what successive captures print, scrollback then screen; the last repeats.
	screens []string
	// fail, when set, makes every call fail with it.
	fail error
	// failOnce fails the next call of a command ("block ls") with the error.
	failOnce map[string]error
	// bare are blocks whose shell runs nothing, until something is typed into them.
	bare map[string]bool
}

func newFakeRex(screens []string) *fakeRex {
	if screens == nil {
		screens = []string{readyScreen}
	}
	return &fakeRex{windows: map[string][]string{}, rows: 50, screens: screens, bare: map[string]bool{}}
}

func (f *fakeRex) id(kind string) string {
	f.next++
	return fmt.Sprintf("%s:01a%04d", kind, f.next)
}

// open makes a window with the agent's and the shell's blocks, as a started task has.
func (f *fakeRex) open() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	w := f.id("window")
	f.windows[w] = []string{f.id("block"), f.id("block")}
	f.order = append(f.order, w)
	return w
}

func (f *fakeRex) run(args []string, input string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	verb := args[0]
	if len(args) > 1 && (verb == "session" || verb == "window" || verb == "block" || verb == "api") {
		verb += " " + args[1]
	}
	if f.fail != nil {
		return "", f.fail
	}
	if err := f.failOnce[verb]; err != nil {
		delete(f.failOnce, verb)
		return "", err
	}
	f.calls = append(f.calls, rexCall{append([]string{}, args...), input})
	switch verb {
	case "session inspect":
		if !f.session {
			return "", errors.New(`rex session on mac: Error: session target "neopoke-agent" not found`)
		}
		return `{"session_id":"session:01a0000"}`, nil
	case "new":
		f.session = true
	case "window new":
		w, b := f.id("window"), f.id("block")
		f.windows[w] = []string{b}
		f.order = append(f.order, w)
		return fmt.Sprintf(`{"window_id":%q,"block_ids":[%q],"revision":2}`, w, b), nil
	case "window ls":
		var ws []string
		for _, w := range f.order {
			if _, ok := f.windows[w]; ok {
				ws = append(ws, fmt.Sprintf(`{"window_id":%q}`, w))
			}
		}
		return `{"label":"neopoke-agent","windows":[` + strings.Join(ws, ",") + `]}`, nil
	case "window close":
		delete(f.windows, args[4])
	case "block ls":
		// Listed newest first: Rex.Blocks puts them in creation order itself.
		bs := f.windows[flagValue(args, "-w")]
		var out []string
		for i := len(bs) - 1; i >= 0; i-- {
			out = append(out, fmt.Sprintf(`{"block_id":%q}`, bs[i]))
		}
		return `{"blocks":[` + strings.Join(out, ",") + `]}`, nil
	case "block close":
		for w, bs := range f.windows {
			for i, b := range bs {
				if b == args[4] {
					f.windows[w] = append(bs[:i:i], bs[i+1:]...)
				}
			}
		}
	case "split":
		anchor := flagValue(args, "-b")
		b := f.id("block")
		for w, bs := range f.windows {
			if contains(bs, anchor) {
				f.windows[w] = append(bs, b)
			}
		}
		return fmt.Sprintf(`{"anchor_id":%q,"block_ids":[%q]}`, anchor, b), nil
	case "api call":
		if args[4] == "com.superlogical.terminal.size" {
			return fmt.Sprintf(`{"columns":200,"rows":%d}`, f.rows), nil
		}
		if args[4] == "com.superlogical.terminal.process" {
			var req struct {
				BlockID string `json:"block_id"`
			}
			json.Unmarshal([]byte(args[5]), &req)
			if f.bare[req.BlockID] {
				return `{"child":{"pid":10,"name":"bash"},"foreground":{"pid":10,"name":"bash"}}`, nil
			}
			return `{"child":{"pid":10,"name":"bash"},"foreground":{"pid":20,"name":"claude"}}`, nil
		}
		return "{}", nil
	case "send":
		delete(f.bare, flagValue(args, "-b"))
	case "capture":
		s := f.screens[0]
		if len(f.screens) > 1 {
			f.screens = f.screens[1:]
		}
		return s, nil
	}
	return "", nil
}

// flagValue is the word after flag, or "".
func flagValue(args []string, flag string) string {
	for i := 0; i < len(args)-1; i++ {
		if args[i] == flag {
			return args[i+1]
		}
	}
	return ""
}

func (f *fakeRex) setFail(err error) {
	f.mu.Lock()
	f.fail = err
	f.mu.Unlock()
}

func (f *fakeRex) snapshot() []rexCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]rexCall{}, f.calls...)
}

// find are the calls whose words start with prefix.
func (f *fakeRex) find(prefix string) []rexCall {
	var out []rexCall
	for _, c := range f.snapshot() {
		if j := strings.Join(c.args, " "); j == prefix || strings.HasPrefix(j, prefix+" ") {
			out = append(out, c)
		}
	}
	return out
}

// typed is everything typed or pasted into a block, in order.
func (f *fakeRex) typed(block string) []string {
	var out []string
	for _, c := range f.find("send -s neopoke-agent -b " + block) {
		out = append(out, c.input)
	}
	return out
}

// lastPaste is the last bracketed paste, unwrapped and with its line feeds back.
func (f *fakeRex) lastPaste() string {
	calls := f.find("send")
	for i := len(calls) - 1; i >= 0; i-- {
		if in := calls[i].input; strings.HasPrefix(in, pasteStart) {
			return strings.ReplaceAll(strings.TrimSuffix(strings.TrimPrefix(in, pasteStart), pasteEnd), "\r", "\n")
		}
	}
	return ""
}

type fakeJev struct {
	answer string
	stuck  float64
	err    error
}

func (j *fakeJev) Configured() bool { return true }

func (j *fakeJev) Evaluate(_ context.Context, _ any, q jev.Questions) (*jev.Result, error) {
	if j.err != nil {
		return nil, j.err
	}
	if _, ok := q["waiting"]; ok {
		return &jev.Result{Answers: jev.Answers{"waiting": {Type: "noul", Noul: j.stuck}}}, nil
	}
	p := func(v string) float64 {
		if j.answer == v {
			return 0.9
		}
		return 0.05
	}
	return &jev.Result{Answers: jev.Answers{"state": {
		Type:          "choice",
		Choice:        j.answer,
		Probabilities: map[string]float64{"finished": p("finished"), "needs_hanz": p("needs_hanz"), "continuing": p("continuing")},
		Confidence:    0.9,
	}}, Model: "t", LatencyMs: 1}, nil
}

type blockedCall struct {
	task     *Task
	question string
}

type harness struct {
	store    *Store
	d        *DurableTasks
	rex      *fakeRex
	mu       sync.Mutex
	finished []*Task
	blocked  []blockedCall
}

func (h *harness) counts() (int, int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.finished), len(h.blocked)
}

func setupDurable(t *testing.T, answer string, screens []string, extra func(*DurableOptions)) *harness {
	t.Helper()
	store := newStore(t)
	h := &harness{store: store, rex: newFakeRex(screens)}
	opts := DurableOptions{
		Store: store,
		Hosts: map[string]HostConfig{HostEC2: testHost, HostMac: func() HostConfig { c := testHost; c.Name = "mac"; c.Prefix = []string{"ssh", "mac"}; return c }()},
		Jev:   &fakeJev{answer: answer},
		OnFinished: func(t *Task) {
			h.mu.Lock()
			h.finished = append(h.finished, t)
			h.mu.Unlock()
		},
		OnBlocked: func(t *Task, q string) {
			h.mu.Lock()
			h.blocked = append(h.blocked, blockedCall{t, q})
			h.mu.Unlock()
		},
		Rex:          func(string) RexRunner { return h.rex.run },
		ReadFile:     func(string) ReadFile { return func(string) (string, error) { return "", nil } },
		GH:           func(context.Context, ...string) ([]byte, error) { return nil, errors.New("no gh in tests") },
		Poll:         time.Millisecond,
		ReadyTimeout: 500 * time.Millisecond,
		Settle:       5 * time.Millisecond,
		PasteDelay:   time.Millisecond,
	}
	if extra != nil {
		extra(&opts)
	}
	h.d = NewDurableTasks(opts)
	return h
}

func waitFor(cond func() bool) {
	for i := 0; i < 400 && !cond(); i++ {
		time.Sleep(5 * time.Millisecond)
	}
}

func (h *harness) startDurable(t *testing.T, goal, context, host string) *Task {
	t.Helper()
	task, err := h.store.Create("!r", goal, context, CreateOptions{Kind: Durable, Host: host})
	if err != nil {
		t.Fatal(err)
	}
	h.d.Pump()
	waitFor(func() bool { return Str(h.store.Get(task.ID).Progress) == "Claude is working" })
	if p := Str(h.store.Get(task.ID).Progress); p != "Claude is working" {
		t.Fatalf("task did not start: %q", p)
	}
	return h.store.Get(task.ID)
}

func TestStartsClaudeAnswersTrustPastesGoal(t *testing.T) {
	h := setupDurable(t, "finished", []string{"loading", "Do you trust this folder?\n Yes, I trust this folder\nEnter to confirm", readyScreen}, nil)
	task, _ := h.store.Create("!r", "fix the flaky test", "it's in packages/router", CreateOptions{Kind: Durable})
	if h.store.NextQueued(Ephemeral) != nil {
		t.Fatal("durable tasks are not in the worker queue")
	}
	h.d.Pump()
	waitFor(func() bool { return Str(h.store.Get(task.ID).Progress) == "Claude is working" })
	live := h.store.Get(task.ID)
	if live.Status != Running || Str(live.Window) != win1 || Str(live.Cwd) != "/home/ubuntu/projects" {
		t.Fatalf("live = %+v", live)
	}
	if len(h.rex.find("new neopoke-agent --window home --json")) != 1 {
		t.Fatal("the session is made once")
	}
	if len(h.rex.find("window new -s neopoke-agent task-1 --focus=false --json")) != 1 {
		t.Fatal("one window per task")
	}
	if len(h.rex.find("split -s neopoke-agent -b "+agent1+" --split below --ratio 30 --focus=false --json")) != 1 {
		t.Fatal("the shell goes below the agent's block")
	}
	resized := h.rex.find("api call -s neopoke-agent com.superlogical.terminal.resize")
	if len(resized) != 2 || !strings.Contains(resized[0].args[5], `"columns":200,"rows":50`) {
		t.Fatalf("both blocks get the default size: %+v", resized)
	}
	// Claude goes in the first block by creation order, though block ls lists it last.
	agent := h.rex.typed(agent1)
	if len(agent) < 2 || !strings.HasPrefix(agent[0], "mkdir -p /home/ubuntu/projects && cd /home/ubuntu/projects && claude --dangerously-skip-permissions") {
		t.Fatalf("agent block = %q", agent)
	}
	if !strings.Contains(agent[0], "/durable/"+itoa(task.ID)+"/hook") {
		t.Fatal("hooks point at this task")
	}
	if shell := h.rex.typed(shell1); len(shell) != 1 || shell[0] != "mkdir -p /home/ubuntu/projects && cd /home/ubuntu/projects" {
		t.Fatalf("shell block = %q", shell)
	}
	if len(h.rex.find("send-key -s neopoke-agent -b "+agent1+" down")) != 1 {
		t.Fatal("trust prompt answered")
	}
	paste := agent[len(agent)-1]
	if !strings.HasPrefix(paste, pasteStart) || !strings.HasSuffix(paste, pasteEnd) || strings.Contains(paste, "\n") {
		t.Fatalf("the goal is one bracketed paste, line feeds as carriage returns: %q", paste)
	}
	if !regexp.MustCompile(`(?s)fix the flaky test.*packages/router`).MatchString(h.rex.lastPaste()) {
		t.Fatalf("pasted = %q", h.rex.lastPaste())
	}
	if len(h.rex.find("send-key -s neopoke-agent -b "+agent1+" enter")) != 3 {
		t.Fatal("enter after the command line, the trust answer and the paste")
	}
}

func contains(ss []string, s string) bool {
	for _, x := range ss {
		if x == s {
			return true
		}
	}
	return false
}

func itoa(n int64) string { b, _ := json.Marshal(n); return string(b) }

func TestHooksNeedTokenStopGoesThroughJev(t *testing.T) {
	done := setupDurable(t, "finished", nil, nil)
	task := done.startDurable(t, "g", "", "")
	token := Str(task.HookToken)
	if done.d.Hook(task.ID, "wrong", HookBody{HookEventName: "Stop"}) {
		t.Fatal("wrong token accepted")
	}
	if !done.d.Hook(task.ID, token, HookBody{HookEventName: "SessionStart", SessionID: "s1", TranscriptPath: "/x.jsonl"}) {
		t.Fatal("SessionStart refused")
	}
	if Str(done.store.Get(task.ID).AgentSession) != "s1" {
		t.Fatal("claude_session not stored")
	}
	done.d.Hook(task.ID, token, HookBody{HookEventName: "Stop", LastAssistantMessage: "All tests pass."})
	waitFor(func() bool { return done.store.Get(task.ID).Status == Awaiting })
	if done.store.Get(task.ID).Status != Awaiting {
		t.Fatal("finishing a turn waits for Hanz, it is not done")
	}
	waitFor(func() bool { f, _ := done.counts(); return f >= 1 })
	time.Sleep(30 * time.Millisecond)
	if f, _ := done.counts(); f != 1 {
		t.Fatalf("finished = %d", f)
	}
	// Hanz types a follow-up in the window: back to running.
	done.d.Hook(task.ID, token, HookBody{HookEventName: "UserPromptSubmit"})
	if done.store.Get(task.ID).Status != Running {
		t.Fatal("not running after UserPromptSubmit")
	}

	ask := setupDurable(t, "needs_hanz", nil, nil)
	u := ask.startDurable(t, "g", "", "")
	ask.d.Hook(u.ID, Str(u.HookToken), HookBody{HookEventName: "Stop", LastAssistantMessage: "Which branch should I use?"})
	waitFor(func() bool { return ask.store.Get(u.ID).Status == Blocked })
	if ask.store.Get(u.ID).Status != Blocked {
		t.Fatal("not blocked")
	}
	// The status changes just before OnBlocked runs.
	waitFor(func() bool { _, b := ask.counts(); return b > 0 })
	ask.mu.Lock()
	q := ask.blocked[0].question
	ask.mu.Unlock()
	if q != "Which branch should I use?" {
		t.Fatalf("question = %q", q)
	}
	msg, err := ask.d.Message(u.ID, "use main", nil)
	if err != nil || !strings.Contains(msg, "sent to Claude") {
		t.Fatalf("message = %q, %v", msg, err)
	}
	if ask.store.Get(u.ID).Status != Running {
		t.Fatal("not running after the answer")
	}
}

func TestAwaitingTaskLeftADayIsRaisedOnceNeverClosed(t *testing.T) {
	var mu sync.Mutex
	var stale []int64
	h := setupDurable(t, "finished", nil, func(o *DurableOptions) {
		o.OnStale = func(t *Task) { mu.Lock(); stale = append(stale, t.ID); mu.Unlock() }
	})
	task := h.startDurable(t, "g", "", "")
	h.d.Hook(task.ID, Str(task.HookToken), HookBody{HookEventName: "Stop", LastAssistantMessage: "Done."})
	waitFor(func() bool { return h.store.Get(task.ID).Status == Awaiting })
	later := time.Now().Add(25 * time.Hour)
	h.d.Tick(later)
	h.d.Tick(later.Add(time.Minute))
	mu.Lock()
	defer mu.Unlock()
	if len(stale) != 1 || stale[0] != task.ID {
		t.Fatalf("stale = %v", stale)
	}
	now := h.store.Get(task.ID)
	if now.Status != Awaiting || now.Window == nil {
		t.Fatalf("now = %+v", now)
	}
	if !strings.HasPrefix(Str(now.Progress), "Waiting a day for instructions; asked whether to close it") {
		t.Fatalf("progress = %q", Str(now.Progress))
	}
}

func TestBackgroundWorkNeverAnnouncesAStop(t *testing.T) {
	// Long enough that "Claude resumes before the stop settles" holds under -race on a
	// slow runner; the default 5ms is shorter than the gap between two Hook calls there.
	h := setupDurable(t, "finished", nil, func(o *DurableOptions) { o.Settle = 150 * time.Millisecond })
	task := h.startDurable(t, "research", "", "")
	tok := Str(task.HookToken)
	h.d.Hook(task.ID, tok, HookBody{HookEventName: "SubagentStart", AgentID: "a1"})
	h.d.Hook(task.ID, tok, HookBody{HookEventName: "Stop", LastAssistantMessage: "Research agents are running."})
	time.Sleep(30 * time.Millisecond)
	if s := h.store.Get(task.ID); s.Status != Running || !strings.Contains(Str(s.Progress), "1 background agent") {
		t.Fatalf("task = %s %q", s.Status, Str(s.Progress))
	}
	h.d.Hook(task.ID, tok, HookBody{HookEventName: "SubagentStop", AgentID: "a1"})
	// Claude stops, then resumes on its own before the stop settles: nothing is announced.
	h.d.Hook(task.ID, tok, HookBody{HookEventName: "Stop", LastAssistantMessage: "The research is done."})
	h.d.Hook(task.ID, tok, HookBody{HookEventName: "UserPromptSubmit"})
	time.Sleep(30 * time.Millisecond)
	if h.store.Get(task.ID).Status != Running {
		t.Fatal("not running")
	}
	if f, b := h.counts(); f+b != 0 {
		t.Fatalf("announced %d+%d", f, b)
	}
	// The real stop settles and is announced once.
	h.d.Hook(task.ID, tok, HookBody{HookEventName: "Stop", LastAssistantMessage: "Report written."})
	waitFor(func() bool { return h.store.Get(task.ID).Status == Awaiting })
	// The status is written just before the callback runs: wait for the callback too.
	waitFor(func() bool { f, _ := h.counts(); return f >= 1 })
	time.Sleep(30 * time.Millisecond)
	if f, _ := h.counts(); f != 1 {
		t.Fatalf("finished = %d", f)
	}

	c := setupDurable(t, "continuing", nil, nil)
	u := c.startDurable(t, "build", "", "")
	c.d.Hook(u.ID, Str(u.HookToken), HookBody{HookEventName: "Stop", LastAssistantMessage: "The report is being written now."})
	time.Sleep(30 * time.Millisecond)
	if s := c.store.Get(u.ID); s.Status != Running || Str(s.Progress) != "Continuing in the background" {
		t.Fatalf("task = %s %q", s.Status, Str(s.Progress))
	}
}

func TestHelperAgentsAndClosedDialogsDoNotHideAStop(t *testing.T) {
	h := setupDurable(t, "finished", nil, nil)
	task := h.startDurable(t, "g", "", "")
	tok := Str(task.HookToken)
	h.d.Hook(task.ID, tok, HookBody{HookEventName: "Stop", LastAssistantMessage: "Done."})
	// Sent about 2s after a turn that used tools, with no SubagentStart before it.
	h.d.Hook(task.ID, tok, HookBody{HookEventName: "SubagentStop", AgentID: "helper"})
	h.d.Hook(task.ID, tok, HookBody{HookEventName: "Notification", NotificationType: "elicitation_complete"})
	waitFor(func() bool { return h.store.Get(task.ID).Status == Awaiting })
	if h.store.Get(task.ID).Status != Awaiting {
		t.Fatal("not awaiting")
	}
	waitFor(func() bool { f, _ := h.counts(); return f >= 1 })
	time.Sleep(30 * time.Millisecond)
	if f, b := h.counts(); f != 1 || b != 0 {
		t.Fatalf("finished %d blocked %d", f, b)
	}
}

func TestNotificationNeedingHanzBlocks(t *testing.T) {
	h := setupDurable(t, "finished", nil, nil)
	task := h.startDurable(t, "g", "", "")
	h.d.Hook(task.ID, Str(task.HookToken), HookBody{HookEventName: "Notification", NotificationType: "permission_prompt"})
	if h.store.Get(task.ID).Status != Blocked {
		t.Fatal("not blocked")
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.blocked) != 1 || h.blocked[0].question != "Claude is waiting for input" {
		t.Fatalf("blocked = %+v", h.blocked)
	}
}

func TestLostSettleTimerIsAnnouncedByWatchdog(t *testing.T) {
	transcript := `{"type":"assistant","message":{"model":"m","content":[{"type":"text","text":"Should I fix it?"}]}}`
	h := setupDurable(t, "needs_hanz", nil, func(o *DurableOptions) {
		o.ReadFile = func(string) ReadFile { return func(string) (string, error) { return transcript, nil } }
	})
	task, _ := h.store.Create("!r", "g", "", CreateOptions{Kind: Durable})
	w, tr, at := h.rex.open(), "/t.jsonl", db.ISO(time.Now().Add(-120*time.Second))
	h.store.SetDurable(task.ID, DurableFields{Window: &w, Transcript: &tr, LastHookAt: &at})
	h.store.SetStatus(task.ID, Running, StatusFields{Progress: "Wrapping up"})
	h.d.Tick(time.Now())
	waitFor(func() bool { return h.store.Get(task.ID).Status == Blocked })
	if h.store.Get(task.ID).Status != Blocked {
		t.Fatal("not blocked")
	}
	waitFor(func() bool { _, b := h.counts(); return b >= 1 })
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.blocked[0].question != "Should I fix it?" {
		t.Fatalf("question = %q", h.blocked[0].question)
	}
}

func TestWatchdogAsksJevAboutAQuietSession(t *testing.T) {
	h := setupDurable(t, "finished", []string{"line\nDo you want to proceed?\n❯ 1. Yes"}, nil)
	h.d.d.Jev = &fakeJev{stuck: 0.9}
	task, _ := h.store.Create("!r", "g", "", CreateOptions{Kind: Durable})
	w, at := h.rex.open(), db.ISO(time.Now().Add(-2*time.Hour))
	h.store.SetDurable(task.ID, DurableFields{Window: &w, LastHookAt: &at})
	h.store.SetStatus(task.ID, Running, StatusFields{Progress: "Claude is working"})
	now := time.Now()
	h.d.Tick(now)
	got := h.store.Get(task.ID)
	if got.Status != Blocked {
		t.Fatalf("status = %s", got.Status)
	}
	if Str(got.LastHookAt) != db.ISO(now) {
		t.Fatal("last_hook_at not bumped")
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.blocked[0].question != "Claude looks stuck at a prompt:\nline\nDo you want to proceed?\n❯ 1. Yes" {
		t.Fatalf("question = %q", h.blocked[0].question)
	}
}

func TestCloseKillsWindowAdoptFailsGoneWindows(t *testing.T) {
	h := setupDurable(t, "finished", nil, nil)
	task := h.startDurable(t, "g", "", "")
	h.d.Hook(task.ID, Str(task.HookToken), HookBody{HookEventName: "Stop", LastAssistantMessage: "Done."})
	waitFor(func() bool { return h.store.Get(task.ID).Status == Awaiting })
	if h.store.Get(task.ID).Status != Awaiting {
		t.Fatal("not awaiting")
	}
	h.d.Close(task.ID)
	if len(h.rex.find("window close -s neopoke-agent "+win1)) != 1 {
		t.Fatal("the window is closed")
	}
	if got := h.store.Get(task.ID); got.Window != nil || got.Status != Done {
		t.Fatalf("got = %+v", got)
	}

	u, _ := h.store.Create("!r", "g2", "", CreateOptions{Kind: Durable})
	w := "window:01a9999"
	h.store.SetDurable(u.ID, DurableFields{Window: &w})
	h.store.SetStatus(u.ID, Running, StatusFields{})
	h.d.Adopt()
	if h.store.Get(u.ID).Status != Failed {
		t.Fatal("not failed")
	}
	if n := h.store.FailOrphans("restart"); n != 0 {
		t.Fatal("durable tasks are not orphaned by a restart")
	}
}

func TestAdoptKeepsLiveWindowsAndSkipsAnUnreachableMac(t *testing.T) {
	h := setupDurable(t, "finished", nil, nil)
	mk := func(host, window, status string) *Task {
		task, _ := h.store.Create("!r", "g", "", CreateOptions{Kind: Durable, Host: host})
		h.store.SetDurable(task.ID, DurableFields{Window: &window})
		h.store.SetStatus(task.ID, Running, StatusFields{})
		h.store.SetStatus(task.ID, status, StatusFields{})
		return task
	}
	kept := mk(HostEC2, h.rex.open(), Running)
	gone := mk(HostEC2, "window:01a9997", Awaiting)
	mac := mk(HostMac, "window:01a9998", Running)
	h.d.d.Rex = func(host string) RexRunner {
		if host == HostMac {
			return func([]string, string) (string, error) { return "", errors.New("ssh: Operation timed out") }
		}
		return h.rex.run
	}
	h.d.Adopt()
	if h.store.Get(kept.ID).Status != Running {
		t.Fatal("live window dropped")
	}
	if g := h.store.Get(gone.ID); g.Status != Done || Str(g.Progress) != "window gone" {
		t.Fatalf("awaiting with no window = %+v", g)
	}
	if m := h.store.Get(mac.ID); m.Status != Running || Str(m.Window) != "window:01a9998" {
		t.Fatal("an unreachable Mac is not a lost window")
	}
}

func TestStoreAddsDurableColumnsToAnExistingTable(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	d, err := db.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec("create table tasks (id integer primary key autoincrement, room_id text not null, goal text not null, context text, status text not null default 'queued', created_at text, started_at text, finished_at text, result text, error text, progress text)"); err != nil {
		t.Fatal(err)
	}
	d.Exec("insert into tasks (room_id, goal, created_at) values ('!r', 'old', '2026-01-01T00:00:00.000Z')")
	d.Close()
	d, _ = db.Open(path)
	defer d.Close()
	s, err := NewStore(d)
	if err != nil {
		t.Fatal(err)
	}
	if s.Get(1).Kind != Ephemeral {
		t.Fatal("old row kind")
	}
	nt, err := s.Create("!r", "new", "", CreateOptions{Kind: Durable, Host: HostMac})
	if err != nil {
		t.Fatalf("create on the old table: %v", err)
	}
	if Str(nt.Host) != HostMac {
		t.Fatal("host")
	}

	// A database from the tmux days: its window column is renamed and terminal dropped.
	path = filepath.Join(t.TempDir(), "tmux.db")
	d2, _ := db.Open(path)
	defer d2.Close()
	if _, err := d2.Exec("create table tasks (id integer primary key autoincrement, room_id text not null, goal text not null, context text, status text not null default 'queued', created_at text, started_at text, finished_at text, result text, error text, progress text, kind text not null default 'ephemeral', host text, tmux text, terminal text)"); err != nil {
		t.Fatal(err)
	}
	d2.Exec("insert into tasks (room_id, goal, kind, tmux, terminal) values ('!r', 'old', 'durable', 'window:01a0001', 'rex')")
	s2, err := NewStore(d2)
	if err != nil {
		t.Fatal(err)
	}
	if Str(s2.Get(1).Window) != "window:01a0001" {
		t.Fatalf("window = %q", Str(s2.Get(1).Window))
	}
}

func TestHelpersScreenStatesPathQuotingHookSettings(t *testing.T) {
	if ScreenState(readyScreen) != ScreenReady || ScreenState("Yes, I trust this folder\nEnter to confirm") != ScreenTrust ||
		ScreenState("Try it?\nEnter to confirm") != ScreenDialog || ScreenState("loading") != ScreenStarting {
		t.Fatal("screen states")
	}
	if got := ShPath("~/projects/my repo"); got != "~/'projects/my repo'" {
		t.Fatalf("ShPath = %q", got)
	}
	if ShPath("~") != "~" || ShPath("/a b") != "'/a b'" || ShPath("/a/b") != "/a/b" {
		t.Fatal("ShPath")
	}
	raw := HookSettings(Launch{Base: "http://h", TaskID: 7, Token: "tok"})
	var s struct {
		DisableAllHooks *bool `json:"disableAllHooks"`
		Hooks           map[string][]struct {
			Hooks []struct {
				Type    string `json:"type"`
				Command string `json:"command"`
				Timeout int    `json:"timeout"`
			} `json:"hooks"`
		} `json:"hooks"`
		StatusLine *struct{ Command string } `json:"statusLine"`
	}
	if err := json.Unmarshal([]byte(raw), &s); err != nil {
		t.Fatal(err)
	}
	if s.DisableAllHooks == nil || *s.DisableAllHooks {
		t.Fatal("a user-level disableAllHooks must not silence task hooks")
	}
	if !regexp.MustCompile(`x-neopoke-hook:tok .*http://h/durable/7/hook$`).MatchString(s.Hooks["Stop"][0].Hooks[0].Command) {
		t.Fatal("stop hook command")
	}
	if strings.Contains(raw, "'") {
		t.Fatal("safe inside single quotes")
	}
	if s.StatusLine != nil {
		t.Fatal("no status line without a repo")
	}
	if err := json.Unmarshal([]byte(HookSettings(Launch{Base: "http://h", TaskID: 7, Token: "tok", Repo: "/opt/neopoke"})), &s); err != nil {
		t.Fatal(err)
	}
	if s.StatusLine.Command != "/opt/neopoke/apps/agent/scripts/claude-statusline.sh http://h 7 tok" {
		t.Fatalf("status line = %q", s.StatusLine.Command)
	}
	// Byte for byte what JSON.stringify gave.
	want := `{"disableAllHooks":false,"hooks":{"SessionStart":[{"hooks":[{"type":"command","command":"curl -s -m 10 -o /dev/null -X POST -H content-type:application/json -H x-neopoke-hook:tok --data-binary @- http://h/durable/7/hook","timeout":15}]}],"UserPromptSubmit":[{"hooks":[{"type":"command","command":"curl -s -m 10 -o /dev/null -X POST -H content-type:application/json -H x-neopoke-hook:tok --data-binary @- http://h/durable/7/hook","timeout":15}]}],"Stop":[{"hooks":[{"type":"command","command":"curl -s -m 10 -o /dev/null -X POST -H content-type:application/json -H x-neopoke-hook:tok --data-binary @- http://h/durable/7/hook","timeout":15}]}],"Notification":[{"hooks":[{"type":"command","command":"curl -s -m 10 -o /dev/null -X POST -H content-type:application/json -H x-neopoke-hook:tok --data-binary @- http://h/durable/7/hook","timeout":15}]}],"SubagentStart":[{"hooks":[{"type":"command","command":"curl -s -m 10 -o /dev/null -X POST -H content-type:application/json -H x-neopoke-hook:tok --data-binary @- http://h/durable/7/hook","timeout":15}]}],"SubagentStop":[{"hooks":[{"type":"command","command":"curl -s -m 10 -o /dev/null -X POST -H content-type:application/json -H x-neopoke-hook:tok --data-binary @- http://h/durable/7/hook","timeout":15}]}]},"statusLine":{"type":"command","command":"/opt/neopoke/apps/agent/scripts/claude-statusline.sh http://h 7 tok"}}`
	if got := HookSettings(Launch{Base: "http://h", TaskID: 7, Token: "tok", Repo: "/opt/neopoke"}); got != want {
		t.Fatalf("hook settings =\n%s", got)
	}
}

func TestFirstPromptAndAttach(t *testing.T) {
	ctx := "ctx"
	got := FirstPrompt(&Task{ID: 3, Goal: "g", Context: &ctx})
	want := "g\n\nContext from the conversation:\nctx\n\nYou are durable task #3, started by neo (Hanz's assistant) from his chat. Hanz may attach to this terminal or send follow-ups through neo.\nWhen you are done, say so plainly with a short summary. If you need anything only Hanz can give (a decision, access, a credential), ask him directly and stop."
	if got != want {
		t.Fatalf("first prompt = %q", got)
	}
	if !strings.HasPrefix(FirstPrompt(&Task{ID: 3, Goal: "g"}), "g\n\n\nYou are durable task #3") {
		t.Fatal("no context keeps the empty line")
	}
	mac, w := HostMac, "window:01a0001"
	if got := AttachCommand(&Task{ID: 4, Host: &mac, Window: &w}); got != `rex do session.select session_id="$(rex session inspect neopoke-agent --json | jq -r .session_id)" window_id=window:01a0001` {
		t.Fatalf("mac attach = %s", got)
	}
	if got := AttachCommand(&Task{ID: 4}); got != `rex do session.select session_id="$(rex -S neopoke session inspect neopoke-agent --json | jq -r .session_id)"` {
		t.Fatalf("a queued ec2 task has no window yet: %s", got)
	}
}

func TestTitlesAITitleShortPromptsCleanedOutput(t *testing.T) {
	jsonl := strings.Join([]string{
		`{"type":"user","message":{"content":"x"}}`,
		`{"type":"ai-title","aiTitle":"First guess"}`,
		"not json",
		`{"type":"ai-title","aiTitle":"Market analysis for international students app"}`,
	}, "\n")
	if AITitle(jsonl) != "Market analysis for international students app" {
		t.Fatal("the newest title wins")
	}
	if AITitle(`{"type":"user"}`) != "" {
		t.Fatal("no title")
	}
	if got := PromptAsTitle("find the due date for econ 371 a3."); got != "Find the due date for econ 371 a3" {
		t.Fatalf("PromptAsTitle = %q", got)
	}
	if PromptAsTitle(strings.Repeat("x", 51)) != "" {
		t.Fatal("long prompts get a generated title")
	}
	if got := CleanTitle("\n  Title: \"Fix the flaky swejobs test.\"\nmore"); got != "Fix the flaky swejobs test" {
		t.Fatalf("CleanTitle = %q", got)
	}
	if CleanTitle("   ") != "" {
		t.Fatal("blank")
	}

	h := setupDurable(t, "finished", nil, func(o *DurableOptions) {
		o.ReadFile = func(string) ReadFile { return func(string) (string, error) { return jsonl, nil } }
	})
	task, _ := h.store.Create("!r", strings.Repeat("a long goal ", 10), "", CreateOptions{Kind: Durable})
	tr := "/t.jsonl"
	h.store.SetDurable(task.ID, DurableFields{Transcript: &tr})
	h.store.SetTitle(task.ID, "Generated title", false)
	h.d.RefreshTitle(task.ID)
	if Str(h.store.Get(task.ID).Title) != "Market analysis for international students app" {
		t.Fatal("Claude's title replaces a generated one")
	}
	h.store.SetTitle(task.ID, "Late generated", true)
	if Str(h.store.Get(task.ID).Title) != "Market analysis for international students app" {
		t.Fatal("a late generated title never clobbers it")
	}
}

func TestHostLossAsleepStaysQuietRejectedKeyAnnouncesOnce(t *testing.T) {
	var mu sync.Mutex
	var lost []string
	h := setupDurable(t, "finished", nil, func(o *DurableOptions) {
		o.OnHostLost = func(t *Task, note string) { mu.Lock(); lost = append(lost, note); mu.Unlock() }
	})
	nLost := func() int { mu.Lock(); defer mu.Unlock(); return len(lost) }
	task, _ := h.store.Create("!r", "g", "", CreateOptions{Kind: Durable, Host: HostMac})
	idle := func() {
		waitFor(func() bool { h.d.mu.Lock(); defer h.d.mu.Unlock(); return len(h.d.starting) == 0 })
	}

	// The Mac is asleep: time out, wait, and never announce.
	h.rex.setFail(errors.New("rex session on mac: Operation timed out"))
	h.d.Pump()
	waitFor(func() bool { return strings.HasPrefix(Str(h.store.Get(task.ID).Progress), "waiting for mac:") })
	idle()
	if h.store.Get(task.ID).Status != Queued {
		t.Fatal("an offline host keeps the task queued")
	}
	if nLost() != 0 {
		t.Fatal("no announcement while the host is merely unreachable")
	}
	h.d.Pump()
	idle()
	if nLost() != 0 {
		t.Fatal("announced")
	}

	// The key is rejected: announce once per distinct cause, keep retrying quietly.
	h.rex.setFail(errors.New("rex session on mac: hanzp@hanzs-macbook-pro: Permission denied (publickey,password,keyboard-interactive)."))
	h.d.Pump()
	waitFor(func() bool { return nLost() == 1 })
	idle()
	mu.Lock()
	first := lost[0]
	mu.Unlock()
	if !regexp.MustCompile(`^waiting for mac: .*Permission denied`).MatchString(first) {
		t.Fatalf("note = %q", first)
	}
	if h.store.Get(task.ID).Status != Queued {
		t.Fatal("still queued, so it starts on its own once fixed")
	}
	h.d.Pump()
	idle()
	if nLost() != 1 {
		t.Fatal("no repeat while the cause does not change")
	}
}

func TestLinkDropMidStartRequeues(t *testing.T) {
	h := setupDurable(t, "finished", nil, nil)
	// A Mac waking from sleep: the window opens, then one SSH call hangs past HostRun's timeout.
	h.rex.failOnce = map[string]error{"block ls": errors.New("rex block on mac: exit null")}
	task, _ := h.store.Create("!r", "g", "", CreateOptions{Kind: Durable, Host: HostMac})
	h.d.Pump()
	waitFor(func() bool {
		return Str(h.store.Get(task.ID).Progress) == "waiting for mac: rex block on mac: exit null"
	})
	got := h.store.Get(task.ID)
	if got.Status != Queued || Str(got.Window) != "" || Str(got.Progress) != "waiting for mac: rex block on mac: exit null" {
		t.Fatalf("a dropped link requeues the task: %+v", got)
	}
	if len(h.rex.find("window close -s neopoke-agent "+win1)) != 1 {
		t.Fatal("the half-built window is closed")
	}
	waitFor(func() bool { h.d.mu.Lock(); defer h.d.mu.Unlock(); return len(h.d.starting) == 0 })
	h.d.Pump()
	waitFor(func() bool { return Str(h.store.Get(task.ID).Progress) == "Claude is working" })
	if got := h.store.Get(task.ID); got.Status != Running || !strings.HasPrefix(Str(got.Window), "window:") {
		t.Fatalf("the next tick starts it: %+v", got)
	}
	if n, _ := h.counts(); n != 0 {
		t.Fatal("never reported as finished")
	}
}

func TestTransientHostError(t *testing.T) {
	for msg, want := range map[string]bool{
		"rex block on mac: exit null": true,
		"rex split on mac: exit 255":  true,
		"rex window on mac: ssh: connect to host 100.1.2.3 port 22: Operation timed out": true,
		"rex send on mac: Connection closed by 100.1.2.3 port 22":                        true,
		"rex capture on mac: client_loop: send disconnect: Broken pipe":                  true,
		"rex block on mac: the Rex server is not running":                                true,
		"rex block on mac: exit 1":                                                       false,
		"rex block on mac: Error: window target \"window:01a9\" not found":               false,
		"codex is not installed on mac":                                                  false,
		"Codex did not reach its prompt within the startup timeout":                      false,
		"rex session on mac: hanzp@mac: Permission denied (publickey).":                  false,
	} {
		if got := TransientHostError(msg); got != want {
			t.Errorf("TransientHostError(%q) = %v, want %v", msg, got, want)
		}
	}
}

func TestPermanentHostErrorAndHint(t *testing.T) {
	for _, permanent := range []string{
		"rex session on mac: hanzp@hanzs-macbook-pro: Permission denied (publickey,password,keyboard-interactive).",
		"rex session on ec2: sudo: /usr/bin/rex: command not found",
		"ssh: /Users/hanzp/.ssh/known_hosts: No such file or directory",
		"ssh: REMOTE HOST IDENTIFICATION HAS CHANGED!",
		"Host key verification failed.",
	} {
		if !PermanentHostError(permanent) {
			t.Errorf("not permanent: %s", permanent)
		}
	}
	for in, want := range map[string]string{
		"x: Permission denied (publickey)":       "the host rejected the server's SSH key",
		"rex: command not found":                 "neopoke's remote command is missing there",
		"x: No such file or directory":           "neopoke's remote command is missing there",
		"Host key verification failed.":          "the host's SSH host key changed",
		"REMOTE HOST IDENTIFICATION HAS CHANGED": "",
	} {
		if got := HostLostHint(in); got != want {
			t.Errorf("HostLostHint(%q) = %q, want %q", in, got, want)
		}
	}
	for _, transient := range []string{
		"Operation timed out",
		"Connection refused",
		"Could not resolve hostname",
		"kex_exchange_identification: read: reset",
		"No route to host",
	} {
		if PermanentHostError(transient) || HostLostHint(transient) != "" {
			t.Errorf("not transient: %s", transient)
		}
	}
}

func TestPicturesEC2OpensDaemonCopyMacGetsItsOwn(t *testing.T) {
	id := "0b7e5c9e-1111-4222-8333-444455556666.png"
	local := "/home/neo/.neopoke/workspace/chat-media/" + id
	var mu sync.Mutex
	var uploads []string
	h := setupDurable(t, "finished", nil, func(o *DurableOptions) {
		o.Picture = func(pid string) ([]byte, string, bool) {
			if pid == id {
				return []byte("png"), local, true
			}
			return nil, "", false
		}
		o.Upload = func(host, name string, _ []byte) (string, error) {
			mu.Lock()
			uploads = append(uploads, host+":"+name)
			mu.Unlock()
			return "/Users/hanz/.cache/neopoke/pictures/" + name, nil
		}
	})
	pasted := h.rex.lastPaste
	live := func(host string) *Task {
		task, _ := h.store.Create("!r", "g", "", CreateOptions{Kind: Durable, Host: host})
		w := h.rex.open()
		h.store.SetDurable(task.ID, DurableFields{Window: &w})
		h.store.SetStatus(task.ID, Running, StatusFields{})
		return task
	}
	ec2 := live(HostEC2)
	if _, err := h.d.Message(ec2.ID, "what's wrong here?", []Picture{{Path: local}}); err != nil {
		t.Fatal(err)
	}
	if got := pasted(); got != "what's wrong here?\n[Picture: "+local+"]" {
		t.Fatalf("pasted = %q", got)
	}
	if len(uploads) != 0 {
		t.Fatal("ec2 uploaded")
	}

	mac := live(HostMac)
	h.d.Message(mac.ID, "", []Picture{{Path: local}})
	if got := pasted(); got != "[Picture: /Users/hanz/.cache/neopoke/pictures/"+id+"]" {
		t.Fatalf("a picture needs no words: %q", got)
	}
	// neo forwarding a picture it was sent: the path in its own text is copied too.
	h.d.Message(mac.ID, "see [Picture: "+local+"]", nil)
	if !strings.HasPrefix(pasted(), "see [Picture: /Users/hanz") {
		t.Fatalf("pasted = %q", pasted())
	}
	mu.Lock()
	defer mu.Unlock()
	if strings.Join(uploads, ",") != "mac:"+id+",mac:"+id {
		t.Fatalf("uploads = %v", uploads)
	}
}

func TestMessageStopShellDevCapture(t *testing.T) {
	h := setupDurable(t, "finished", nil, nil)
	queued, _ := h.store.Create("!r", "g", "", CreateOptions{Kind: Durable})
	if msg, _ := h.d.Message(queued.ID, "hi", nil); msg != "task #1 has no live window" {
		t.Fatalf("msg = %q", msg)
	}
	w := h.rex.open()
	h.store.SetDurable(queued.ID, DurableFields{Window: &w})
	if msg, _ := h.d.Message(queued.ID, "hi", nil); msg != "task #1 has not started yet" {
		t.Fatalf("msg = %q", msg)
	}
	h.store.SetStatus(queued.ID, Running, StatusFields{})
	if msg, _ := h.d.Shell(queued.ID, "ls"); msg != "running in task #1's shell" {
		t.Fatalf("shell = %q", msg)
	}
	if msg, _ := h.d.Dev(queued.ID, "npm run dev"); msg != "dev pane running `npm run dev` for task #1" {
		t.Fatalf("dev = %q", msg)
	}
	if msg, _ := h.d.Dev(queued.ID, ""); msg != "dev pane stopped for task #1" {
		t.Fatalf("dev stop = %q", msg)
	}
	screen, err := h.d.Capture(queued.ID, 0, 0)
	if err != nil || screen != readyScreen+"\n" {
		t.Fatalf("capture = %q %v", screen, err)
	}
	if s, _ := h.d.Capture(queued.ID, 2, 10); s != "" {
		t.Fatal("no third block, no screen")
	}
	if msg, _ := h.d.Stop(queued.ID); msg != "interrupted Claude in task #1; the window is still open (close_task to remove it)" {
		t.Fatalf("stop = %q", msg)
	}
	if h.store.Get(queued.ID).Status != Stopped {
		t.Fatal("not stopped")
	}
	// Shell: typed into the second block by creation order; dev: beside it, in the task's directory.
	if got := h.rex.typed(shell1); len(got) != 1 || got[0] != "ls" {
		t.Fatalf("shell = %q", got)
	}
	if len(h.rex.find("split -s neopoke-agent -b "+shell1+" --split right --ratio 50 --focus=false --json")) != 1 {
		t.Fatal("the dev block goes beside the shell")
	}
	if got := h.rex.typed(dev1); len(got) != 1 || got[0] != "mkdir -p /home/ubuntu/projects && cd /home/ubuntu/projects && npm run dev" {
		t.Fatalf("dev = %q", got)
	}
	if len(h.rex.find("block close -s neopoke-agent "+dev1)) != 1 {
		t.Fatal("the dev block is closed")
	}
	if len(h.rex.find("send-key -s neopoke-agent -b "+agent1+" escape")) != 1 {
		t.Fatal("stop presses escape in the agent's block")
	}
	if msg, _ := h.d.Stop(99); msg != "no task #99" {
		t.Fatal(msg)
	}
	q2, _ := h.store.Create("!r", "g", "", CreateOptions{Kind: Durable})
	if msg, _ := h.d.Stop(q2.ID); msg != "task #2 removed from queue" {
		t.Fatal(msg)
	}
	if h.d.Close(99) != "no task #99" {
		t.Fatal("close missing")
	}
}

func TestTranscriptPictureMarkersBecomeImages(t *testing.T) {
	id := "0b7e5c9e-1111-4222-8333-444455556666.jpg"
	line := `{"type":"user","timestamp":"t","message":{"role":"user","content":"fix this layout\n[Picture: /x/chat-media/` + id + `]"}}`
	out := ParseTranscript(line)
	if out[0].Text != "fix this layout" || len(out[0].Images) != 1 || out[0].Images[0] != id {
		t.Fatalf("out = %+v", out)
	}
	only := ParseTranscript(`{"type":"user","timestamp":"t","message":{"role":"user","content":"[Picture: ~/.cache/neopoke/pictures/` + id + `]"}}`)
	if only[0].Text != "" || len(only[0].Images) != 1 || only[0].Images[0] != id {
		t.Fatalf("only = %+v", only)
	}
}

func TestTranscriptCompactSummaryIsItsOwnKind(t *testing.T) {
	out := ParseTranscript(`{"type":"user","isCompactSummary":true,"isVisibleInTranscriptOnly":true,"timestamp":"t","message":{"role":"user","content":"This session is being continued…\nSummary: x"}}`)
	if len(out) != 1 || out[0].Kind != "compact" || out[0].Role != "user" || out[0].Text != "This session is being continued…\nSummary: x" {
		t.Fatalf("out = %+v", out)
	}
}

// From board.test.ts: the transcript parser behind the board.
func TestTranscriptMessagesToolsResultsSkippingMeta(t *testing.T) {
	lines := []string{
		`{"type":"user","timestamp":"t1","message":{"role":"user","content":"fix it"}}`,
		`{"type":"assistant","timestamp":"t2","message":{"model":"claude-opus-5-5","content":[{"type":"text","text":"On it."},{"type":"tool_use","name":"Bash","input":{"command":"ls"}}]}}`,
		`{"type":"user","timestamp":"t3","message":{"content":[{"type":"tool_result","content":[{"type":"text","text":"a.ts"}]}]}}`,
		`{"type":"user","isMeta":true,"message":{"content":"<system>"}}`,
		`{"type":"assistant","message":{"model":"<synthetic>","content":[{"type":"text","text":"No response requested."}]}}`,
		`{"type":"summary","summary":"x"}`,
	}
	out := ParseTranscript(strings.Join(lines, "\n") + "\nnot json\nnull\n")
	want := [][4]string{
		{"user", "text", "fix it", ""},
		{"assistant", "text", "On it.", "claude-opus-5-5"},
		{"assistant", "tool", `Bash {"command":"ls"}`, "claude-opus-5-5"},
		{"user", "result", "a.ts", ""},
		{"assistant", "text", "No response requested.", ""},
	}
	if len(out) != len(want) {
		t.Fatalf("out = %+v", out)
	}
	for i, w := range want {
		if got := [4]string{out[i].Role, out[i].Kind, out[i].Text, out[i].Model}; got != w {
			t.Errorf("entry %d = %v, want %v", i, got, w)
		}
	}
	b, _ := json.Marshal(out[0])
	if string(b) != `{"ts":"t1","role":"user","kind":"text","text":"fix it"}` {
		t.Fatalf("json = %s", b)
	}
	b, _ = json.Marshal(out[4])
	if string(b) != `{"ts":null,"role":"assistant","kind":"text","text":"No response requested."}` {
		t.Fatalf("json = %s", b)
	}
}

func TestTranscriptToolInputKeepsJSOrderAndClips(t *testing.T) {
	line := `{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Edit","input":{"z":1.50,"a":"<b>&é ","n":1e21,"m":1e-7,"nested":[true,null,{"k":"v"}]}},{"type":"thinking","thinking":"` + strings.Repeat("t", 2001) + `"},{"type":"tool_use","name":"X"}]}}`
	out := ParseTranscript(line)
	if out[0].Text != "Edit {\"z\":1.5,\"a\":\"<b>&é \",\"n\":1e+21,\"m\":1e-7,\"nested\":[true,null,{\"k\":\"v\"}]}" {
		t.Fatalf("tool = %q", out[0].Text)
	}
	if out[1].Kind != "thinking" || out[1].Text != strings.Repeat("t", 2000)+"…" {
		t.Fatal("thinking clip")
	}
	if out[2].Text != "X {}" {
		t.Fatalf("no input = %q", out[2].Text)
	}
}

func TestLogWithPictures(t *testing.T) {
	id := "0b7e5c9e-1111-4222-8333-444455556666.png"
	out := LogWithPictures([]LogEntry{{TS: "t", Role: "user", Kind: "text", Text: "hi\n[Picture: /w/chat-media/" + id + "]"}, {TS: "t", Role: "assistant", Kind: "text", Text: "[Picture: /w/chat-media/" + id + "]"}})
	if out[0].Text != "hi" || out[0].Images[0] != id || out[1].Images != nil {
		t.Fatalf("out = %+v", out)
	}
}

func TestWatchdogBlocksWhenClaudeIsLoggedOut(t *testing.T) {
	h := setupDurable(t, "finished", []string{"● Login expired · Please run /login\n\n✻ Claude is working…"}, nil)
	task, _ := h.store.Create("!r", "g", "", CreateOptions{Kind: Durable})
	w, at := h.rex.open(), db.ISO(time.Now().Add(-2*time.Minute))
	h.store.SetDurable(task.ID, DurableFields{Window: &w, LastHookAt: &at})
	h.store.SetStatus(task.ID, Running, StatusFields{Progress: "Claude is working"})
	h.d.Tick(time.Now())
	if got := h.store.Get(task.ID); got.Status != Blocked || !strings.Contains(Str(got.Progress), "logged out on the server") {
		t.Fatalf("status = %s, progress = %q", got.Status, Str(got.Progress))
	}
}

func TestStopWhileStartingDropsTheWindowAndPastesNothing(t *testing.T) {
	h := setupDurable(t, "finished", []string{"loading"}, nil)
	task, _ := h.store.Create("!r", "fix the flaky test", "", CreateOptions{Kind: Durable})
	h.d.Pump()
	waitFor(func() bool { return h.store.Get(task.ID).Status == Running })
	if msg, _ := h.d.Message(task.ID, "hello?", nil); msg != "task #1 has not started yet" {
		t.Fatalf("message while starting = %q", msg)
	}
	if msg, _ := h.d.Stop(task.ID); msg != "stopped task #1 before it started" {
		t.Fatalf("stop = %q", msg)
	}
	waitFor(func() bool { return Str(h.store.Get(task.ID).Window) == "" })
	got := h.store.Get(task.ID)
	if got.Status != Stopped || Str(got.Window) != "" {
		t.Fatalf("task = %s window %q", got.Status, Str(got.Window))
	}
	if h.rex.lastPaste() != "" {
		t.Fatal("the goal was pasted into a stopped task")
	}
	if len(h.rex.find("window close -s neopoke-agent "+win1)) != 1 {
		t.Fatal("the half-built window was left open")
	}
	if h.d.Close(task.ID); h.store.Get(task.ID).Status != Done {
		t.Fatal("closing a stopped task should finish it")
	}
}
