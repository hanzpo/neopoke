package scheduler

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hanzpo/neopoke/apps/agent/internal/db"
	"github.com/hanzpo/neopoke/apps/agent/internal/tasks"
)

func openDB(t *testing.T, path string) *sql.DB {
	t.Helper()
	d, err := db.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	return d
}

func newStore(t *testing.T, d *sql.DB) *Store {
	t.Helper()
	s, err := NewStore(d)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func mustAdd(t *testing.T, s *Store, j NewJob) *Job {
	t.Helper()
	job, err := s.Add(j)
	if err != nil {
		t.Fatal(err)
	}
	return job
}

func scriptJob(name, path string) NewJob {
	b, _ := json.Marshal(map[string]any{"path": path})
	return NewJob{Name: name, Expression: "*/5 * * * *", Timezone: "UTC", Kind: Script, Payload: string(b), RoomID: "!r:t"}
}

// fakeRunner counts pumps; the real TaskRunner's Pump starts queued tasks.
type fakeRunner struct {
	mu    sync.Mutex
	pumps int
}

func (f *fakeRunner) Pump() { f.mu.Lock(); f.pumps++; f.mu.Unlock() }

type notices struct {
	mu   sync.Mutex
	list []string
}

func (n *notices) add(_ *Job, e string) { n.mu.Lock(); n.list = append(n.list, e); n.mu.Unlock() }
func (n *notices) get() []string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return append([]string(nil), n.list...)
}

func newScheduler(t *testing.T, dir string) (*Scheduler, *Store, *tasks.Store, *fakeRunner, *notices) {
	t.Helper()
	d := openDB(t, filepath.Join(dir, "db.sqlite"))
	store := newStore(t, d)
	ts, err := tasks.NewStore(d)
	if err != nil {
		t.Fatal(err)
	}
	r := &fakeRunner{}
	n := &notices{}
	s := New(store, ts, r, dir, n.add)
	t.Cleanup(func() { s.Shutdown(); s.wait() })
	return s, store, ts, r, n
}

func writeScript(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}
}

func TestStorePersistsJobsPreventsDuplicateRunsControlsOverlap(t *testing.T) {
	path := filepath.Join(t.TempDir(), "db.sqlite")
	d, err := db.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	s := newStore(t, d)
	j := mustAdd(t, s, NewJob{Name: "daily", Expression: "0 9 * * *", Timezone: "UTC", Kind: Agent, Payload: `{"goal":"work"}`, RoomID: "!r"})
	if len(s.List()) != 1 {
		t.Fatal("list")
	}
	r, err := s.Start(j.ID, "2025-01-01T09:00:00.000Z", "queued")
	if err != nil || r == nil {
		t.Fatal(r, err)
	}
	if dup, err := s.Start(j.ID, "2025-01-01T09:00:00.000Z", ""); dup != nil || err != nil {
		t.Fatal("duplicate run", dup, err)
	}
	if !s.ActiveRun(j.ID) {
		t.Fatal("active")
	}
	s.Finish(r.ID, "succeeded", FinishFields{})
	d.Close()
	d = openDB(t, path)
	s = newStore(t, d)
	if s.List()[0].Name != "daily" || s.History(j.ID, RunHistoryKept)[0].Status != "succeeded" {
		t.Fatal("reopen")
	}
	if !s.Enable(j.ID, false) || s.Get(j.ID).Enabled != 0 {
		t.Fatal("enable")
	}
	if !s.Remove(j.ID) || s.Remove(j.ID) || s.Enable(j.ID, true) || s.Get(j.ID) != nil {
		t.Fatal("remove")
	}
}

func TestAddValidatesAndDefaults(t *testing.T) {
	s := newStore(t, openDB(t, ":memory:"))
	j := mustAdd(t, s, NewJob{Name: "  spaced  ", Expression: " 0 9 * * * ", Timezone: "America/Toronto", Kind: Script, Payload: `{"path":"x"}`, RoomID: "!r"})
	if j.Name != "spaced" || j.Expression != "0 9 * * *" || j.Enabled != 1 || j.AllowOverlap != 0 || j.TimeoutSeconds != 1800 || j.CreatedAt == "" || j.UpdatedAt == "" {
		t.Fatalf("%+v", j)
	}
	off := false
	j2 := mustAdd(t, s, NewJob{Name: "b", Expression: "* * * * *", Timezone: "UTC", Kind: Agent, Payload: "{}", RoomID: "!r", Enabled: &off, AllowOverlap: true, TimeoutSeconds: 60.0})
	if j2.Enabled != 0 || j2.AllowOverlap != 1 || j2.TimeoutSeconds != 60 {
		t.Fatalf("%+v", j2)
	}
	bad := map[string]NewJob{
		"cron must have 5 fields: minute hour day month weekday": {Name: "c", Expression: "* *", Timezone: "UTC", Kind: Script, Payload: "{}", RoomID: "!r"},
		"invalid timezone: Nope/Nope":                            {Name: "c", Expression: "* * * * *", Timezone: "Nope/Nope", Kind: Script, Payload: "{}", RoomID: "!r"},
		"name, payload and roomId required":                      {Name: " ", Expression: "* * * * *", Timezone: "UTC", Kind: Script, Payload: "{}", RoomID: "!r"},
		"timeoutSeconds must be 1..86400":                        {Name: "c", Expression: "* * * * *", Timezone: "UTC", Kind: Script, Payload: "{}", RoomID: "!r", TimeoutSeconds: 86401},
	}
	for want, j := range bad {
		if _, err := s.Add(j); err == nil || err.Error() != want {
			t.Errorf("want %q got %v", want, err)
		}
	}
	for _, v := range []any{0, 1.5, "60", true} {
		if _, err := s.Add(NewJob{Name: "t", Expression: "* * * * *", Timezone: "UTC", Kind: Script, Payload: "{}", RoomID: "!r", TimeoutSeconds: v}); err == nil {
			t.Errorf("timeout %v accepted", v)
		}
	}
	// the schema rejects unknown kinds and duplicate names
	if _, err := s.Add(NewJob{Name: "k", Expression: "* * * * *", Timezone: "UTC", Kind: "bogus", Payload: "{}", RoomID: "!r"}); err == nil {
		t.Error("bad kind accepted")
	}
	if _, err := s.Add(NewJob{Name: "b", Expression: "* * * * *", Timezone: "UTC", Kind: Script, Payload: "{}", RoomID: "!r"}); err == nil {
		t.Error("duplicate name accepted")
	}
}

func TestWriteWaitsForConcurrentWriter(t *testing.T) {
	// Every process on the box writes the same file, so the losing writer has to wait
	// for the lock rather than fail with SQLITE_BUSY.
	path := filepath.Join(t.TempDir(), "db.sqlite")
	store := newStore(t, openDB(t, path))
	holder := openDB(t, path)
	if _, err := holder.Exec("begin immediate"); err != nil {
		t.Fatal(err)
	}
	if _, err := holder.Exec("create table if not exists lock_probe (id integer primary key)"); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		time.Sleep(250 * time.Millisecond)
		_, err := holder.Exec("commit")
		done <- err
	}()
	started := time.Now()
	job, err := store.Add(scriptJob("waits", "x"))
	waited := time.Since(started)
	if err != nil || job.ID <= 0 {
		t.Fatal("the write must succeed, not fail with SQLITE_BUSY:", err)
	}
	if waited < 150*time.Millisecond {
		t.Fatalf("expected the write to wait for the other writer, waited %v", waited)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// settle waits for background script runs.
func settle(s *Scheduler, store *Store, jobID int64) {
	for i := 0; i < 500; i++ {
		h := store.History(jobID, 1)
		if len(h) > 0 && h[0].Status != "running" {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestFailedScriptCapturesStdoutAndStderr(t *testing.T) {
	dir := t.TempDir()
	writeScript(t, filepath.Join(dir, "fail.sh"), "#!/bin/sh\necho useful-stdout\necho useful-stderr >&2\nexit 7\n")
	s, store, _, _, n := newScheduler(t, dir)
	job := mustAdd(t, store, scriptJob("observable-failure", "fail.sh"))
	res, err := s.RunNow(job.ID)
	if err != nil || res.Run == 0 || res.Task != 0 {
		t.Fatal(res, err)
	}
	settle(s, store, job.ID)
	s.wait()

	run := store.History(job.ID, RunHistoryKept)[0]
	if run.Status != "failed" || run.ExitCode == nil || *run.ExitCode != 7 {
		t.Fatalf("%+v", run)
	}
	if !strings.Contains(*run.Output, "useful-stdout") || !strings.Contains(*run.Output, "useful-stderr") {
		t.Fatal(*run.Output)
	}
	if *run.Error != "exited 7" || run.FinishedAt == nil || !strings.Contains(run.ScheduledFor, "#manual-") {
		t.Fatalf("%+v", run)
	}
	ns := n.get()
	if len(ns) != 1 || !regexp.MustCompile(`^exited 7\n\nOutput tail:`).MatchString(ns[0]) ||
		!strings.Contains(ns[0], "useful-stdout") || !strings.Contains(ns[0], "useful-stderr") {
		t.Fatal(ns)
	}
	display := FormatScheduleHistory([]*Run{run})
	if !strings.Contains(display, "output (stdout/stderr):") || !strings.Contains(display, "useful-stderr") {
		t.Fatal(display)
	}
}

func TestFailingJobReportedOncePerStreak(t *testing.T) {
	dir := t.TempDir()
	flag := filepath.Join(dir, "ok")
	writeScript(t, filepath.Join(dir, "flaky.sh"), "#!/bin/sh\n[ -e "+flag+" ] && exit 0\nexit 1\n")
	s, store, _, _, n := newScheduler(t, dir)
	job := mustAdd(t, store, scriptJob("flaky", "flaky.sh"))
	runOnce := func() {
		if _, err := s.RunNow(job.ID); err != nil {
			t.Fatal(err)
		}
		time.Sleep(2 * time.Millisecond) // manual runs are keyed by the millisecond
		settle(s, store, job.ID)
		s.wait()
	}
	runOnce()
	runOnce()
	runOnce()
	if ns := n.get(); len(ns) != 1 || !strings.Contains(ns[0], "not reported until it succeeds") {
		t.Fatal(ns)
	}
	writeScript(t, flag, "")
	runOnce()
	os.Remove(flag)
	runOnce()
	if ns := n.get(); len(ns) != 2 {
		t.Fatal(ns)
	}
	if h := store.History(job.ID, 10); h[1].Status != "succeeded" || *h[1].ExitCode != 0 || h[1].Error != nil || *h[1].Output != "" {
		t.Fatalf("%+v", h[1])
	}
}

func TestScriptFailureNoticeBoundedAndSanitized(t *testing.T) {
	notice := FormatScriptFailure("exited 1", "old-marker"+strings.Repeat("x", 3000)+"\nAuthorization: Bearer secret-token\naccess_token=also-secret\ntail-marker")
	if len(notice) >= 2600 {
		t.Fatal(len(notice))
	}
	for _, bad := range []string{"old-marker", "secret-token", "also-secret"} {
		if strings.Contains(notice, bad) {
			t.Fatal(bad)
		}
	}
	for _, good := range []string{"Authorization: [REDACTED]", "access_token=[REDACTED]", "tail-marker", "…[truncated]\n"} {
		if !strings.Contains(notice, good) {
			t.Fatal(good, notice)
		}
	}
	// more credential forms, colour codes and control characters
	got := FormatScriptFailure("\x1b[31mboom\x1b[0m", `Bearer abc.def client_secret: "s3"  API-KEY='k' password=pw x`+"\x07")
	want := "boom\n\nOutput tail:\nBearer [REDACTED] client_secret: \"[REDACTED]\"  API-KEY='[REDACTED]' password=[REDACTED] x"
	if got != want {
		t.Fatalf("%q", got)
	}
	if FormatScriptFailure("  exited 2 ", " \n ") != "exited 2" {
		t.Fatal("no output")
	}
}

func TestScheduleHistoryDisplayBoundsOutput(t *testing.T) {
	out := "old-marker" + strings.Repeat("x", 20_000) + "tail-marker"
	e := "exited 1"
	run := &Run{ID: 1, Status: "failed", ScheduledFor: "2026-09-24T01:00:00Z", Error: &e, Output: &out}
	display := FormatScheduleHistory([]*Run{run})
	if len(display) > 12_000 || strings.Contains(display, "old-marker") || !strings.Contains(display, "tail-marker") {
		t.Fatal(len(display))
	}
	if !strings.HasPrefix(display, "#1 [failed] 2026-09-24T01:00:00Z — exited 1\noutput (stdout/stderr):\n") {
		t.Fatal(display[:80])
	}
	if FormatScheduleHistory(nil) != "no runs" {
		t.Fatal("no runs")
	}
	// many runs: the total is capped and marked
	runs := []*Run{}
	for i := 0; i < 10; i++ {
		runs = append(runs, &Run{ID: int64(i), Status: "succeeded", ScheduledFor: "t", Output: &out})
	}
	display = FormatScheduleHistory(runs)
	if lenUTF16(display) > 12_000 || !strings.HasSuffix(display, "\n…[truncated]") {
		t.Fatal(lenUTF16(display))
	}
	empty := "  "
	if got := FormatScheduleHistory([]*Run{{ID: 2, Status: "running", ScheduledFor: "s", Output: &empty}, {ID: 1, Status: "ok", ScheduledFor: "r"}}); got != "#2 [running] s\n#1 [ok] r" {
		t.Fatalf("%q", got)
	}
}

func TestFinishedRunsArePruned(t *testing.T) {
	store := newStore(t, openDB(t, ":memory:"))
	job := mustAdd(t, store, scriptJob("noisy", "x"))
	out := strings.Repeat("x", 1000)
	for i := 0; i < RunHistoryKept+20; i++ {
		run, err := store.Start(job.ID, "2026-01-01T00:"+pad2(i)+":00Z", "")
		if err != nil {
			t.Fatal(err)
		}
		store.Finish(run.ID, "succeeded", FinishFields{Output: &out})
	}
	if got := len(store.History(job.ID, 1000)); got != RunHistoryKept {
		t.Fatal(got)
	}
	// the newest run survives, the oldest is gone
	if newest := store.History(job.ID, 1)[0]; newest.ScheduledFor != "2026-01-01T00:69:00Z" {
		t.Fatal(newest.ScheduledFor)
	}
}

func pad2(i int) string { return fmt.Sprintf("%02d", i) }

func TestFinishCapsOutputAndError(t *testing.T) {
	store := newStore(t, openDB(t, ":memory:"))
	job := mustAdd(t, store, scriptJob("big", "x"))
	run, _ := store.Start(job.ID, "a", "")
	out := "head" + strings.Repeat("o", 60_000)
	e := "head" + strings.Repeat("e", 5000)
	store.Finish(run.ID, "failed", FinishFields{Output: &out, Error: &e, ExitCode: db.Ptr(3)})
	got := store.History(job.ID, 1)[0]
	if len(*got.Output) != 50_000 || len(*got.Error) != 4000 || *got.ExitCode != 3 {
		t.Fatal(len(*got.Output), len(*got.Error))
	}
	if store.PreviousStatus(job.ID, run.ID+1) != "failed" || store.PreviousStatus(job.ID, run.ID) != "" {
		t.Fatal("previous status")
	}
	// all jobs' history
	if len(store.History(0, 10)) != 1 {
		t.Fatal("history(0)")
	}
	if n := store.FailOrphans("x"); n != 0 {
		t.Fatal(n)
	}
}

func TestAgentJobQueuesTaskAndReconciles(t *testing.T) {
	dir := t.TempDir()
	s, store, ts, r, n := newScheduler(t, dir)
	job := mustAdd(t, store, NewJob{Name: "a", Expression: "0 9 * * *", Timezone: "UTC", Kind: Agent, Payload: `{"goal":"summarise inbox","context":"be brief"}`, RoomID: "!r"})
	res, err := s.RunNow(job.ID)
	if err != nil || res.Run == 0 || res.Task == 0 {
		t.Fatal(res, err)
	}
	b, _ := json.Marshal(res)
	if string(b) != `{"run":`+itoa(res.Run)+`,"task":`+itoa(res.Task)+`}` {
		t.Fatal(string(b))
	}
	task := ts.Get(res.Task)
	if task.Goal != "summarise inbox" || tasks.Str(task.Context) != "be brief" || task.RoomID != "!r" || task.Kind != tasks.Ephemeral {
		t.Fatalf("%+v", task)
	}
	if r.pumps != 1 {
		t.Fatal(r.pumps)
	}
	run := store.History(job.ID, 1)[0]
	if run.Status != "queued" || run.TaskID == nil || *run.TaskID != res.Task {
		t.Fatalf("%+v", run)
	}
	// overlap: a second run waits for the first
	if res2, _ := s.RunNow(job.ID); res2.Skipped != "previous run active" {
		t.Fatal(res2)
	}
	b, _ = json.Marshal(LaunchResult{Skipped: "previous run active"})
	if string(b) != `{"skipped":"previous run active"}` {
		t.Fatal(string(b))
	}
	// a still-running task marks the run running and leaves it open
	ts.SetStatus(res.Task, tasks.Running, tasks.StatusFields{})
	s.reconcile()
	if store.History(job.ID, 1)[0].Status != "running" {
		t.Fatal("reconciled too early, or not marked running")
	}
	ts.SetStatus(res.Task, tasks.Done, tasks.StatusFields{Result: "3 emails"})
	s.reconcile()
	run = store.History(job.ID, 1)[0]
	if run.Status != "succeeded" || *run.Output != "3 emails" || run.Error != nil {
		t.Fatalf("%+v", run)
	}
	// a stopped task fails the run with "task stopped"
	time.Sleep(2 * time.Millisecond)
	res, _ = s.RunNow(job.ID)
	ts.SetStatus(res.Task, tasks.Stopped, tasks.StatusFields{})
	s.reconcile()
	run = store.History(job.ID, 1)[0]
	if run.Status != "failed" || *run.Error != "task stopped" || run.Output != nil {
		t.Fatalf("%+v", run)
	}
	if len(n.get()) != 0 {
		t.Fatal("agent task failures are reported by the runner, not here")
	}
}

func itoa(i int64) string { b, _ := json.Marshal(i); return string(b) }

func TestAgentJobWithoutGoalFails(t *testing.T) {
	s, store, _, r, n := newScheduler(t, t.TempDir())
	job := mustAdd(t, store, NewJob{Name: "a", Expression: "0 9 * * *", Timezone: "UTC", Kind: Agent, Payload: `{"context":"x"}`, RoomID: "!r"})
	if _, err := s.RunNow(job.ID); err == nil || err.Error() != "agent payload requires goal" {
		t.Fatal(err)
	}
	run := store.History(job.ID, 1)[0]
	if run.Status != "failed" || *run.Error != "agent payload requires goal" || r.pumps != 0 {
		t.Fatalf("%+v", run)
	}
	if ns := n.get(); len(ns) != 1 || !strings.HasPrefix(ns[0], "agent payload requires goal\n\n(Further failures") {
		t.Fatal(ns)
	}
	if _, err := s.RunNow(999); !errors.Is(err, ErrNotFound) || err.Error() != "schedule not found" {
		t.Fatal(err)
	}
}

func TestScriptPayloadAndPathChecks(t *testing.T) {
	dir := t.TempDir()
	scripts := filepath.Join(dir, "scripts")
	os.Mkdir(scripts, 0o755)
	writeScript(t, filepath.Join(dir, "outside.sh"), "#!/bin/sh\nexit 0\n")
	writeScript(t, filepath.Join(scripts, "args.sh"), "#!/bin/sh\necho \"$1|$2|$3|$PWD|$NEOPOKE_TEST_SECRET\"\n")
	os.Symlink(filepath.Join(dir, "outside.sh"), filepath.Join(scripts, "link.sh"))
	t.Setenv("NEOPOKE_TEST_SECRET", "leak")

	d := openDB(t, filepath.Join(dir, "db.sqlite"))
	store := newStore(t, d)
	ts, _ := tasks.NewStore(d)
	n := &notices{}
	s := New(store, ts, &fakeRunner{}, scripts, n.add)
	defer func() { s.Shutdown(); s.wait() }()

	realScripts, _ := filepath.EvalSymlinks(scripts)
	cases := []struct{ payload, wantErr string }{
		{`{"path":"../outside.sh"}`, "script is outside approved scripts directory"},
		{`{"path":"` + filepath.Join(dir, "outside.sh") + `"}`, "script is outside approved scripts directory"},
		{`{"path":"link.sh"}`, "script is outside approved scripts directory"}, // symlinks are resolved
		{`{"path":"missing.sh"}`, "ENOENT: no such file or directory, realpath '" + filepath.Join(realScripts, "missing.sh") + "'"},
		{`{}`, "script payload requires path and optional args array"},
		{`{"path":"args.sh","args":"x"}`, "script payload requires path and optional args array"},
	}
	for i, c := range cases {
		job := mustAdd(t, store, NewJob{Name: "c" + itoa(int64(i)), Expression: "* * * * *", Timezone: "UTC", Kind: Script, Payload: c.payload, RoomID: "!r"})
		s.RunNow(job.ID)
		s.wait()
		run := store.History(job.ID, 1)[0]
		if run.Status != "failed" || run.Error == nil || *run.Error != c.wantErr {
			t.Errorf("%s: %+v %v", c.payload, run, tasks.Str(run.Error))
		}
	}
	job := mustAdd(t, store, NewJob{Name: "args", Expression: "* * * * *", Timezone: "UTC", Kind: Script, Payload: `{"path":"args.sh","args":["a b",2,true]}`, RoomID: "!r"})
	s.RunNow(job.ID)
	s.wait()
	run := store.History(job.ID, 1)[0]
	root, _ := filepath.EvalSymlinks(scripts)
	if run.Status != "succeeded" || *run.Output != "a b|2|true|"+root+"|\n" {
		t.Fatalf("%+v %q", run, tasks.Str(run.Output))
	}
}

func TestScriptTimeoutAndShutdownAbort(t *testing.T) {
	dir := t.TempDir()
	writeScript(t, filepath.Join(dir, "slow.sh"), "#!/bin/sh\necho started\nexec sleep 30\n")
	s, store, _, _, n := newScheduler(t, dir)
	j := scriptJob("slow", "slow.sh")
	j.TimeoutSeconds = 1
	job := mustAdd(t, store, j)
	start := time.Now()
	s.RunNow(job.ID)
	s.wait()
	if time.Since(start) > 10*time.Second {
		t.Fatal("timeout did not kill")
	}
	run := store.History(job.ID, 1)[0]
	if run.Status != "failed" || *run.Error != "The operation was aborted" || run.ExitCode != nil || !strings.Contains(*run.Output, "started") {
		t.Fatalf("%+v", run)
	}
	if ns := n.get(); len(ns) != 1 || !strings.HasPrefix(ns[0], "The operation was aborted\n\nOutput tail:\nstarted") {
		t.Fatal(ns)
	}
	// shutdown kills a running script the same way
	job2 := mustAdd(t, store, scriptJob("slow2", "slow.sh"))
	s.RunNow(job2.ID)
	for i := 0; i < 200; i++ {
		s.mu.Lock()
		c := len(s.cancels)
		s.mu.Unlock()
		if c > 0 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	s.Shutdown()
	s.wait()
	if run := store.History(job2.ID, 1)[0]; run.Status != "failed" || *run.Error != "daemon stopped before it finished" {
		t.Fatalf("%+v", run)
	}
	if ns := n.get(); len(ns) != 1 {
		t.Fatalf("a deploy's shutdown reported as a script failure: %q", ns)
	}
}

func TestTickLaunchesDueJobsOncePerMinute(t *testing.T) {
	dir := t.TempDir()
	writeScript(t, filepath.Join(dir, "ok.sh"), "#!/bin/sh\nexit 0\n")
	s, store, ts, r, _ := newScheduler(t, dir)
	due := mustAdd(t, store, NewJob{Name: "due", Expression: "30 9 * * *", Timezone: "America/Toronto", Kind: Script, Payload: `{"path":"ok.sh"}`, RoomID: "!r"})
	notDue := mustAdd(t, store, NewJob{Name: "later", Expression: "31 9 * * *", Timezone: "America/Toronto", Kind: Script, Payload: `{"path":"ok.sh"}`, RoomID: "!r"})
	off := false
	disabled := mustAdd(t, store, NewJob{Name: "off", Expression: "* * * * *", Timezone: "UTC", Kind: Script, Payload: `{"path":"ok.sh"}`, RoomID: "!r", Enabled: &off})
	agent := mustAdd(t, store, NewJob{Name: "agent", Expression: "30 14 * * *", Timezone: "UTC", Kind: Agent, Payload: `{"goal":"g"}`, RoomID: "!r"})

	now := at("2025-01-06T14:30:20Z") // 9:30 in Toronto
	s.Now = func() time.Time { return now }
	s.tick()
	s.wait()
	now = now.Add(15 * time.Second) // same minute: no second run
	s.tick()
	s.wait()
	h := store.History(due.ID, 10)
	if len(h) != 1 || h[0].ScheduledFor != "2025-01-06T14:30:00.000Z" || h[0].Status != "succeeded" {
		t.Fatalf("%+v", h)
	}
	if len(store.History(notDue.ID, 10)) != 0 || len(store.History(disabled.ID, 10)) != 0 {
		t.Fatal("ran a job that was not due")
	}
	ah := store.History(agent.ID, 10)
	if len(ah) != 1 || r.pumps != 1 {
		t.Fatal(ah, r.pumps)
	}
	// the next tick reconciles the agent run once its task is done
	ts.SetStatus(*ah[0].TaskID, tasks.Failed, tasks.StatusFields{Error: "boom"})
	s.tick()
	if got := store.History(agent.ID, 1)[0]; got.Status != "failed" || *got.Error != "boom" {
		t.Fatalf("%+v", got)
	}
}

func TestStartFailsOrphans(t *testing.T) {
	dir := t.TempDir()
	s, store, _, _, _ := newScheduler(t, dir)
	job := mustAdd(t, store, scriptJob("o", "x"))
	store.Start(job.ID, "a", "running")
	store.Start(job.ID, "b", "queued")
	s.Interval = time.Hour
	s.Now = func() time.Time { return at("2025-01-06T14:31:00Z") } // */5: not due
	s.Start()
	for _, r := range store.History(job.ID, 10) {
		if r.Status != "failed" || *r.Error != "daemon restarted" {
			t.Fatalf("%+v", r)
		}
	}
}

func TestJobFromBody(t *testing.T) {
	j, err := JobFromBody([]byte(`{"name":"n","expression":"* * * * *","kind":"script","payload":{"path":"a.sh","args":["x"]},"roomId":"!r","enabled":false,"allowOverlap":1,"timeoutSeconds":60}`))
	if err != nil {
		t.Fatal(err)
	}
	if j.Name != "n" || j.Timezone != "UTC" || j.Kind != Script || j.Payload != `{"path":"a.sh","args":["x"]}` || j.RoomID != "!r" ||
		j.Enabled == nil || *j.Enabled || !j.AllowOverlap {
		t.Fatalf("%+v", j)
	}
	if v, err := timeoutOf(j.TimeoutSeconds); err != nil || v != 60 {
		t.Fatal(v, err)
	}
	j, _ = JobFromBody([]byte(`{"name":5,"payload":null,"enabled":0,"allowOverlap":"","timeoutSeconds":"60"}`))
	if j.Name != "5" || j.Payload != "{}" || j.Enabled != nil || j.AllowOverlap || j.Expression != "" {
		t.Fatalf("%+v", j)
	}
	if _, err := timeoutOf(j.TimeoutSeconds); err == nil {
		t.Fatal("string timeout accepted")
	}
	j, _ = JobFromBody([]byte(`{}`))
	if !reflect.DeepEqual(j, NewJob{Timezone: "UTC", Payload: "{}"}) {
		t.Fatalf("%+v", j)
	}
	if _, err := JobFromBody([]byte(`nope`)); err == nil {
		t.Fatal("bad json")
	}
}

func TestRunsEndOnceAndOrphansFollowTheirTask(t *testing.T) {
	if err := Runs.Check(RunSucceeded, RunFailed); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	s, store, ts, _, _ := newScheduler(t, dir)
	job := mustAdd(t, store, NewJob{Name: "a", Expression: "0 9 * * *", Timezone: "UTC", Kind: Agent, Payload: `{"goal":"g"}`, RoomID: "!r"})
	res, err := s.RunNow(job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !store.Finish(res.Run, RunFailed, FinishFields{Error: db.Ptr("first")}) || store.Finish(res.Run, RunSucceeded, FinishFields{}) {
		t.Fatal("a run ended twice")
	}
	res2, _ := s.RunNow(job.ID)
	if res2.Run == 0 {
		t.Fatalf("second run skipped: %+v", res2)
	}
	store.Start(job.ID, "a script's run", RunRunning)
	if store.FailOrphans("daemon restarted") != 1 {
		t.Fatal("only the run with no task is an orphan")
	}
	for _, r := range store.History(job.ID, 10) {
		if r.ID == res2.Run && r.Status != RunQueued {
			t.Fatalf("an agent run was failed at restart: %+v", r)
		}
	}
	ts.SetStatus(res2.Task, tasks.Failed, tasks.StatusFields{Error: "daemon restarted"})
	s.reconcile()
	for _, r := range store.History(job.ID, 10) {
		if r.ID == res2.Run && r.Status != RunFailed {
			t.Fatalf("run not closed with its task: %+v", r)
		}
	}
}
