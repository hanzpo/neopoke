// Runs tasks as worker subagents: one `pi --mode rpc` per task, full tools,
// in the shared workspace. Reports completion to whoever is listening (the
// daemon, which tells the manager, which tells the user).

package tasks

import (
	"encoding/base64"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hanzpo/neopoke/apps/agent/internal/media"
	"github.com/hanzpo/neopoke/apps/agent/internal/owner"
	"github.com/hanzpo/neopoke/apps/agent/internal/pirpc"
)

// Picture is a picture sent with a message to a task: the model gets the bytes as an
// image (ephemeral workers), and its path rides in the text for tools (both kinds).
type Picture struct {
	Mime string
	Data []byte
	Path string
}

// RunnerOptions configure the ephemeral worker runner.
type RunnerOptions struct {
	Workspace        string
	WorkerPromptFile string
	// WorkerExtensions are pi extensions to load into every worker (e.g. the browse tool).
	WorkerExtensions []string
	// WorkerEnv is extra env for workers (e.g. NEOPOKE_BROWSER_URL).
	WorkerEnv map[string]string
	// WorkerModel is the model for each new worker ("provider/model"); read per spawn
	// so models.yaml edits apply. nil passes no --model.
	WorkerModel func() string
	// WorkerUser runs workers as this OS user (privilege split); "" = same user as the daemon.
	WorkerUser string
	// Audit is the audit sink: every worker tool call is recorded with its task id.
	Audit func(entry map[string]any)
	// MaxConcurrent is the worker cap, read on every pump; nil means 3.
	MaxConcurrent func() int
	// TurnTimeout is the wall-clock cap per worker turn; 0 means 30 minutes.
	TurnTimeout time.Duration
	OnFinished  func(t *Task)
	OnBlocked   func(t *Task, question string)
	// PiBin is the pi executable ("" = pi's default); tests point it at a fake.
	PiBin string
	// StopGrace is how long a stopped worker gets before it is closed; 0 means 1.5s.
	StopGrace time.Duration
}

var blockedRe = regexp.MustCompile(`(?ms)^\s*BLOCKED:\s*(.+)$`)

// Runner runs ephemeral tasks.
type Runner struct {
	store *Store
	opts  RunnerOptions

	mu      sync.Mutex
	pumping sync.Mutex
	workers map[int64]*pirpc.Pi
	// shut is set by Shutdown: the daemon is going away, so a worker that dies with it
	// is left running in the store (the next boot fails it as "daemon restarted") and
	// nothing new starts.
	shut atomic.Bool
}

// NewRunner makes a runner over store.
func NewRunner(store *Store, opts RunnerOptions) *Runner {
	return &Runner{store: store, opts: opts, workers: map[int64]*pirpc.Pi{}}
}

func (r *Runner) turnTimeout() time.Duration {
	if r.opts.TurnTimeout > 0 {
		return r.opts.TurnTimeout
	}
	return 30 * time.Minute
}

func (r *Runner) worker(id int64) *pirpc.Pi {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.workers[id]
}

// drop closes and forgets a task's worker.
func (r *Runner) drop(id int64) {
	r.mu.Lock()
	w := r.workers[id]
	delete(r.workers, id)
	r.mu.Unlock()
	if w != nil {
		w.Close()
	}
}

func (r *Runner) finished(id int64) {
	if r.opts.OnFinished != nil {
		if t := r.store.Get(id); t != nil {
			r.opts.OnFinished(t)
		}
	}
}

// Pump starts queued tasks up to the concurrency cap. Call after every state change.
func (r *Runner) Pump() {
	if r.shut.Load() {
		return
	}
	r.pumping.Lock()
	defer r.pumping.Unlock()
	max := 3
	if r.opts.MaxConcurrent != nil {
		max = r.opts.MaxConcurrent()
	}
	for r.store.CountRunning(Ephemeral) < max {
		next := r.store.NextQueued(Ephemeral)
		if next == nil {
			break
		}
		// Claimed here, before the next count, so the cap holds. A stop that got in first wins.
		if r.store.Move(next.ID, Running, StatusFields{}, Queued) {
			go r.run(next)
		}
	}
}

func (r *Runner) run(task *Task) {
	env := map[string]string{}
	for k, v := range r.opts.WorkerEnv {
		env[k] = v
	}
	env["NEOPOKE_ARTIFACT_DIR"] = filepath.Join(r.opts.Workspace, ".artifacts", fmt.Sprintf("task-%d", task.ID))
	var args []string
	if r.opts.WorkerModel != nil {
		args = []string{"--model", r.opts.WorkerModel()}
	}
	ctxText := fmt.Sprintf("## Task #%d\n\nGoal: %s", task.ID, task.Goal)
	if Str(task.Context) != "" {
		ctxText += "\n\nContext from the manager:\n" + Str(task.Context)
	}
	id := task.ID
	worker, err := pirpc.Start(pirpc.Options{
		Cwd:              r.opts.Workspace,
		SessionName:      fmt.Sprintf("task-%d", id),
		SystemPromptFile: owner.Prompt(r.opts.WorkerPromptFile),
		Extensions:       r.opts.WorkerExtensions,
		Args:             args,
		Env:              env,
		RunAs:            r.opts.WorkerUser,
		Bin:              r.opts.PiBin,
		ContextText:      ctxText,
		OnTool: func(name string) {
			r.store.Progress(id, "using "+name)
			if r.opts.Audit != nil {
				r.opts.Audit(map[string]any{"actor": "worker", "task": id, "tool": name})
			}
		},
		OnNotice: func(t string) { r.store.Event(id, "message", t) },
		OnEntry:  func(e pirpc.Entry) { r.store.AppendLog(id, e.Role, e.Kind, e.Text) },
	})
	if err != nil {
		if r.store.Move(id, Failed, StatusFields{Error: err.Error()}, Running) {
			r.finished(id)
		}
		r.Pump()
		return
	}
	// Stop takes the same lock, so it either sees this worker or has already stopped the
	// task, and then the worker is closed before it gets a prompt.
	r.mu.Lock()
	cur := r.store.Get(id)
	live := cur != nil && cur.Status == Running && !r.shut.Load()
	if live {
		r.workers[id] = worker
	}
	r.mu.Unlock()
	if !live {
		worker.Close()
		r.Pump()
		return
	}
	first := task.Goal
	if Str(task.Context) != "" {
		first = task.Goal + "\n\n" + Str(task.Context)
	}
	r.store.AppendLog(id, "user", "text", first)
	reply, err := worker.Prompt(`Do the task. When finished, give your final report. If you cannot proceed without an answer from `+owner.Name()+`, reply with a single line starting with "BLOCKED:" followed by the question.`, r.turnTimeout(), nil)
	if err != nil {
		r.failed(id, err)
		return
	}
	r.settle(id, reply)
}

// failed ends a task whose worker turn errored (unless it was stopped meanwhile).
func (r *Runner) failed(id int64, err error) {
	if r.shut.Load() {
		return
	}
	// A stop aborts the turn, which errors here; the stop already ended the task.
	if !r.store.Move(id, Failed, StatusFields{Error: err.Error()}, Running) {
		return
	}
	r.drop(id)
	r.finished(id)
	r.Pump()
}

// settle interprets a worker's final text: blocked question, or a result.
func (r *Runner) settle(id int64, reply string) {
	if r.shut.Load() {
		return
	}
	if m := blockedRe.FindStringSubmatch(reply); m != nil {
		q := jsTrim(m[1])
		if !r.store.Move(id, Blocked, StatusFields{Progress: "waiting on: " + SliceUTF16(q, 200)}, Running) {
			return // stopped meanwhile
		}
		if r.opts.OnBlocked != nil {
			if t := r.store.Get(id); t != nil {
				r.opts.OnBlocked(t, q)
			}
		}
		return // worker stays alive for the answer
	}
	if !r.store.Move(id, Done, StatusFields{Result: reply}, Running) {
		return
	}
	r.drop(id)
	r.finished(id)
	r.Pump()
}

// Message delivers a message to a running (steer) or blocked (resume) worker.
// Pictures go to the model as images, with their paths in the text for its tools.
func (r *Runner) Message(id int64, text string, pictures []Picture) string {
	task := r.store.Get(id)
	worker := r.worker(id)
	if task != nil && worker == nil && task.Status == Running {
		return fmt.Sprintf("task #%d is still starting; send it again in a moment", id)
	}
	if task == nil || worker == nil {
		return fmt.Sprintf("task #%d has no live worker", id)
	}
	text = withMarkers(text, pictures)
	images := make([]pirpc.Image, 0, len(pictures))
	for _, p := range pictures {
		images = append(images, pirpc.Image{Type: "image", Data: base64.StdEncoding.EncodeToString(p.Data), MimeType: p.Mime})
	}
	r.store.Event(id, "steer", text)
	r.store.AppendLog(id, "user", "text", text)
	if task.Status == Blocked {
		// Two answers arriving together resume it once; the second steers the running turn.
		if r.store.Move(id, Running, StatusFields{}, Blocked) {
			go func() {
				reply, err := worker.Prompt(text, r.turnTimeout(), images)
				if err != nil {
					r.failed(id, err)
					return
				}
				r.settle(id, reply)
			}()
			return fmt.Sprintf("resumed task #%d", id)
		}
	}
	if worker.Steer(text, images) {
		return fmt.Sprintf("steered task #%d", id)
	}
	return fmt.Sprintf("task #%d is idle; nothing to steer", id)
}

// withMarkers appends a picture marker per picture, one per line, dropping empty text.
func withMarkers(text string, pictures []Picture) string {
	parts := []string{}
	if text != "" {
		parts = append(parts, text)
	}
	for _, p := range pictures {
		parts = append(parts, media.Marker(p.Path))
	}
	return strings.Join(parts, "\n")
}

// Stop aborts a running worker or drops a queued task.
func (r *Runner) Stop(id int64) string {
	task := r.store.Get(id)
	if task == nil {
		return fmt.Sprintf("no task #%d", id)
	}
	if task.Status == Queued && r.store.Move(id, Stopped, StatusFields{}, Queued) {
		return fmt.Sprintf("task #%d removed from queue", id)
	}
	r.mu.Lock()
	worker := r.workers[id]
	stopped := r.store.Move(id, Stopped, StatusFields{}, Running, Blocked)
	r.mu.Unlock()
	if !stopped {
		if cur := r.store.Get(id); cur != nil {
			return fmt.Sprintf("task #%d is not running (%s)", id, cur.Status)
		}
		return fmt.Sprintf("no task #%d", id)
	}
	if worker == nil {
		return fmt.Sprintf("stopped task #%d before its worker started", id) // run closes it
	}
	worker.Abort()
	grace := r.opts.StopGrace
	if grace == 0 {
		grace = 1500 * time.Millisecond
	}
	time.AfterFunc(grace, func() {
		worker.Close()
		r.mu.Lock()
		if r.workers[id] == worker {
			delete(r.workers, id)
		}
		r.mu.Unlock()
		r.Pump()
	})
	return fmt.Sprintf("stopping task #%d", id)
}

// Shutdown closes every worker.
func (r *Runner) Shutdown() {
	r.shut.Store(true)
	r.mu.Lock()
	ws := r.workers
	r.workers = map[int64]*pirpc.Pi{}
	r.mu.Unlock()
	for _, w := range ws {
		w.Close()
	}
}
