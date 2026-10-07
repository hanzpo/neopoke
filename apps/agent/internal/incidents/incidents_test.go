package incidents

import (
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hanzpo/neopoke/apps/agent/internal/db"
	"github.com/hanzpo/neopoke/apps/agent/internal/tasks"
)

type fixture struct {
	s        *Service
	store    *tasks.Store
	now      time.Time
	paused   bool
	mu       sync.Mutex
	opened   []string
	messages []string
	notices  []string
	openErr  error
}

func setup(t *testing.T) *fixture {
	d, err := db.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	f := &fixture{now: time.Date(2026, 10, 7, 12, 0, 0, 0, time.UTC)}
	f.store, _ = tasks.NewStore(d)
	f.s, err = New(d, Options{
		Store: f.store,
		Open: func(goal, title string) (*tasks.Task, error) {
			if f.openErr != nil {
				return nil, f.openErr
			}
			f.mu.Lock()
			f.opened = append(f.opened, title+"\n"+goal)
			f.mu.Unlock()
			return f.store.Create("!r", goal, "", tasks.CreateOptions{Kind: tasks.Durable})
		},
		Message: func(id int64, text string) error {
			f.mu.Lock()
			f.messages = append(f.messages, fmt.Sprintf("#%d %s", id, text))
			f.mu.Unlock()
			return nil
		},
		Notify:   func(text string) { f.mu.Lock(); f.notices = append(f.notices, text); f.mu.Unlock() },
		Paused:   func() bool { return f.paused },
		DailyCap: 2,
		Now:      func() time.Time { return f.now },
	})
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *fixture) counts() (int, int, int) {
	// Messages and notices go out on goroutines.
	time.Sleep(20 * time.Millisecond)
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.opened), len(f.messages), len(f.notices)
}

func TestFirstRealErrorOpensOneFixTask(t *testing.T) {
	f := setup(t)
	f.s.Report(Report{Key: "schedule:swejobs", Summary: `scheduled job "swejobs" is failing`, Detail: "exited 1\nCannot find module"})
	o, m, n := f.counts()
	if o != 1 || m != 0 || n != 1 {
		t.Fatalf("opened %d messages %d notices %d", o, m, n)
	}
	if !strings.HasPrefix(f.opened[0], `Auto-fix: scheduled job "swejobs" is failing`) || !strings.Contains(f.opened[0], "Cannot find module") || !strings.Contains(f.opened[0], "go test -race") {
		t.Fatal(f.opened[0])
	}
	if !strings.Contains(f.notices[0], "I opened task #1") {
		t.Fatal(f.notices[0])
	}
	if !f.s.IsFixTask(1) {
		t.Fatal("fix task not recorded")
	}
}

func TestRecurrencesGoToTheOpenTaskHourly(t *testing.T) {
	f := setup(t)
	r := Report{Key: "k", Summary: "x is broken", Detail: "boom"}
	f.s.Report(r)
	for i := 0; i < 5; i++ {
		f.now = f.now.Add(10 * time.Minute)
		f.s.Report(r)
	}
	if o, m, _ := f.counts(); o != 1 || m != 0 {
		t.Fatalf("within the hour: opened %d messages %d", o, m)
	}
	f.now = f.now.Add(15 * time.Minute)
	f.s.Report(r)
	if o, m, _ := f.counts(); o != 1 || m != 1 || !strings.HasPrefix(f.messages[0], "#1 It happened again (7 time(s)") {
		t.Fatalf("opened %d messages %v", o, f.messages)
	}
	// Once Hanz closes the task, a recurrence opens a new one.
	f.store.SetStatus(1, tasks.Done, tasks.StatusFields{})
	f.now = f.now.Add(time.Minute)
	f.s.Report(r)
	if o, _, _ := f.counts(); o != 2 {
		t.Fatalf("opened %d after the task closed", o)
	}
}

func TestThresholdAndWindow(t *testing.T) {
	f := setup(t)
	r := Report{Key: "daemon:jev", Summary: "Jev keeps failing", Detail: "429", Threshold: 3, Window: time.Hour}
	f.s.Report(r)
	f.now = f.now.Add(40 * time.Minute)
	f.s.Report(r)
	f.now = f.now.Add(40 * time.Minute) // the first fell out of the window: count restarts
	f.s.Report(r)
	f.s.Report(r)
	if o, _, _ := f.counts(); o != 0 {
		t.Fatal("opened below the threshold")
	}
	f.s.Report(r)
	if o, _, _ := f.counts(); o != 1 {
		t.Fatal("not opened at the threshold")
	}
}

func TestDailyBudgetEscalatesToHanzOnce(t *testing.T) {
	f := setup(t)
	for _, k := range []string{"a", "b", "c"} {
		f.s.Report(Report{Key: k, Summary: k + " is broken", Detail: "d"})
	}
	f.s.Report(Report{Key: "c", Summary: "c is broken", Detail: "d"})
	o, _, n := f.counts()
	if o != 2 || n != 3 {
		t.Fatalf("opened %d notices %d", o, n)
	}
	// Notices go out on their own goroutines, so in any order.
	escalated := 0
	for _, n := range f.notices {
		if strings.Contains(n, "c is broken, and I've already opened 2 fix tasks today, so this one needs you") {
			escalated++
		}
	}
	if escalated != 1 {
		t.Fatal(f.notices)
	}
	// A day later the budget is back.
	f.now = f.now.Add(25 * time.Hour)
	f.s.Report(Report{Key: "c", Summary: "c is broken", Detail: "d"})
	if o, _, _ := f.counts(); o != 3 {
		t.Fatalf("opened %d after a day", o)
	}
}

func TestPausedDuringDeployAndOpenFailureTellsHanz(t *testing.T) {
	f := setup(t)
	f.paused = true
	f.s.Report(Report{Key: "k", Summary: "x", Detail: "d"})
	if o, m, n := f.counts(); o+m+n != 0 {
		t.Fatal("counted during a deploy")
	}
	f.paused = false
	f.openErr = fmt.Errorf("no tmux")
	f.s.Report(Report{Key: "k", Summary: "x is broken", Detail: "d"})
	if _, _, n := f.counts(); n != 1 || !strings.Contains(f.notices[0], "couldn't open a task to fix it (no tmux)") {
		t.Fatal(f.notices)
	}
}
