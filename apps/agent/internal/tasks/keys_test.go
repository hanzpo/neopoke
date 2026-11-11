package tasks

import (
	"strings"
	"testing"
)

func TestKeyNamesSpellings(t *testing.T) {
	cases := map[string]string{
		"C-c": "ctrl+c", "ctrl-c": "ctrl+c", "Ctrl+C": "ctrl+c", "^C": "ctrl+c", "control+d": "ctrl+d", "ctrl+c": "ctrl+c",
		"M-x": "alt+x", "alt+f": "alt+f", "meta-b": "alt+b", "option+left": "alt+left",
		"Enter": "enter", "enter": "enter", "return": "enter", "\n": "enter",
		"esc": "escape", "Escape": "escape", "tab": "tab", "shift+tab": "shift+tab", "BTab": "shift+tab",
		"up": "up", "Down": "down", "left": "left", "right": "right",
		"backspace": "backspace", "BSpace": "backspace", "delete": "delete", "DC": "delete", "home": "home", "pgdn": "pagedown",
		"F5": "f5", "f12": "f12", "C-Up": "ctrl+up", "ctrl+left": "ctrl+left", "C-[": "ctrl+[", "ctrl+shift+up": "ctrl+shift+up",
		// Not keys: typed as text.
		"y": "", "yes": "", "F13": "", "F0": "", "ctrl-": "", "ctrl+ctrl+c": "", "fish": "", "": "", "ctrl+ ": "",
	}
	for in, want := range cases {
		if got := KeyName(in); got != want {
			t.Errorf("KeyName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestParseKeysMixesKeysAndText(t *testing.T) {
	ks, err := ParseKeys([]string{"y", "Enter", "", "my-branch", "ctrl+c"})
	if err != nil {
		t.Fatal(err)
	}
	if Describe(ks) != `"y" enter "my-branch" ctrl+c` {
		t.Fatalf("got %s", Describe(ks))
	}
	if _, err := ParseKeys(nil); err == nil {
		t.Fatal("empty accepted")
	}
	if _, err := ParseKeys([]string{"two\nlines"}); err == nil || !strings.Contains(err.Error(), "message") {
		t.Fatalf("multi-line text accepted: %v", err)
	}
}

func TestKeysReachTheBlockAndUnblock(t *testing.T) {
	h := setupDurable(t, "finished", nil, nil)
	task, _ := h.store.Create("!r", "g", "", CreateOptions{Kind: Durable})
	if msg, _ := h.d.Keys(task.ID, 0, []string{"C-c"}); msg != "task #1 has no live window" {
		t.Fatalf("msg = %q", msg)
	}
	w := h.rex.open()
	h.store.SetDurable(task.ID, DurableFields{Window: &w})
	if msg, _ := h.d.Keys(task.ID, 0, []string{"C-c"}); msg != "task #1 has not started yet" {
		t.Fatalf("msg = %q", msg)
	}
	h.store.SetStatus(task.ID, Running, StatusFields{})
	h.store.SetStatus(task.ID, Blocked, StatusFields{})
	if _, err := h.d.Keys(task.ID, 0, nil); err == nil {
		t.Fatal("no keys accepted")
	}
	if _, err := h.d.Keys(task.ID, 3, []string{"Enter"}); err == nil {
		t.Fatal("block 3 accepted")
	}
	msg, err := h.d.Keys(task.ID, 0, []string{"y", "Enter"})
	if err != nil || msg != `sent "y" enter to Claude in task #1` {
		t.Fatalf("msg = %q, %v", msg, err)
	}
	if h.store.Get(task.ID).Status != Running {
		t.Fatal("answering the agent's prompt should make it running")
	}
	if msg, _ := h.d.Keys(task.ID, 1, []string{"ctrl-c"}); msg != "sent ctrl+c to shell in task #1" {
		t.Fatalf("msg = %q", msg)
	}
	if _, err := h.d.Keys(task.ID, 2, []string{"Enter"}); err == nil {
		t.Fatal("a missing dev block is an error")
	}
	if got := h.rex.typed(agent1); len(got) != 1 || got[0] != "y" {
		t.Fatalf("typed into the agent: %q", got)
	}
	if len(h.rex.find("send-key -s neopoke-agent -b "+agent1+" enter")) != 1 {
		t.Fatal("enter pressed in the agent's block")
	}
	if len(h.rex.find("send-key -s neopoke-agent -b "+shell1+" ctrl+c")) != 1 {
		t.Fatal("ctrl+c pressed in the shell")
	}
	events := h.store.Events(task.ID, 10)
	if len(events) == 0 || !strings.Contains(events[len(events)-1].Text, "keys to shell: ctrl+c") {
		t.Fatalf("events %+v", events)
	}
}
