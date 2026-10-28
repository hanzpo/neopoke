package tasks

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// fakeRex is the rex CLI: one session, its windows and their blocks.
type fakeRex struct {
	mu      sync.Mutex
	calls   []tmuxCall
	session bool
	windows map[string][]string
	order   []string
	next    int
	rows    int
	// screen is everything rex capture prints: scrollback, then the screen.
	screen string
}

func newFakeRex() *fakeRex {
	return &fakeRex{windows: map[string][]string{}, rows: 2, screen: "Yes, I trust this folder\n" + readyScreen + "\n"}
}

func (f *fakeRex) id(kind string) string {
	f.next++
	return fmt.Sprintf("%s:01a%04d", kind, f.next)
}

func (f *fakeRex) run(args []string, input string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, tmuxCall{append([]string{}, args...), input})
	verb := args[0]
	if len(args) > 1 && (verb == "session" || verb == "window" || verb == "block" || verb == "api") {
		verb += " " + args[1]
	}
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
			ws = append(ws, fmt.Sprintf(`{"window_id":%q}`, w))
		}
		return `{"label":"neopoke-agent","windows":[` + strings.Join(ws, ",") + `]}`, nil
	case "window close":
		delete(f.windows, args[4])
	case "block ls":
		// Listed newest first: the adapter puts them in creation order itself.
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
		return "{}", nil
	case "capture":
		return f.screen, nil
	}
	return "", nil
}

func (f *fakeRex) snapshot() []tmuxCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]tmuxCall{}, f.calls...)
}

func (f *fakeRex) find(verb string) []tmuxCall {
	var out []tmuxCall
	for _, c := range f.snapshot() {
		if strings.Join(c.args, " ") == verb || strings.HasPrefix(strings.Join(c.args, " "), verb+" ") {
			out = append(out, c)
		}
	}
	return out
}

func setupRex(t *testing.T) (*harness, *fakeRex) {
	t.Helper()
	rex := newFakeRex()
	var h *harness
	h = setupDurable(t, "finished", nil, func(o *DurableOptions) {
		o.Rex = func(string) Tmux { return newRexTmux(rex.run, h.tmux) }
	})
	return h, rex
}

// startRex starts a Mac task Hanz chose to run in Rex.
func (h *harness) startRex(t *testing.T, goal, context string) *Task {
	t.Helper()
	task, err := h.store.Create("!r", goal, context, CreateOptions{Kind: Durable, Host: HostMac, Terminal: BackendRex})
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

func TestRexStartsClaudeInRex(t *testing.T) {
	h, rex := setupRex(t)
	task := h.startRex(t, "fix the flaky test", "line one\nline two")
	if w := Str(task.Tmux); w != "window:01a0001" {
		t.Fatalf("window = %q", w)
	}
	if len(rex.find("new neopoke-agent --window home --json")) != 1 {
		t.Fatal("the session is made once, with tmux's home window")
	}
	if len(rex.find("window new -s neopoke-agent task-1 --focus=false --json")) != 1 {
		t.Fatal("one window per task, named like tmux's")
	}
	if len(rex.find("split -s neopoke-agent -b block:01a0002 --split below --ratio 30 --focus=false --json")) != 1 {
		t.Fatal("the shell goes below Claude's block, as tmux's 30% split")
	}
	if n := len(rex.find(`api call -s neopoke-agent com.superlogical.terminal.resize`)); n != 2 {
		t.Fatalf("both blocks get tmux's default size, resized %d times", n)
	}
	if c := rex.find(`api call -s neopoke-agent com.superlogical.terminal.resize`)[0]; !strings.Contains(c.args[5], `"columns":200,"rows":50`) {
		t.Fatalf("size = %s", c.args[5])
	}
	// Claude is started in the first block by creation order, though block ls lists it last.
	var claude, shell, paste string
	for _, c := range rex.find("send -s neopoke-agent -b block:01a0002") {
		if strings.Contains(c.input, "claude --dangerously-skip-permissions") {
			claude = c.input
		}
		if strings.HasPrefix(c.input, pasteStart) {
			paste = c.input
		}
	}
	for _, c := range rex.find("send -s neopoke-agent -b block:01a0003") {
		shell = c.input
	}
	if claude == "" || !strings.Contains(claude, "/durable/1/hook") {
		t.Fatalf("claude = %q", claude)
	}
	if !strings.HasPrefix(shell, "mkdir -p") {
		t.Fatalf("shell = %q", shell)
	}
	if !strings.HasSuffix(paste, pasteEnd) || !strings.Contains(paste, "line one\rline two") || strings.Contains(paste, "\n") {
		t.Fatalf("the goal is one bracketed paste with tmux's carriage returns: %q", paste)
	}
	if len(rex.find("send-key -s neopoke-agent -b block:01a0002 enter")) < 2 {
		t.Fatal("Enter after the command line and after the paste")
	}
	// The trust question is only in the scrollback: the screen is the last rows, so it
	// was never answered again.
	if len(rex.find("send-key -s neopoke-agent -b block:01a0002 down")) != 0 {
		t.Fatal("scrollback read as the screen")
	}
}

func TestRexMessageShellDevCaptureClose(t *testing.T) {
	h, rex := setupRex(t)
	task := h.startRex(t, "g", "")
	if msg, err := h.d.Shell(task.ID, "ls"); err != nil || msg != "running in task #1's shell" {
		t.Fatalf("shell = %q %v", msg, err)
	}
	if msg, err := h.d.Dev(task.ID, "npm run dev"); err != nil || msg != "dev pane running `npm run dev` for task #1" {
		t.Fatalf("dev = %q %v", msg, err)
	}
	if len(rex.find("split -s neopoke-agent -b block:01a0003 --split right --ratio 50 --focus=false --json")) != 1 {
		t.Fatal("the dev block goes beside the shell")
	}
	if c := rex.find("send -s neopoke-agent -b block:01a0004"); len(c) != 1 || !strings.HasSuffix(c[0].input, "&& npm run dev") {
		t.Fatalf("dev command = %+v", c)
	}
	if msg, err := h.d.Dev(task.ID, ""); err != nil || msg != "dev pane stopped for task #1" || len(rex.find("block close -s neopoke-agent block:01a0004")) != 1 {
		t.Fatalf("dev stop = %q %v", msg, err)
	}
	rex.mu.Lock()
	rex.screen = "a\nb\nc\nd\ne\n"
	rex.mu.Unlock()
	if s, _ := h.d.Capture(task.ID, 0, 2); s != "b\nc\nd\ne\n" {
		t.Fatalf("capture keeps the asked-for history plus the screen: %q", s)
	}
	if len(rex.find("capture -s neopoke-agent -b block:01a0002 --unwrap")) != 1 {
		t.Fatal("-J joins wrapped lines")
	}
	if _, err := h.d.Stop(task.ID); err != nil || len(rex.find("send-key -s neopoke-agent -b block:01a0002 escape")) != 1 {
		t.Fatalf("stop: %v", err)
	}
	if h.d.Close(task.ID) != "closed task #1" || len(rex.find("window close -s neopoke-agent window:01a0001")) != 1 {
		t.Fatal("close")
	}
}

func TestRexKeepsTmuxWindowsThroughTheSwitch(t *testing.T) {
	h, rex := setupRex(t)
	mac := HostMac
	old, _ := h.store.Create("!r", "old", "", CreateOptions{Kind: Durable, Host: mac})
	w := "@5"
	h.store.SetDurable(old.ID, DurableFields{Tmux: &w})
	h.store.SetStatus(old.ID, Running, StatusFields{})
	if _, err := h.d.Shell(old.ID, "ls"); err != nil {
		t.Fatal(err)
	}
	if len(rex.snapshot()) != 0 {
		t.Fatal("a tmux window stays with tmux")
	}
	keys := false
	for _, c := range h.tmux.snapshot() {
		keys = keys || (c.args[0] == "send-keys" && c.args[len(c.args)-1] == "ls")
	}
	if !keys {
		t.Fatal("tmux got the keys")
	}
	task := h.startRex(t, "new", "")
	gone, _ := h.store.Create("!r", "gone", "", CreateOptions{Kind: Durable, Host: mac})
	g := "window:01a9999"
	h.store.SetDurable(gone.ID, DurableFields{Tmux: &g})
	h.store.SetStatus(gone.ID, Running, StatusFields{})
	h.d.Adopt()
	if h.store.Get(old.ID).Status != Running || h.store.Get(task.ID).Status != Running {
		t.Fatal("adopt keeps the live tmux and Rex windows")
	}
	if h.store.Get(gone.ID).Status != Failed {
		t.Fatal("adopt fails a Rex window that is gone")
	}
}

func TestRexSessionIsMadeOnceUnderRaces(t *testing.T) {
	rex := newFakeRex()
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r := newRexTmux(rex.run, newFakeTmux(nil))
			if _, err := r.Run([]string{"has-session", "-t", Session}, ""); err != nil {
				_, _ = r.Run([]string{"new-session", "-d", "-s", Session, "-n", "home", "-x", "200", "-y", "50"}, "")
			}
		}()
	}
	wg.Wait()
	if n := len(rex.find("new neopoke-agent")); n != 1 {
		t.Fatalf("made %d sessions", n)
	}
	if _, err := newRexTmux(rex.run, nil).Run([]string{"swap-pane", "-t", "block:1"}, ""); err == nil || err.Error() != "rex: tmux swap-pane is not supported" {
		t.Fatalf("err = %v", err)
	}
	if rexKey("C-c") != "ctrl+c" || rexKey("Enter") != "enter" || rexKey("Down") != "down" {
		t.Fatal("key names")
	}
}

func TestHostRexRunsTheCLIAndAStoppedServerIsTransient(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "rex")
	os.WriteFile(bin, []byte("#!/bin/sh\nif [ -n \"$FAKE_REX_DOWN\" ]; then\n"+
		"echo 'Error: rex server is not running' >&2\n"+
		"echo 'connecting to Rex server unix:///x.sock: dial unix /x.sock: connect: no such file or directory' >&2\nexit 4\nfi\n"+
		"echo \"$@\"\n"), 0o755)
	cfg := HostConfig{Rex: bin, Tmux: "/nonexistent/tmux"}
	out, err := HostRex(cfg, 0).Run([]string{"has-session", "-t", Session}, "")
	if err != nil || out != "" {
		t.Fatalf("has-session = %q %v", out, err)
	}
	out, err = HostRex(cfg, 0).(*rexTmux).rex([]string{"session", "inspect", Session, "--json"}, "")
	if err != nil || out != "session inspect neopoke-agent --json --autostart=false\n" {
		t.Fatalf("never starts a server of its own: %q %v", out, err)
	}
	t.Setenv("FAKE_REX_DOWN", "1")
	_, err = HostRex(cfg, 0).Run([]string{"has-session", "-t", Session}, "")
	if err == nil || err.Error() != "rex session on ec2: the Rex server is not running" || PermanentHostError(err.Error()) {
		t.Fatalf("a Rex that is not running is like a Mac asleep: %v", err)
	}
}

func TestRexAttachAndHostConfig(t *testing.T) {
	mac, w := HostMac, "window:01a0001"
	if got := AttachCommand(&Task{ID: 4, Host: &mac, Tmux: &w}); got != `rex do session.select session_id="$(rex session inspect neopoke-agent --json | jq -r .session_id)" window_id=window:01a0001` {
		t.Fatalf("attach = %s", got)
	}
	rex := BackendRex
	if got := AttachCommand(&Task{ID: 4, Host: &mac, Terminal: &rex}); got != `rex do session.select session_id="$(rex session inspect neopoke-agent --json | jq -r .session_id)"` {
		t.Fatalf("a queued Rex task has no window yet: %s", got)
	}
	none := func(string) (string, bool) { return "", false }
	if h := HostConfigs(none, func() int { return 0 }); !strings.HasSuffix(h[HostMac].Rex, "/Rex Server.app/Contents/MacOS/rex") {
		t.Fatalf("mac = %+v", h[HostMac])
	}
	env := map[string]string{"NEOPOKE_DURABLE_MAC_REX": "/x/rex"}
	if h := HostConfigs(func(k string) (string, bool) { v, ok := env[k]; return v, ok }, func() int { return 0 }); h[HostMac].Rex != "/x/rex" {
		t.Fatalf("mac = %+v", h[HostMac])
	}
}

func TestRexIsChosenPerTaskAndOnlyOnTheMac(t *testing.T) {
	h, rex := setupRex(t)
	store := h.store
	for _, c := range []struct {
		o    CreateOptions
		want string
	}{
		{CreateOptions{Kind: Durable, Host: HostMac, Terminal: BackendRex}, "rex"},
		{CreateOptions{Kind: Durable, Host: HostMac, Terminal: "tmux"}, ""},
		{CreateOptions{Kind: Durable, Host: HostEC2, Terminal: BackendRex}, ""},
		{CreateOptions{Kind: Durable, Terminal: BackendRex}, ""},
		{CreateOptions{Kind: Ephemeral, Host: HostMac, Terminal: BackendRex}, ""},
	} {
		task, _ := store.Create("!r", "g", "", c.o)
		if Str(task.Terminal) != c.want {
			t.Errorf("%+v: terminal %q", c.o, Str(task.Terminal))
		}
		store.SetStatus(task.ID, Stopped, StatusFields{})
	}
	if ev := store.Events(1, 5); len(ev) == 0 || ev[0].Text != "queued (durable, mac, claude, rex)" {
		t.Fatalf("events = %+v", ev)
	}
	// A Mac task left on tmux never touches Rex, beside one that runs there.
	plain := h.startDurable(t, "plain", "", HostMac)
	if Str(plain.Tmux) != "@5" || len(rex.snapshot()) != 0 {
		t.Fatalf("plain = %q, rex calls %d", Str(plain.Tmux), len(rex.snapshot()))
	}
	if r := h.startRex(t, "in rex", ""); !strings.HasPrefix(Str(r.Tmux), "window:") {
		t.Fatalf("rex task window = %q", Str(r.Tmux))
	}
}
