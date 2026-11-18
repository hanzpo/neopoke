package tasks

import (
	"strings"
	"testing"
	"time"
)

func (h *harness) hasEvent(id int64, text string) bool {
	for _, e := range h.store.Events(id, 50) {
		if e.Text == text {
			return true
		}
	}
	return false
}

func (f *fakeRex) setBare(block string) {
	f.mu.Lock()
	f.bare[block] = true
	f.mu.Unlock()
}

func TestAgentGoneFromAWaitingWindowIsResumedInItsOwnSession(t *testing.T) {
	h := setupDurable(t, "finished", nil, nil)
	task := h.startDurable(t, "g", "", "")
	tok := Str(task.HookToken)
	h.d.Hook(task.ID, tok, HookBody{HookEventName: "SessionStart", SessionID: "s-1", TranscriptPath: "/t/s-1.jsonl"})
	h.d.Hook(task.ID, tok, HookBody{HookEventName: "Stop", LastAssistantMessage: "Done."})
	waitFor(func() bool { return h.store.Get(task.ID).Status == Awaiting })
	before := len(h.rex.typed(agent1))
	h.d.Tick(time.Now())
	time.Sleep(20 * time.Millisecond)
	if len(h.rex.typed(agent1)) != before {
		t.Fatal("a window whose agent still runs is left alone")
	}

	h.rex.setBare(agent1)
	h.d.Tick(time.Now())
	waitFor(func() bool { return h.hasEvent(task.ID, "Claude was gone from the window; resumed its session") })
	if !h.hasEvent(task.ID, "Claude was gone from the window; resumed its session") {
		t.Fatal("not resumed")
	}
	typed := h.rex.typed(agent1)
	if len(typed) != before+1 {
		t.Fatalf("one command line and no prompt: %q", typed[before:])
	}
	want := "mkdir -p /home/ubuntu/projects && cd /home/ubuntu/projects && claude --dangerously-skip-permissions --settings "
	if cmd := typed[before]; !strings.HasPrefix(cmd, want) || !strings.HasSuffix(cmd, " --resume s-1") || !strings.Contains(cmd, "x-neopoke-hook:"+tok) {
		t.Fatalf("command = %s", cmd)
	}
	if now := h.store.Get(task.ID); now.Status != Awaiting || Str(now.HookToken) != tok || Str(now.Window) != win1 {
		t.Fatalf("now = %+v", now)
	}
	if !h.d.Hook(task.ID, tok, HookBody{HookEventName: "UserPromptSubmit"}) {
		t.Fatal("the resumed agent reports with the same token")
	}
}

func TestAgentGoneMidTurnWaitsForInstructions(t *testing.T) {
	h := setupDurable(t, "finished", nil, nil)
	task := h.startDurable(t, "g", "", "")
	h.d.Hook(task.ID, Str(task.HookToken), HookBody{HookEventName: "SessionStart", SessionID: "s-2"})
	h.rex.setBare(agent1)
	h.d.Tick(time.Now())
	waitFor(func() bool { return h.store.Get(task.ID).Status == Awaiting })
	if now := h.store.Get(task.ID); now.Status != Awaiting || Str(now.Progress) != "Claude restarted; its last turn was cut off" {
		t.Fatalf("now = %s %q", now.Status, Str(now.Progress))
	}
}

func TestMessageToAWindowWithoutItsAgentResumesItFirst(t *testing.T) {
	h := setupDurable(t, "finished", nil, nil)
	task := h.startDurable(t, "g", "", "")
	h.d.Hook(task.ID, Str(task.HookToken), HookBody{HookEventName: "SessionStart", SessionID: "s-3"})
	h.d.Hook(task.ID, Str(task.HookToken), HookBody{HookEventName: "Stop", LastAssistantMessage: "Done."})
	waitFor(func() bool { return h.store.Get(task.ID).Status == Awaiting })
	before := len(h.rex.typed(agent1))
	h.rex.setBare(agent1)
	msg, err := h.d.Message(task.ID, "is it still down", nil)
	if err != nil || msg != "sent to Claude in task #"+itoa(task.ID) {
		t.Fatalf("msg = %q %v", msg, err)
	}
	typed := h.rex.typed(agent1)[before:]
	if len(typed) != 2 || !strings.HasSuffix(typed[0], " --resume s-3") || typed[1] != pasteStart+"is it still down"+pasteEnd {
		t.Fatalf("the agent comes back before the message is pasted: %q", typed)
	}
	if h.store.Get(task.ID).Status != Running {
		t.Fatal("not running after the message")
	}
}

func TestAgentGoneBeforeItsSessionStartedIsStartedAgain(t *testing.T) {
	h := setupDurable(t, "finished", nil, nil)
	task := h.startDurable(t, "fix the flaky test", "", "")
	h.d.Hook(task.ID, Str(task.HookToken), HookBody{HookEventName: "Stop", LastAssistantMessage: "Done."})
	waitFor(func() bool { return h.store.Get(task.ID).Status == Awaiting })
	before := len(h.rex.typed(agent1))
	h.rex.setBare(agent1)
	h.d.Tick(time.Now())
	waitFor(func() bool { return h.store.Get(task.ID).Status == Running })
	typed := h.rex.typed(agent1)[before:]
	if len(typed) != 2 || strings.Contains(typed[0], "--resume") || !strings.Contains(h.rex.lastPaste(), "fix the flaky test") {
		t.Fatalf("a fresh agent gets the goal again: %q", typed)
	}
}

func TestCommandsResumeTheirSession(t *testing.T) {
	l := Launch{TaskID: 3, Base: "http://b", Token: "k", Repo: "/r", Session: "abc"}
	if c := AgentByID(AgentClaude).Command(l); !strings.HasSuffix(c, " --resume abc") {
		t.Fatal(c)
	}
	if c := AgentByID(AgentCodex).Command(l); !strings.HasPrefix(c, "codex resume abc --dangerously-bypass-approvals-and-sandbox ") {
		t.Fatal(c)
	}
	if c := AgentByID(AgentOpenCode).Command(l); !strings.HasSuffix(c, "opencode --standalone --auto --session abc") {
		t.Fatal(c)
	}
	l.Session = ""
	for _, id := range AgentIDs() {
		if c := AgentByID(id).Command(l); strings.Contains(c, "resume") || strings.Contains(c, "--session") {
			t.Fatalf("%s: %s", id, c)
		}
	}
}
