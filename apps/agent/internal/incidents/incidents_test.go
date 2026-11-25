package incidents

import (
	"database/sql"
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
	db       *sql.DB
	store    *tasks.Store
	opts     Options
	now      time.Time
	paused   bool
	mu       sync.Mutex
	opened   []string
	messages []string
	notices  []string
	openErr  error
}

func setup(t *testing.T, tweak ...func(*Options)) *fixture {
	d, err := db.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	// The task store stamps finished_at with the real clock, so the fake one starts there.
	f := &fixture{db: d, now: time.Now().UTC()}
	f.store, _ = tasks.NewStore(d)
	f.opts = Options{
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
		MaxOpen:  10,
		Now:      func() time.Time { return f.now },
	}
	for _, fn := range tweak {
		fn(&f.opts)
	}
	f.s, err = New(d, f.opts)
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
	// Once the task is closed, a recurrence within the cooldown goes to Hanz instead.
	f.finish(1, f.now)
	f.now = f.now.Add(time.Minute)
	f.s.Report(r)
	if o, _, n := f.counts(); o != 1 || n != 2 || !strings.Contains(f.notices[1], "after fix task #1 ended, so I'm not opening another") {
		t.Fatalf("opened %d notices %v", o, f.notices)
	}
	// After the cooldown, it gets a second task.
	f.now = f.now.Add(25 * time.Hour)
	f.s.Report(r)
	if o, _, _ := f.counts(); o != 2 {
		t.Fatalf("opened %d after the cooldown", o)
	}
}

// finish closes a task as if it ended at when.
func (f *fixture) finish(id int64, when time.Time) {
	f.store.SetStatus(id, tasks.Done, tasks.StatusFields{})
	f.db.Exec("update tasks set finished_at = ? where id = ?", db.ISO(when), id)
}

func TestSameCauseJoinsTheOpenTask(t *testing.T) {
	f := setup(t)
	cause := "google token refresh failed (400): Token has been expired or revoked."
	f.s.Report(Report{Key: "schedule:triage", Summary: "triage keeps failing", Detail: "/email/search?q=x: " + cause, Cause: "/email/search?q=in%3Ainbox&max=25: " + cause})
	f.s.Report(Report{Key: "schedule:remind", Summary: "remind keeps failing", Detail: "/calendar/events?from=y: " + cause, Cause: "/calendar/events?from=2026-10-10T01:31:13Z&to=x: " + cause})
	o, m, _ := f.counts()
	if o != 1 || m != 1 || !strings.HasPrefix(f.messages[0], "#1 The same cause") || !strings.Contains(f.messages[0], "remind keeps failing") {
		t.Fatalf("opened %d messages %v", o, f.messages)
	}
	// The joined error's recurrences go to that task too, and it ending cools both down.
	f.finish(1, f.now)
	f.now = f.now.Add(time.Hour)
	f.s.Report(Report{Key: "schedule:remind", Summary: "remind keeps failing", Detail: "d", Cause: cause})
	if o, _, _ := f.counts(); o != 1 {
		t.Fatalf("opened %d during the cause's cooldown", o)
	}
}

func TestQueuesBeyondMaxOpenAndPumpsWhenASlotFrees(t *testing.T) {
	f := setup(t, func(o *Options) { o.MaxOpen = 1 })
	f.s.Report(Report{Key: "a", Summary: "a is broken", Detail: "d"})
	f.s.Report(Report{Key: "b", Summary: "b is broken", Detail: "d"})
	f.s.Report(Report{Key: "b", Summary: "b is broken", Detail: "d"})
	o, _, n := f.counts()
	if o != 1 || n != 2 || !strings.Contains(strings.Join(f.notices, "|"), "b is broken. Fix tasks #1 are still running, so this one waits") {
		t.Fatalf("opened %d notices %v", o, f.notices)
	}
	f.s.Pump()
	if o, _, _ := f.counts(); o != 1 {
		t.Fatal("pumped with no free slot")
	}
	f.finish(1, f.now)
	f.s.Pump()
	if o, _, _ := f.counts(); o != 2 || !strings.HasPrefix(f.opened[1], "Auto-fix: b is broken") {
		t.Fatalf("opened %v", f.opened)
	}
	// A queued error that stopped happening a day ago leaves the queue.
	f.s.Report(Report{Key: "c", Summary: "c is broken", Detail: "d"})
	f.now = f.now.Add(25 * time.Hour)
	f.finish(2, f.now)
	f.s.Pump()
	if o, _, _ := f.counts(); o != 2 {
		t.Fatal("opened a task for an error that went away")
	}
}

func TestAttemptsPerWeek(t *testing.T) {
	f := setup(t)
	r := Report{Key: "k", Summary: "k is broken", Detail: "d"}
	for i := 1; i <= 2; i++ {
		f.s.Report(r)
		f.finish(int64(i), f.now)
		f.now = f.now.Add(25 * time.Hour)
	}
	f.s.Report(r)
	o, _, _ := f.counts()
	if o != 2 || !strings.Contains(strings.Join(f.notices, "\n"), "k is broken, and 2 fix tasks this week haven't stopped it") {
		t.Fatalf("opened %d notices %v", o, f.notices)
	}
	f.now = f.now.Add(8 * 24 * time.Hour)
	f.s.Report(r)
	if o, _, _ := f.counts(); o != 3 {
		t.Fatalf("opened %d a week later", o)
	}
}

func TestSignature(t *testing.T) {
	a := Signature("/email/search?q=in%3Ainbox%20newer_than%3A1d&max=25: google token refresh failed (400): Token has been expired or revoked.")
	b := Signature("/calendar/events?from=2026-10-10T01:31:13.133Z&to=2026-10-10T02:01:13.133Z: google token refresh failed (400): Token has been expired or revoked.")
	if a != b || a != "google token refresh failed (N): token has been expired or revoked" {
		t.Fatalf("%q vs %q", a, b)
	}
	if Signature("GET https://api.lever.co/v0/postings/x: HTTP 429") != "get http N" {
		t.Fatal(Signature("GET https://api.lever.co/v0/postings/x: HTTP 429"))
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
	f.openErr = fmt.Errorf("no rex")
	f.s.Report(Report{Key: "k", Summary: "x is broken", Detail: "d"})
	if _, _, n := f.counts(); n != 1 || !strings.Contains(f.notices[0], "couldn't open a task to fix it (no rex)") {
		t.Fatal(f.notices)
	}
}

func TestDailyBudgetCountsEveryFixTaskOfAnErrorThatCameBack(t *testing.T) {
	f := setup(t, func(o *Options) { o.Cooldown = time.Hour })
	k := Report{Key: "k", Summary: "k is broken", Detail: "d"}
	f.s.Report(k)
	f.finish(1, f.now)
	f.now = f.now.Add(2 * time.Hour)
	f.s.Report(k)
	f.finish(2, f.now)
	f.now = f.now.Add(2 * time.Hour)
	f.s.Report(Report{Key: "z", Summary: "z is broken", Detail: "d"})
	if o, _, _ := f.counts(); o != 2 {
		t.Fatalf("opened %d fix tasks with a daily cap of 2", o)
	}
}

func TestAnErrorHeldForTheCooldownOpensOnceItEnds(t *testing.T) {
	f := setup(t, func(o *Options) { o.Cooldown = time.Hour })
	k := Report{Key: "k", Summary: "k is broken", Detail: "d"}
	f.s.Report(k)
	f.finish(1, f.now)
	f.now = f.now.Add(10 * time.Minute)
	f.s.Report(k)
	if o, _, _ := f.counts(); o != 1 {
		t.Fatalf("opened %d inside the cooldown", o)
	}
	f.now = f.now.Add(2 * time.Hour)
	f.s.Pump()
	if o, _, _ := f.counts(); o != 2 {
		t.Fatalf("opened %d after the cooldown", o)
	}
}

func TestIsFixTaskRemembersEarlierFixTasksAndDefault24hCooldownSurvivesPump(t *testing.T) {
	f := setup(t) // default 24h cooldown
	k := Report{Key: "k", Summary: "k is broken", Detail: "d"}
	f.s.Report(k)
	f.finish(1, f.now)
	// Error recurs 1 minute after fix #1 ends: queued for the 24h cooldown.
	f.now = f.now.Add(time.Minute)
	f.s.Report(k)
	if o, _, _ := f.counts(); o != 1 {
		t.Fatalf("opened %d inside 24h cooldown", o)
	}
	// Right after the 24h cooldown ends (24h+2m after finish, 24h+1m after last_at),
	// Pump must open fix #2 rather than dropping the queued incident at the 24h mark.
	f.now = f.now.Add(24*time.Hour + time.Minute)
	f.s.Pump()
	if o, _, _ := f.counts(); o != 2 {
		t.Fatalf("opened %d after 24h cooldown ended", o)
	}
	// Both fix task #1 (historical) and fix task #2 (current) must be recognized by IsFixTask.
	if !f.s.IsFixTask(1) || !f.s.IsFixTask(2) {
		t.Fatalf("IsFixTask(1)=%v IsFixTask(2)=%v", f.s.IsFixTask(1), f.s.IsFixTask(2))
	}
}
