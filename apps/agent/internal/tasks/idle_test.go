package tasks

import (
	"testing"
	"time"

	"github.com/hanzpo/neopoke/apps/agent/internal/db"
)

const busyScreen = readyScreen + " · esc to interrupt"

// runningTask is a running task whose last hook was silent ago and whose transcript ends in said.
func runningTask(t *testing.T, screen, said, progress string, silent time.Duration) (*harness, *Task) {
	t.Helper()
	transcript := `{"type":"assistant","message":{"model":"m","content":[{"type":"text","text":"` + said + `"}]}}`
	h := setupDurable(t, "finished", []string{screen}, func(o *DurableOptions) {
		o.ReadFile = func(string) ReadFile { return func(string) (string, error) { return transcript, nil } }
	})
	task, _ := h.store.Create("!r", "g", "", CreateOptions{Kind: Durable})
	w, tr, at, tok := h.rex.open(), "/t.jsonl", db.ISO(time.Now().Add(-silent)), "tok"
	h.store.SetStatus(task.ID, Running, StatusFields{Progress: progress})
	fields := DurableFields{Window: &w, Transcript: &tr, LastHookAt: &at, HookToken: &tok}
	if progress == continuing {
		sub := SubstateContinuing
		fields.Substate = &sub
	}
	h.store.SetDurable(task.ID, fields)
	return h, h.store.Get(task.ID)
}

func TestIdleAtItsPromptOnTwoLooksIsAFinishedTurn(t *testing.T) {
	h, task := runningTask(t, readyScreen, "Done.", "Claude is working", 2*time.Minute)
	h.d.Tick(time.Now())
	if h.store.Get(task.ID).Status != Running {
		t.Fatal("one look is not enough")
	}
	h.d.Tick(time.Now())
	waitFor(func() bool { f, _ := h.counts(); return f >= 1 })
	if got := h.store.Get(task.ID); got.Status != Awaiting || Str(got.Result) != "Done." {
		t.Fatalf("status = %s, result = %q", got.Status, Str(got.Result))
	}
	if f, b := h.counts(); f != 1 || b != 0 {
		t.Fatalf("finished %d blocked %d", f, b)
	}
}

func TestBusyScreenOrAHookKeepsItRunning(t *testing.T) {
	h, task := runningTask(t, busyScreen, "Done.", "Claude is working", 2*time.Minute)
	h.d.Tick(time.Now())
	h.d.Tick(time.Now())
	if h.store.Get(task.ID).Status != Running {
		t.Fatal("a running turn was settled")
	}

	h, task = runningTask(t, readyScreen, "Done.", "Claude is working", 2*time.Minute)
	h.d.Tick(time.Now())
	h.d.Hook(task.ID, Str(task.HookToken), HookBody{HookEventName: "SubagentStart"})
	at := db.ISO(time.Now().Add(-2 * time.Minute))
	h.store.SetDurable(task.ID, DurableFields{LastHookAt: &at})
	h.d.Tick(time.Now())
	if h.store.Get(task.ID).Status != Running {
		t.Fatal("a hook between looks starts the count again")
	}
}

func TestDialogScreenIsNotIdle(t *testing.T) {
	h, task := runningTask(t, "Do you want to proceed?\n❯ 1. Yes\n  2. No\nEnter to confirm · Esc to cancel", "Done.", "Claude is working", 2*time.Minute)
	h.d.Tick(time.Now())
	h.d.Tick(time.Now())
	if h.store.Get(task.ID).Status != Running {
		t.Fatal("a dialog was read as idle")
	}
}

func TestContinuingWaitsOutTheBackgroundPeriod(t *testing.T) {
	h, task := runningTask(t, readyScreen, "Deploy is running.", continuing, 10*time.Minute)
	h.d.Tick(time.Now())
	h.d.Tick(time.Now())
	if h.store.Get(task.ID).Status != Running {
		t.Fatal("settled inside the background period")
	}

	h, task = runningTask(t, readyScreen, "It is live.", continuing, 31*time.Minute)
	h.d.Tick(time.Now())
	h.d.Tick(time.Now())
	waitFor(func() bool { return h.store.Get(task.ID).Status == Awaiting })
	if got := h.store.Get(task.ID); got.Status != Awaiting || Str(got.Result) != "It is live." {
		t.Fatalf("status = %s, result = %q", got.Status, Str(got.Result))
	}
}

func TestIdleWithNothingNewSettlesQuietly(t *testing.T) {
	// A message that never reached the prompt: the transcript still ends in the last reply.
	h, task := runningTask(t, readyScreen, "Done.", "Claude is working", 2*time.Minute)
	h.store.SetStatus(task.ID, Awaiting, StatusFields{Result: "Done."})
	h.store.SetStatus(task.ID, Running, StatusFields{Progress: "Claude is working"})
	h.d.Tick(time.Now())
	h.d.Tick(time.Now())
	if got := h.store.Get(task.ID); got.Status != Awaiting || Str(got.Progress) != idleNote {
		t.Fatalf("status = %s, progress = %q", got.Status, Str(got.Progress))
	}
	time.Sleep(20 * time.Millisecond)
	if f, b := h.counts(); f+b != 0 {
		t.Fatalf("announced %d+%d", f, b)
	}
}

func TestClaudeBusyReadsTheFooter(t *testing.T) {
	c := claudeAgent{}
	cases := []struct {
		screen      string
		busy, known bool
	}{
		{busyScreen, true, true},
		{readyScreen + "\n\n", false, true},
		{"❯ \n  ⏵⏵ auto mode on (shift+tab to cycle)", false, true},
		{"❯ \n  ? for shortcuts", false, true},
		{"ubuntu@box:~$ ", false, false},
		{"Do you want to proceed?\n❯ 1. Yes", false, false},
	}
	for _, tc := range cases {
		if busy, known := c.Busy(tc.screen); busy != tc.busy || known != tc.known {
			t.Errorf("Busy(%q) = %v, %v", tc.screen, busy, known)
		}
	}
}
