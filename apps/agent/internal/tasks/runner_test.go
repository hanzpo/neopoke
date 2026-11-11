package tasks

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type runnerHarness struct {
	store    *Store
	r        *Runner
	mu       sync.Mutex
	finished []*Task
	blocked  []blockedCall
	audit    []map[string]any
}

func (h *runnerHarness) counts() (int, int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.finished), len(h.blocked)
}

func setupRunner(t *testing.T, max int, extra func(*RunnerOptions)) *runnerHarness {
	t.Helper()
	bin, err := filepath.Abs("testdata/fakeworker.py")
	if err != nil {
		t.Fatal(err)
	}
	h := &runnerHarness{store: newStore(t)}
	opts := RunnerOptions{
		Workspace:        t.TempDir(),
		WorkerPromptFile: "/prompts/worker.md",
		WorkerExtensions: []string{"/tools.ts"},
		WorkerEnv:        map[string]string{"NEOPOKE_ROLE": "worker"},
		WorkerModel:      func() string { return "cheap/model" },
		MaxConcurrent:    func() int { return max },
		PiBin:            bin,
		StopGrace:        10 * time.Millisecond,
		Audit: func(e map[string]any) {
			h.mu.Lock()
			h.audit = append(h.audit, e)
			h.mu.Unlock()
		},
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
	}
	if extra != nil {
		extra(&opts)
	}
	h.r = NewRunner(h.store, opts)
	t.Cleanup(h.r.Shutdown)
	return h
}

func TestRunnerRunsAWorkerToItsReport(t *testing.T) {
	out := filepath.Join(t.TempDir(), "worker.json")
	h := setupRunner(t, 3, func(o *RunnerOptions) { o.WorkerEnv["FAKE_OUT"] = out })
	task, _ := h.store.Create("!r", "find the due date", "econ 371", CreateOptions{})
	h.r.Pump()
	waitFor(func() bool { return h.store.Get(task.ID).Status == Done })
	got := h.store.Get(task.ID)
	if got.Status != Done || Str(got.Result) != "report: find the due date" {
		t.Fatalf("task = %s %q %q", got.Status, Str(got.Result), Str(got.Error))
	}
	waitFor(func() bool { f, _ := h.counts(); return f == 1 })
	if f, _ := h.counts(); f != 1 {
		t.Fatal("onFinished not called once")
	}
	// The worker was told about its task and where its artifacts go.
	var seen struct {
		Args        []string `json:"args"`
		ArtifactDir string   `json:"artifact_dir"`
		Role        string   `json:"role"`
	}
	raw, err := os.ReadFile(out)
	if err != nil || json.Unmarshal(raw, &seen) != nil {
		t.Fatalf("worker record: %v", err)
	}
	args := strings.Join(seen.Args, "\x00")
	for _, want := range []string{"--name\x00task-1", "--append-system-prompt\x00/prompts/worker.md", "--append-system-prompt\x00## Task #1\n\nGoal: find the due date\n\nContext from the manager:\necon 371", "-e\x00/tools.ts", "--model\x00cheap/model"} {
		if !strings.Contains(args, want) {
			t.Errorf("args lack %q: %q", want, seen.Args)
		}
	}
	if !strings.HasSuffix(seen.ArtifactDir, filepath.Join(".artifacts", "task-1")) || seen.Role != "worker" {
		t.Fatalf("env = %+v", seen)
	}
	// Progress, audit and the conversation log.
	if Str(got.Progress) != "using bash" {
		t.Fatalf("progress = %q", Str(got.Progress))
	}
	h.mu.Lock()
	audit := h.audit
	h.mu.Unlock()
	if len(audit) != 1 || audit[0]["actor"] != "worker" || audit[0]["task"] != task.ID || audit[0]["tool"] != "bash" {
		t.Fatalf("audit = %v", audit)
	}
	log := h.store.Log(task.ID, 10)
	if len(log) != 2 || log[0].Text != "find the due date\n\necon 371" || log[0].Role != "user" || log[1].Text != "report: find the due date" {
		t.Fatalf("log = %+v", log)
	}
}

func TestRunnerBlockedWorkerResumesWithTheAnswer(t *testing.T) {
	h := setupRunner(t, 3, nil)
	task, _ := h.store.Create("!r", "block on a branch", "", CreateOptions{})
	h.r.Pump()
	waitFor(func() bool { return h.store.Get(task.ID).Status == Blocked })
	got := h.store.Get(task.ID)
	if got.Status != Blocked || Str(got.Progress) != "waiting on: which branch?" {
		t.Fatalf("task = %s %q", got.Status, Str(got.Progress))
	}
	waitFor(func() bool { _, b := h.counts(); return b == 1 })
	h.mu.Lock()
	q := h.blocked[0].question
	h.mu.Unlock()
	if q != "which branch?" {
		t.Fatalf("question = %q", q)
	}
	msg := h.r.Message(task.ID, "use main", []Picture{{Mime: "image/png", Data: []byte("png"), Path: "/w/chat-media/x.png"}})
	if msg != "resumed task #1" {
		t.Fatalf("message = %q", msg)
	}
	waitFor(func() bool { return h.store.Get(task.ID).Status == Done })
	if r := Str(h.store.Get(task.ID).Result); r != "done with use main\n[Picture: /w/chat-media/x.png] +1 images" {
		t.Fatalf("result = %q", r)
	}
	if m := h.r.Message(task.ID, "more", nil); m != "task #1 has no live worker" {
		t.Fatalf("after done = %q", m)
	}
	evs := h.store.Events(task.ID, 50)
	steer := false
	for _, e := range evs {
		steer = steer || (e.Kind == "steer" && e.Text == "use main\n[Picture: /w/chat-media/x.png]")
	}
	if !steer {
		t.Fatal("steer event missing")
	}
}

func TestRunnerConcurrencyCapStopAndSteer(t *testing.T) {
	h := setupRunner(t, 1, nil)
	a, _ := h.store.Create("!r", "hang one", "", CreateOptions{})
	b, _ := h.store.Create("!r", "second", "", CreateOptions{})
	h.r.Pump()
	h.r.Pump()
	if h.store.Get(a.ID).Status != Running || h.store.Get(b.ID).Status != Queued {
		t.Fatal("the cap holds the second task in the queue")
	}
	waitFor(func() bool { w := h.r.worker(a.ID); return w != nil && w.Busy() })
	if m := h.r.Message(a.ID, "faster", nil); m != "steered task #1" {
		t.Fatalf("steer = %q", m)
	}
	if m := h.r.Stop(b.ID); m != "task #2 removed from queue" {
		t.Fatalf("stop queued = %q", m)
	}
	c, _ := h.store.Create("!r", "third", "", CreateOptions{})
	if m := h.r.Stop(a.ID); m != "stopping task #1" {
		t.Fatalf("stop = %q", m)
	}
	// Once the stopped worker is closed, the queue moves on.
	waitFor(func() bool { return h.store.Get(c.ID).Status == Done })
	if h.store.Get(a.ID).Status != Stopped || h.store.Get(c.ID).Status != Done {
		t.Fatalf("a %s c %s", h.store.Get(a.ID).Status, h.store.Get(c.ID).Status)
	}
	if m := h.r.Stop(a.ID); m != "task #1 is not running (stopped)" {
		t.Fatalf("stop again = %q", m)
	}
	if m := h.r.Stop(42); m != "no task #42" {
		t.Fatal(m)
	}
	if f, _ := h.counts(); f != 1 {
		t.Fatalf("a stopped task is not reported finished: %d", f)
	}
}

func TestRunnerWorkerDeathFailsTheTask(t *testing.T) {
	h := setupRunner(t, 3, nil)
	task, _ := h.store.Create("!r", "die now", "", CreateOptions{})
	h.r.Pump()
	waitFor(func() bool { return h.store.Get(task.ID).Status == Failed })
	got := h.store.Get(task.ID)
	if got.Status != Failed || Str(got.Error) != "pi exited with code 3" {
		t.Fatalf("task = %s %q", got.Status, Str(got.Error))
	}
	waitFor(func() bool { f, _ := h.counts(); return f == 1 })
	if f, _ := h.counts(); f != 1 {
		t.Fatal("onFinished")
	}
}

func TestRunnerMissingBinaryFailsTheTask(t *testing.T) {
	h := setupRunner(t, 3, func(o *RunnerOptions) { o.PiBin = filepath.Join(t.TempDir(), "no-pi") })
	task, _ := h.store.Create("!r", "x", "", CreateOptions{})
	h.r.Pump()
	waitFor(func() bool { return h.store.Get(task.ID).Status == Failed })
	if h.store.Get(task.ID).Status != Failed {
		t.Fatal("not failed")
	}
}

func TestBlockedRe(t *testing.T) {
	for in, want := range map[string]string{
		"BLOCKED: which branch?":                    "which branch?",
		"Looked around.\n  BLOCKED:   need a key  ": "need a key  ",
		"BLOCKED: a\nand more":                      "a\nand more",
	} {
		m := blockedRe.FindStringSubmatch(in)
		if m == nil || m[1] != want {
			t.Errorf("%q -> %v", in, m)
		}
	}
	if blockedRe.MatchString(`reply with a line starting with "BLOCKED:" then`) {
		t.Fatal("BLOCKED: must start a line")
	}
}

// A worker that dies with the daemon is left for the next boot to fail as "daemon
// restarted", and nothing queued starts on the way down.
func TestRunnerShutdownLeavesRunningTasksForTheNextBoot(t *testing.T) {
	h := setupRunner(t, 1, nil)
	hung, _ := h.store.Create("!r", "hang on", "", CreateOptions{})
	queued, _ := h.store.Create("!r", "find it", "", CreateOptions{})
	h.r.Pump()
	waitFor(func() bool { return h.store.Get(hung.ID).Status == Running })
	h.r.Shutdown()
	time.Sleep(200 * time.Millisecond)
	if s := h.store.Get(hung.ID).Status; s != Running {
		t.Fatalf("hung task = %s, want running", s)
	}
	if s := h.store.Get(queued.ID).Status; s != Queued {
		t.Fatalf("queued task = %s, want queued", s)
	}
	if f, _ := h.counts(); f != 0 {
		t.Fatal("onFinished fired during shutdown")
	}
	h.r.Pump()
	if s := h.store.Get(queued.ID).Status; s != Queued {
		t.Fatal("pump after shutdown started a worker")
	}
}

func TestRunnerStopWhileStartingKeepsTheTaskStopped(t *testing.T) {
	h := setupRunner(t, 3, nil)
	task, _ := h.store.Create("!r", "find the due date", "", CreateOptions{})
	h.r.Pump()
	if msg := h.r.Stop(task.ID); !strings.Contains(msg, "before its worker started") && !strings.Contains(msg, "stopping") {
		t.Fatalf("stop = %q", msg)
	}
	time.Sleep(500 * time.Millisecond)
	if got := h.store.Get(task.ID); got.Status != Stopped || Str(got.Result) != "" {
		t.Fatalf("task = %s %q", got.Status, Str(got.Result))
	}
	if f, _ := h.counts(); f != 0 {
		t.Fatal("a stopped task reported as finished")
	}
	if h.r.worker(task.ID) != nil {
		t.Fatal("worker left running")
	}
}

func TestRunnerQueuedStopWins(t *testing.T) {
	h := setupRunner(t, 3, nil)
	task, _ := h.store.Create("!r", "g", "", CreateOptions{})
	h.r.Stop(task.ID)
	h.r.Pump()
	time.Sleep(200 * time.Millisecond)
	if got := h.store.Get(task.ID); got.Status != Stopped {
		t.Fatalf("status %s", got.Status)
	}
}
