package scheduler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/hanzpo/neopoke/apps/agent/internal/db"
	"github.com/hanzpo/neopoke/apps/agent/internal/tasks"
)

const (
	failureErrorChars  = 500
	failureOutputChars = 2000
	// outputKept is how much script output a run keeps (characters).
	outputKept = 50000
	// streakNote is appended to the first failure of a streak.
	streakNote = "\n\n(Further failures of this job are not reported until it succeeds again; see its run history.)"
)

var (
	ansiRe    = regexp.MustCompile(`\x1b\[[0-?]*[ -/]*[@-~]`)
	authRe    = regexp.MustCompile(`(?i)\bAuthorization\s*[:=]\s*(?:Bearer\s+)?[^\s,;]+`)
	bearerRe  = regexp.MustCompile(`(?i)\bBearer\s+[A-Za-z0-9._~+/=-]+`)
	secretRe  = regexp.MustCompile(`(?i)\b(access[_-]?token|refresh[_-]?token|client[_-]?secret|api[_-]?key|password)(\s*["']?\s*[:=]\s*["']?)([^\s"',;}]+)`)
	controlRe = regexp.MustCompile("[\x00-\x08\x0b\x0c\x0e-\x1f\x7f]")
)

func sanitize(v string) string {
	v = ansiRe.ReplaceAllString(v, "")
	v = authRe.ReplaceAllString(v, "Authorization: [REDACTED]")
	v = bearerRe.ReplaceAllString(v, "Bearer [REDACTED]")
	v = secretRe.ReplaceAllString(v, "${1}${2}[REDACTED]")
	return controlRe.ReplaceAllString(v, "")
}

// FormatScriptFailure keeps failure notices useful without forwarding an
// unbounded script log or common credential forms to Matrix/the manager. Full
// output remains in run history.
func FormatScriptFailure(errText, output string) string {
	cleanError := tailUTF16(jsTrim(sanitize(errText)), failureErrorChars)
	cleanOutput := jsTrim(sanitize(output))
	if cleanOutput == "" {
		return cleanError
	}
	truncated := lenUTF16(cleanOutput) > failureOutputChars
	tail := tailUTF16(cleanOutput, failureOutputChars)
	mark := ""
	if truncated {
		mark = "…[truncated]\n"
	}
	return cleanError + "\n\nOutput tail:\n" + mark + tail
}

// TaskRunner is what the scheduler needs from the ephemeral task runner: a nudge
// to start queued tasks.
type TaskRunner interface {
	Pump()
}

// FailureFunc is told about the first failure of a job's streak.
type FailureFunc func(job *Job, err string)

// LaunchResult is what a launch did: {"skipped": why} or {"run": id[, "task": id]}.
type LaunchResult struct {
	Skipped string `json:"skipped,omitempty"`
	Run     int64  `json:"run,omitempty"`
	Task    int64  `json:"task,omitempty"`
}

// CommandFunc builds the process for a script run. The default runs path
// directly (no shell) in dir with env, SIGTERM on cancel.
type CommandFunc func(ctx context.Context, path string, args []string, dir string, env []string) *exec.Cmd

func defaultCommand(ctx context.Context, path string, args []string, dir string, env []string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Dir = dir
	cmd.Env = env
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	// A grandchild holding the pipes must not keep a timed-out run open.
	cmd.WaitDelay = 2 * time.Second
	return cmd
}

// Scheduler fires due jobs every 15 seconds.
type Scheduler struct {
	Store      *Store
	tasks      *tasks.Store
	runner     TaskRunner
	scriptsDir string
	onFailure  FailureFunc

	// Interval is the tick period (15s); Now is the clock; Command spawns scripts.
	// Set them before Start.
	Interval time.Duration
	Now      func() time.Time
	Command  CommandFunc

	mu       sync.Mutex
	launchMu sync.Mutex
	cancels  map[int64]context.CancelFunc
	stop     chan struct{}
	stopped  bool
	wg       sync.WaitGroup
}

// New wires the schedule store to the task store and runner. scriptsDir is the
// approved scripts directory; onFailure may be nil.
func New(store *Store, ts *tasks.Store, runner TaskRunner, scriptsDir string, onFailure FailureFunc) *Scheduler {
	return &Scheduler{
		Store:      store,
		tasks:      ts,
		runner:     runner,
		scriptsDir: scriptsDir,
		onFailure:  onFailure,
		Interval:   15 * time.Second,
		Now:        time.Now,
		Command:    defaultCommand,
		cancels:    map[int64]context.CancelFunc{},
		stop:       make(chan struct{}),
	}
}

// Start fails runs orphaned by a restart, ticks once, then every Interval.
func (s *Scheduler) Start() {
	if n := s.Store.FailOrphans("daemon restarted"); n > 0 {
		log.Printf("[scheduler] marked %d orphaned run(s) failed", n)
	}
	s.tick()
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		t := time.NewTicker(s.Interval)
		defer t.Stop()
		for {
			select {
			case <-s.stop:
				return
			case <-t.C:
				s.tick()
			}
		}
	}()
}

// Shutdown stops ticking and kills running scripts. It does not wait for them.
func (s *Scheduler) Shutdown() {
	s.mu.Lock()
	if !s.stopped {
		s.stopped = true
		close(s.stop)
	}
	for _, c := range s.cancels {
		c()
	}
	s.mu.Unlock()
}

// wait blocks until background launches and script runs finish (tests).
func (s *Scheduler) wait() { s.wg.Wait() }

// ErrNotFound is RunNow's error for an unknown job.
var ErrNotFound = errors.New("schedule not found")

// RunNow launches a job immediately. Script jobs run in the background; the
// result says which run (and task) was started, or why nothing was.
func (s *Scheduler) RunNow(id int64) (LaunchResult, error) {
	j := s.Store.Get(id)
	if j == nil {
		return LaunchResult{}, ErrNotFound
	}
	return s.launch(j, db.ISO(s.Now()), true)
}

func (s *Scheduler) tick() {
	now := s.Now()
	minute := db.ISO(now.Truncate(time.Minute))
	for _, j := range s.Store.List() {
		if j.Enabled == 0 {
			continue
		}
		spec, err := ParseCron(j.Expression)
		if err != nil {
			log.Printf("[scheduler] job %q: %s", j.Name, err.Error())
			continue
		}
		if !CronMatches(spec, now, j.Timezone) {
			continue
		}
		if _, err := s.launch(j, minute, false); err != nil {
			log.Printf("[scheduler] job %q failed to launch: %s", j.Name, err.Error())
		}
	}
	s.reconcile()
}

// reconcile moves agent runs along with their tasks: running once the task starts, closed
// once it ends. A run whose task is gone, or that never got one, is failed rather than
// left open, where it would hold the job back from its next run.
func (s *Scheduler) reconcile() {
	for _, r := range s.Store.Running() {
		if r.TaskID == nil || *r.TaskID == 0 {
			// A script run has no task; an agent run gets one moments after it starts.
			j := s.Store.Get(r.JobID)
			started, err := time.Parse(time.RFC3339Nano, r.StartedAt)
			if j != nil && j.Kind == Agent && err == nil && s.Now().Sub(started) > 10*time.Minute {
				s.Store.Finish(r.ID, RunFailed, FinishFields{Error: db.Ptr("never got a task")})
			}
			continue
		}
		t := s.tasks.Get(*r.TaskID)
		if t == nil {
			s.Store.Finish(r.ID, RunFailed, FinishFields{Error: db.Ptr("its task is gone")})
			continue
		}
		if t.Status != tasks.Done && t.Status != tasks.Failed && t.Status != tasks.Stopped {
			if t.Status != tasks.Queued && r.Status == RunQueued {
				s.Store.Begin(r.ID)
			}
			continue
		}
		status := "failed"
		if t.Status == tasks.Done {
			status = "succeeded"
		}
		f := FinishFields{Output: t.Result, Error: t.Error}
		if f.Error == nil && t.Status != tasks.Done {
			f.Error = db.Ptr("task " + t.Status)
		}
		s.Store.Finish(r.ID, status, f)
	}
}

func (s *Scheduler) launch(j *Job, scheduledFor string, manual bool) (LaunchResult, error) {
	// The overlap check and the insert are one step, as they were on Node's single thread.
	s.launchMu.Lock()
	if j.AllowOverlap == 0 && s.Store.ActiveRun(j.ID) {
		s.launchMu.Unlock()
		return LaunchResult{Skipped: "previous run active"}, nil
	}
	key := scheduledFor
	if manual {
		key = fmt.Sprintf("%s#manual-%d", scheduledFor, time.Now().UnixMilli())
	}
	status := "running"
	if j.Kind == Agent {
		status = "queued"
	}
	r, err := s.Store.Start(j.ID, key, status)
	s.launchMu.Unlock()
	if err != nil {
		return LaunchResult{}, err
	}
	if r == nil {
		return LaunchResult{Skipped: "already run"}, nil
	}
	if j.Kind == Agent {
		taskID, err := s.queueAgent(j, r.ID)
		if err != nil {
			s.Store.Finish(r.ID, "failed", FinishFields{Error: db.Ptr(err.Error())})
			if manual {
				s.notifyFailure(j, r.ID, err.Error())
			} else {
				// a slow failure handler must not hold up the tick
				s.wg.Add(1)
				go func() {
					defer s.wg.Done()
					s.notifyFailure(j, r.ID, err.Error())
				}()
			}
			return LaunchResult{}, err
		}
		return LaunchResult{Run: r.ID, Task: taskID}, nil
	}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		s.runScript(j, r.ID)
	}()
	return LaunchResult{Run: r.ID}, nil
}

func (s *Scheduler) queueAgent(j *Job, runID int64) (int64, error) {
	var raw any
	if err := json.Unmarshal([]byte(j.Payload), &raw); err != nil {
		return 0, err
	}
	payload, _ := raw.(map[string]any)
	goal, _ := payload["goal"].(string)
	if goal == "" {
		return 0, errors.New("agent payload requires goal")
	}
	ctxText, _ := payload["context"].(string)
	t, err := s.tasks.Create(j.RoomID, goal, ctxText, tasks.CreateOptions{})
	if err != nil {
		return 0, err
	}
	s.Store.AttachTask(runID, t.ID)
	s.runner.Pump()
	return t.ID, nil
}

// realpath resolves symlinks like fs.realpath, with Node's error text.
func realpath(p string) (string, error) {
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	r, err := filepath.EvalSymlinks(abs)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", fmt.Errorf("ENOENT: no such file or directory, realpath '%s'", p)
		}
		return "", err
	}
	return r, nil
}

// tailBuffer keeps roughly the last max bytes written to it, safely across goroutines.
type tailBuffer struct {
	mu  sync.Mutex
	buf []byte
	max int
}

func (b *tailBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	b.buf = append(b.buf, p...)
	if len(b.buf) > 2*b.max {
		b.buf = append([]byte(nil), b.buf[len(b.buf)-b.max:]...)
	}
	b.mu.Unlock()
	return len(p), nil
}

func (b *tailBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	data := b.buf
	if len(data) > b.max {
		data = data[len(data)-b.max:]
	}
	// drop a rune cut in half by the trim
	for len(data) > 0 && data[0]&0xc0 == 0x80 && len(b.buf) > b.max {
		data = data[1:]
	}
	return tailUTF16(string(bytes.ToValidUTF8(data, []byte("�"))), outputKept)
}

func (s *Scheduler) runScript(j *Job, runID int64) {
	fail := func(msg string) {
		s.Store.Finish(runID, "failed", FinishFields{Error: db.Ptr(msg)})
		s.notifyFailure(j, runID, msg)
	}
	var raw any
	if err := json.Unmarshal([]byte(j.Payload), &raw); err != nil {
		fail(err.Error())
		return
	}
	p, _ := raw.(map[string]any)
	path, _ := p["path"].(string)
	var args []string
	switch a := p["args"].(type) {
	case nil:
	case []any:
		for _, x := range a {
			args = append(args, jsString(x))
		}
	default:
		if truthy(a) {
			fail("script payload requires path and optional args array")
			return
		}
	}
	if path == "" {
		fail("script payload requires path and optional args array")
		return
	}
	root, err := realpath(s.scriptsDir)
	if err != nil {
		fail(err.Error())
		return
	}
	target := path
	if !filepath.IsAbs(target) {
		target = filepath.Join(root, target)
	}
	target, err = realpath(target)
	if err != nil {
		fail(err.Error())
		return
	}
	rel, err := filepath.Rel(root, target)
	if err != nil || strings.HasPrefix(rel, "..") || filepath.IsAbs(rel) {
		fail("script is outside approved scripts directory")
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(j.TimeoutSeconds)*time.Second)
	defer cancel()
	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		cancel()
	} else {
		s.cancels[runID] = cancel
		s.mu.Unlock()
	}
	out := &tailBuffer{max: 4 * outputKept}
	cmd := s.Command(ctx, target, args, root, scriptEnv(root))
	cmd.Stdout, cmd.Stderr = out, out
	runErr := cmd.Run()
	s.mu.Lock()
	delete(s.cancels, runID)
	s.mu.Unlock()
	output := out.String()

	if runErr == nil {
		s.Store.Finish(runID, RunSucceeded, FinishFields{ExitCode: db.Ptr(0), Output: &output})
		return
	}
	s.mu.Lock()
	shutting := s.stopped
	s.mu.Unlock()
	if shutting && ctx.Err() != nil {
		// Killed because the daemon is stopping (a deploy), not because the script failed.
		s.Store.Finish(runID, RunFailed, FinishFields{Output: &output, Error: db.Ptr("daemon stopped before it finished")})
		return
	}
	var msg string
	var code *int
	var exitErr *exec.ExitError
	switch {
	case ctx.Err() != nil:
		// Node's AbortController kill reports this, with no exit code.
		msg = "The operation was aborted"
	case errors.As(runErr, &exitErr):
		if c := exitErr.ExitCode(); c >= 0 {
			code = &c
			msg = "exited " + strconv.Itoa(c)
		} else {
			msg = "exited null" // killed by a signal
		}
	default:
		msg = spawnError(target, runErr)
	}
	s.Store.Finish(runID, "failed", FinishFields{ExitCode: code, Output: &output, Error: &msg})
	s.notifyFailure(j, runID, FormatScriptFailure(msg, output))
}

// spawnError mimics Node's "spawn <path> EACCES" text for a process that never started.
func spawnError(target string, err error) string {
	var errno syscall.Errno
	if errors.As(err, &errno) {
		names := map[syscall.Errno]string{syscall.EACCES: "EACCES", syscall.ENOENT: "ENOENT", syscall.ENOEXEC: "ENOEXEC", syscall.EPERM: "EPERM", syscall.ENOTDIR: "ENOTDIR"}
		if n, ok := names[errno]; ok {
			return "spawn " + target + " " + n
		}
	}
	return err.Error()
}

// scriptEnv is the whole environment a script gets.
func scriptEnv(root string) []string {
	path, ok := os.LookupEnv("PATH")
	if !ok {
		path = "/usr/bin:/bin"
	}
	home, ok := os.LookupEnv("HOME")
	if !ok {
		home = root
	}
	env := []string{"PATH=" + path, "HOME=" + home}
	if v := os.Getenv("NEOPOKE_HOME"); v != "" {
		env = append(env, "NEOPOKE_HOME="+v)
	}
	if v := os.Getenv("NEOPOKE_REPO"); v != "" {
		env = append(env, "NEOPOKE_REPO="+v)
	}
	return env
}

// notifyFailure reports the first failure of a streak only. A job that runs every
// five minutes against a dead dependency (a revoked Google grant) otherwise posts
// the same failure a dozen times an hour until someone disables it, and then
// nobody remembers to re-enable it.
func (s *Scheduler) notifyFailure(j *Job, runID int64, msg string) {
	if s.Store.PreviousStatus(j.ID, runID) == "failed" {
		return
	}
	if s.onFailure != nil {
		s.onFailure(j, msg+streakNote)
	}
}
