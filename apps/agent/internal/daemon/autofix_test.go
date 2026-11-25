package daemon

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hanzpo/neopoke/apps/agent/internal/db"
	"github.com/hanzpo/neopoke/apps/agent/internal/incidents"
	"github.com/hanzpo/neopoke/apps/agent/internal/scheduler"
	"github.com/hanzpo/neopoke/apps/agent/internal/tasks"
)

// autofixDaemon is a daemon with just what the watchers use, and a record of the fix
// tasks and notices they produce.
type autofixDaemon struct {
	*Daemon
	sqlDB   *sql.DB
	mu      sync.Mutex
	opened  []string
	notices []string
}

func newAutofix(t *testing.T) *autofixDaemon {
	d, err := db.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	a := &autofixDaemon{sqlDB: d, Daemon: &Daemon{rooms: map[string]*room{}}}
	a.ctx, a.cancel = context.WithCancel(context.Background())
	t.Cleanup(a.cancel)
	a.store, _ = tasks.NewStore(d)
	ss, _ := scheduler.NewStore(d)
	a.sched = scheduler.New(ss, a.store, &fakeRunner{}, t.TempDir(), nil)
	a.incidents, err = incidents.New(d, incidents.Options{
		Store: a.store,
		Open: func(goal, title string) (*tasks.Task, error) {
			a.mu.Lock()
			a.opened = append(a.opened, title+"\n"+goal)
			a.mu.Unlock()
			return a.store.Create("!r", goal, "", tasks.CreateOptions{Kind: tasks.Durable})
		},
		Message: func(int64, string) error { return nil },
		Notify:  func(text string) { a.mu.Lock(); a.notices = append(a.notices, text); a.mu.Unlock() },
	})
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func (a *autofixDaemon) results() ([]string, []string) {
	time.Sleep(20 * time.Millisecond)
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string(nil), a.opened...), append([]string(nil), a.notices...)
}

// run records a finished run of a job that started ago before now.
func (a *autofixDaemon) run(t *testing.T, job int64, status string, ago time.Duration, errText string) {
	r, err := a.sched.Store.Start(job, db.ISO(time.Now().Add(-ago)), "running")
	if err != nil || r == nil {
		t.Fatal(err)
	}
	var f scheduler.FinishFields
	if errText != "" {
		f.Error = &errText
	}
	a.sched.Store.Finish(r.ID, status, f)
	a.sqlDB.Exec("update schedule_runs set started_at = ? where id = ?", db.ISO(time.Now().Add(-ago)), r.ID)
}

func TestFailingScheduleOpensAFixTaskAfterTheGrace(t *testing.T) {
	a := newAutofix(t)
	j, err := a.sched.Store.Add(scheduler.NewJob{Name: "swejobs", Expression: "* * * * *", Timezone: "UTC", Kind: "script", Payload: `{"path":"swejobs"}`, RoomID: "!r"})
	if err != nil {
		t.Fatal(err)
	}
	a.sqlDB.Exec("update schedule_jobs set updated_at = ?", db.ISO(time.Now().Add(-time.Hour)))
	// A deploy's restart: three failures, then a success. Never an incident.
	a.run(t, j.ID, "failed", 40*time.Minute, "exited 1")
	a.run(t, j.ID, "failed", 39*time.Minute, "exited 1")
	a.run(t, j.ID, "failed", 38*time.Minute, "exited 1")
	a.run(t, j.ID, "succeeded", 37*time.Minute, "")
	a.checkSchedules()
	if o, _ := a.results(); len(o) != 0 {
		t.Fatal("a failure that recovered opened a task")
	}
	// Failing for 5 minutes: still within the grace.
	a.run(t, j.ID, "failed", 5*time.Minute, "exited 1")
	a.run(t, j.ID, "failed", 4*time.Minute, "exited 1")
	a.checkSchedules()
	if o, _ := a.results(); len(o) != 0 {
		t.Fatal("opened within the grace")
	}
	// Ten minutes on, still failing with no success since: a fix task, once.
	a.sqlDB.Exec("update schedule_runs set started_at = strftime('%Y-%m-%dT%H:%M:%fZ', started_at, '-10 minutes') where status = 'failed' and started_at > ?", db.ISO(time.Now().Add(-6*time.Minute)))
	a.run(t, j.ID, "failed", time.Minute, "exited 1: Cannot find module")
	a.checkSchedules()
	a.checkSchedules()
	o, n := a.results()
	if len(o) != 1 || !strings.HasPrefix(o[0], `Auto-fix: the scheduled job "swejobs" keeps failing`) || !strings.Contains(o[0], "failed 3 run(s) in a row") {
		t.Fatalf("opened %v", o)
	}
	if len(n) != 1 || !strings.Contains(n[0], "I opened task #1") {
		t.Fatalf("notices %v", n)
	}
	// A disabled job is left alone.
	a.sched.Store.Enable(j.ID, false)
	a.store.SetStatus(1, tasks.Done, tasks.StatusFields{})
	a.checkSchedules()
	if o, _ := a.results(); len(o) != 1 {
		t.Fatal("reported a disabled job")
	}
	// Turned back on: the failures from before the pause are not news.
	a.sched.Store.Enable(j.ID, true)
	a.checkSchedules()
	if o, _ := a.results(); len(o) != 1 {
		t.Fatal("reported a re-enabled job for runs from before it was turned back on")
	}
	// Failing again after the grace (and the fix task's cooldown) counts, and only the
	// new runs are in the streak.
	a.sqlDB.Exec("update tasks set finished_at = ? where id = 1", db.ISO(time.Now().Add(-25*time.Hour)))
	a.sqlDB.Exec("update schedule_jobs set updated_at = ?", db.ISO(time.Now().Add(-30*time.Minute)))
	a.sqlDB.Exec("update schedule_runs set started_at = ?", db.ISO(time.Now().Add(-time.Hour)))
	a.run(t, j.ID, "failed", 20*time.Minute, "exited 1")
	a.run(t, j.ID, "failed", 15*time.Minute, "exited 1")
	a.checkSchedules()
	if o, _ := a.results(); len(o) != 2 || !strings.Contains(o[1], "failed 2 run(s) in a row") {
		t.Fatalf("opened %v", o)
	}
}

func TestRunCutOffByARestartIsNotAFailure(t *testing.T) {
	a := newAutofix(t)
	j, err := a.sched.Store.Add(scheduler.NewJob{Name: "d2l-deadlines-poll", Expression: "15 */3 * * *", Timezone: "UTC", Kind: "script", Payload: `{"path":"d2l-deadlines"}`, RoomID: "!r"})
	if err != nil {
		t.Fatal(err)
	}
	a.sqlDB.Exec("update schedule_jobs set updated_at = ?", db.ISO(time.Now().Add(-6*time.Hour)))
	// A deploy landed mid-run of a job that runs every three hours: its next run is
	// hours away, so the cut-off run stays the latest long past the grace.
	a.run(t, j.ID, "succeeded", 3*time.Hour+10*time.Minute, "")
	a.run(t, j.ID, "failed", 10*time.Minute+time.Second, "daemon restarted")
	a.run(t, j.ID, "failed", 10*time.Minute+2*time.Second, "daemon stopped before it finished")
	a.checkSchedules()
	if o, _ := a.results(); len(o) != 0 {
		t.Fatalf("a run cut off by a restart opened %v", o)
	}
	// Real failures around it still count, without it.
	a.run(t, j.ID, "failed", 11*time.Minute, "exited 1")
	a.checkSchedules()
	if o, _ := a.results(); len(o) != 1 || !strings.Contains(o[0], "failed 1 run(s) in a row") {
		t.Fatalf("opened %v", o)
	}
}

func TestFailedCIOnMainOpensAFixTask(t *testing.T) {
	a := newAutofix(t)
	var calls []string
	conclusion := "failure"
	real := ghCommand
	t.Cleanup(func() { ghCommand = real })
	ghCommand = func(_ context.Context, args ...string) ([]byte, error) {
		calls = append(calls, strings.Join(args, " "))
		if args[1] == "list" {
			return []byte(fmt.Sprintf(`[{"databaseId":7,"headSha":"b77383cff1568ee","status":"completed","conclusion":%q,"displayTitle":"fix(swejobs): x","url":"https://gh/run/7"}]`, conclusion)), nil
		}
		return []byte("check\tFAIL: TestBackgroundWorkNeverAnnouncesAStop\n"), nil
	}
	a.checkCI()
	o, _ := a.results()
	if len(o) != 1 || !strings.HasPrefix(o[0], "Auto-fix: CI failed on main at b77383c (fix(swejobs): x)") || !strings.Contains(o[0], "TestBackgroundWorkNeverAnnouncesAStop") {
		t.Fatalf("opened %v", o)
	}
	if !strings.Contains(calls[0], "--branch main --workflow deploy") {
		t.Fatal(calls)
	}
	// Calling checkCI again while the same failed run stays red must not re-fetch logs.
	a.checkCI()
	views := 0
	for _, c := range calls {
		if strings.Contains(c, "run view") {
			views++
		}
	}
	if views != 1 {
		t.Fatalf("expected 1 gh run view call for cached failed run, got %d (%v)", views, calls)
	}
	conclusion = "success"
	a.checkCI()
	if o, _ := a.results(); len(o) != 1 {
		t.Fatal("a green run opened a task")
	}
}

func TestTaskFailures(t *testing.T) {
	a := newAutofix(t)
	fail := func(kind, errText string) *tasks.Task {
		tk, _ := a.store.Create("!r", "look it up", "", tasks.CreateOptions{Kind: kind})
		a.store.SetStatus(tk.ID, tasks.Failed, tasks.StatusFields{Error: errText})
		return a.store.Get(tk.ID)
	}
	a.reportTaskFailure(fail(tasks.Ephemeral, "daemon restarted"))
	a.reportTaskFailure(fail(tasks.Ephemeral, "pi exited with code 1"))
	if o, _ := a.results(); len(o) != 0 {
		t.Fatal("one worker failure, or a restart, opened a task")
	}
	a.reportTaskFailure(fail(tasks.Ephemeral, "pi exited with code 2"))
	o, _ := a.results()
	if len(o) != 1 || !strings.HasPrefix(o[0], "Auto-fix: a worker failed: pi exited with code 2") {
		t.Fatalf("opened %v", o)
	}
	// The fix task itself failing goes to Hanz, not to another fix task.
	fix := a.store.Get(int64(len(a.store.Recent(50))))
	a.store.SetStatus(fix.ID, tasks.Failed, tasks.StatusFields{Error: "rex: no server"})
	a.reportTaskFailure(a.store.Get(fix.ID))
	o, n := a.results()
	if len(o) != 1 || len(n) != 2 || !strings.Contains(n[1], fmt.Sprintf("Fix task #%d failed (rex: no server)", fix.ID)) {
		t.Fatalf("opened %d notices %v", len(o), n)
	}
}

func TestCrashMarker(t *testing.T) {
	home := t.TempDir()
	if lastRunCrashed(home) != "" {
		t.Fatal("first boot reported a crash")
	}
	os.WriteFile(filepath.Join(home, "daemon.log"), []byte("a\nb\npanic: boom\n"), 0o600)
	if got := lastRunCrashed(home); !strings.HasSuffix(got, "panic: boom") {
		t.Fatalf("crash tail %q", got)
	}
	os.Remove(filepath.Join(home, ".running")) // what Shutdown does
	if lastRunCrashed(home) != "" {
		t.Fatal("a clean exit reported a crash")
	}
}

func TestRunCauseIsTheLastLineBeforeTheExit(t *testing.T) {
	out := "triage: something | needs=0.1\n/email/search?q=x: google token refresh failed (400): Token has been expired or revoked.\n"
	errText := "exited 1"
	got := runCause(&scheduler.Run{Output: &out, Error: &errText})
	if got != "/email/search?q=x: google token refresh failed (400): Token has been expired or revoked." {
		t.Fatal(got)
	}
	if runCause(nil) != "" {
		t.Fatal("nil run")
	}
}
