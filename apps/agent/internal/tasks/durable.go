// Durable tasks: a coding agent (agent.go: Claude Code, Codex or OpenCode) running
// interactively in a Rex window (rex.go), on EC2 or the Mac.
//
// Window layout (Rex session "neopoke-agent", one window per task, named task-<id>):
//   block 0  the agent, in its permissive mode, driven by pasting text into it
//   block 1  a shell in the task's directory, for commands the gatekeeper forwards
//   block 2  optional dev server (npm run dev etc.), created on demand
//
// The agent's hooks (SessionStart, UserPromptSubmit, Stop, Notification) POST to
// /durable/<id>/hook with a per-task token. Hooks say when something happened; Jev
// says what it means (finished, or needs Hanz). A watchdog asks Jev about sessions that
// have gone quiet. Hanz can attach to the same window at any time.

package tasks

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/hanzpo/neopoke/apps/agent/internal/db"
	"github.com/hanzpo/neopoke/apps/agent/internal/jev"
	"github.com/hanzpo/neopoke/apps/agent/internal/owner"
	"github.com/hanzpo/neopoke/apps/agent/internal/usage"
)

// Session is the Rex session of neo's windows: its own name, so they never mix with
// Hanz's sessions (on the Mac it shares his Rex server).
const Session = "neopoke-agent"

const (
	staleNote  = "Waiting a day for instructions"
	wrappingUp = "Wrapping up"
	continuing = "Continuing in the background"
	idleNote   = "Idle at its prompt; awaiting instructions"
)

// DurableOptions are the durable controller's dependencies and callbacks.
type DurableOptions struct {
	Store *Store
	Hosts map[string]HostConfig
	// Jev judges stops and quiet sessions; nil means not configured.
	Jev jev.Evaluator
	Log *jev.DecisionLog

	OnFinished func(t *Task)
	OnBlocked  func(t *Task, question string)
	// OnStale: a task has sat in awaiting for Stale; ask Hanz (once) whether to close it.
	OnStale func(t *Task)
	// Stale defaults to 24h.
	Stale time.Duration
	// OnHostLost: a queued durable task hit a host problem that retrying will not fix
	// (an unauthorised key, a missing rex); called once per distinct cause, and the task
	// stays queued meanwhile.
	OnHostLost func(t *Task, note string)

	// Picture is a picture the daemon keeps, by id; Mac tasks get a copy of any it names.
	Picture func(id string) (data []byte, path string, ok bool)
	Model   func(agent string) string
	OnUsage func(agent string, l *usage.Limits)

	// For tests: replace the real rex CLI, file reader and picture upload (which resolves
	// with the copy's path on the host).
	Rex      func(host string) RexRunner
	ReadFile func(host string) ReadFile
	Upload   func(host, name string, data []byte) (string, error)
	// GH runs gh (GHCommand when nil).
	GH func(ctx context.Context, args ...string) ([]byte, error)
	// DefaultBranch returns a repo's default branch (e.g. "main") for worktree setup/cleanup.
	DefaultBranch func(repo string) string
	// OnRepoCloned is called after a repo is cloned or opened on host so the project index updates.
	OnRepoCloned func(repo, host string)
	// PrepareWorktree and CleanupWorktree override the shell-based worktree commands in tests.
	PrepareWorktree func(t *Task, host string, cfg HostConfig, rx *Rex, shellBlock string) (cwd, worktree, branch string, err error)
	CleanupWorktree func(t *Task, host string, cfg HostConfig, rx *Rex, shellBlock string, merged, force bool) (removed bool, err error)

	// ReadyTimeout is how long to wait for the agent to come up (90s); Poll is the pause
	// between screen polls (2s); PasteDelay the pause before submitting a paste (300ms).
	ReadyTimeout time.Duration
	Poll         time.Duration
	PasteDelay   time.Duration
	// Quiet is the silence after which the watchdog looks at a running session (1h).
	Quiet time.Duration
	// Settle is how long a stop must stand (no new turn, no subagent) before it is announced (20s).
	Settle time.Duration
	// Background is how long a turn Jev judged still going may sit idle at its prompt
	// before the watchdog treats it as finished (30m).
	Background time.Duration
}

// needsHanz are the notification types that mean the agent is waiting on Hanz.
var needsHanz = map[string]bool{"permission_prompt": true, "worker_permission_prompt": true, "elicitation_dialog": true, "agent_needs_input": true}

// HookBody is what an agent's hooks post (Claude Code's shape; agent.go).
type HookBody struct {
	HookEventName        string `json:"hook_event_name"`
	SessionID            string `json:"session_id"`
	TranscriptPath       string `json:"transcript_path"`
	LastAssistantMessage string `json:"last_assistant_message"`
	AgentID              string `json:"agent_id"`
	Message              string `json:"message"`
	NotificationType     string `json:"notification_type"`
	ToolName             string `json:"tool_name"`
}

var (
	permanentRe   = regexp.MustCompile(`(?i)permission denied|host key verification failed|remote host identification has changed|command not found|no such file or directory`)
	hintDeniedRe  = regexp.MustCompile(`(?i)permission denied`)
	hintHostKeyRe = regexp.MustCompile(`(?i)host key`)
	hintMissingRe = regexp.MustCompile(`(?i)command not found|no such file or directory`)
)

// PermanentHostError reports a host error that retrying cannot fix: the machine is up
// but refuses neopoke (its sshd rejected our key, the host key changed, the remote
// rex binary is gone). A Mac that is merely asleep or offline times out instead,
// which stays transient.
func PermanentHostError(msg string) bool { return permanentRe.MatchString(msg) }

// "exit null" is HostRun's own timeout killing a command that hung; "exit 255" is ssh
// failing with nothing on stderr.
var transientRe = regexp.MustCompile(`(?i): exit (null|255)$|timed out|connection (refused|reset|closed)|closed by remote host|no route to host|network is unreachable|broken pipe|could not resolve hostname|rex server is not running`)

// TransientHostError reports a host error that is the link, not the host: a Mac
// waking from sleep stalls or drops SSH for a while, and the same command works a
// minute later.
func TransientHostError(msg string) bool {
	return !PermanentHostError(msg) && transientRe.MatchString(msg)
}

// HostLostHint is what a permanent host error means for Hanz, as a short clause
// ("" if unknown).
func HostLostHint(msg string) string {
	switch {
	case hintDeniedRe.MatchString(msg):
		return "the host rejected the server's SSH key"
	case hintHostKeyRe.MatchString(msg):
		return "the host's SSH host key changed"
	case hintMissingRe.MatchString(msg):
		return "neopoke's remote command is missing there"
	}
	return ""
}

// FirstPrompt is what the agent gets as its first prompt.
func FirstPrompt(t *Task) string {
	ctx := ""
	if Str(t.Context) != "" {
		ctx = "\nContext from the conversation:\n" + Str(t.Context)
	}
	parts := []string{t.Goal, ctx}
	if r := Str(t.Repo); r != "" {
		if br := Str(t.Branch); br != "" {
			parts = append(parts, fmt.Sprintf("\nRepository: %s (isolated git worktree on branch %s).", r, br))
		} else {
			parts = append(parts, fmt.Sprintf("\nRepository: %s.", r))
		}
	}
	parts = append(parts,
		fmt.Sprintf("\nYou are durable task #%[1]d, started by neo (%[2]s's assistant) from their chat. %[2]s may attach to this terminal or send follow-ups through neo.", t.ID, owner.Name()),
		"When you are done, say so plainly with a short summary. If you need anything only "+owner.Name()+" can give (a decision, access, a credential), ask them directly and stop.",
	)
	return strings.Join(parts, "\n")
}

// ShPath shell-quotes a path but keeps a leading ~/ expandable.
func ShPath(p string) string {
	if p == "~" {
		return "~"
	}
	if strings.HasPrefix(p, "~/") {
		return "~/" + Shq(p[2:])
	}
	return Shq(p)
}

// CdCommand makes and enters a directory.
func CdCommand(dir string) string {
	return fmt.Sprintf("mkdir -p %s && cd %s", ShPath(dir), ShPath(dir))
}

// RexHostLabels are the labels of the box's Rex servers among Hanz's Rex hosts
// (rex hosts add). The Mac's is the app's own server.
var RexHostLabels = map[string]string{HostEC2: "neopoke"}

// AttachCommand is how Hanz opens a task's window in the Rex app on his Mac.
func AttachCommand(t *Task) string {
	server := ""
	if label := RexHostLabels[hostOf(t)]; label != "" {
		server = "-S " + label + " "
	}
	cmd := fmt.Sprintf(`rex do session.select session_id="$(rex %ssession inspect %s --json | jq -r .session_id)"`, server, Session)
	if w := Str(t.Window); w != "" {
		cmd += " window_id=" + w
	}
	return cmd
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

type settleTimer struct{ timer *time.Timer }

type taskRuntime struct {
	starting bool
	// agents are the subagents this task's agent has running, from SubagentStart/SubagentStop.
	agents map[string]bool
	// settling is a stop waiting out the settle period before it is announced.
	settling *settleTimer
	// lostNote is the last host-lost note announced for this task, so Hanz is not told repeatedly.
	lostNote string
	// reviving is non-nil while the task's agent is being restarted; closed when done.
	reviving chan struct{}
	// idle is true when the watchdog last saw this running task idle at its prompt.
	idle bool
}

// DurableTasks controls durable tasks.
type DurableTasks struct {
	d DurableOptions

	mu          sync.Mutex
	runtime     map[int64]*taskRuntime
	lastPRCheck time.Time
	prChecking  bool
}

// NewDurableTasks makes the durable controller.
func NewDurableTasks(opts DurableOptions) *DurableTasks {
	return &DurableTasks{
		d:       opts,
		runtime: map[int64]*taskRuntime{},
	}
}

// rt returns the runtime record for id, creating it if absent. Caller holds d.mu.
func (d *DurableTasks) rt(id int64) *taskRuntime {
	r := d.runtime[id]
	if r == nil {
		r = &taskRuntime{}
		d.runtime[id] = r
	}
	return r
}

func (d *DurableTasks) cleanupRuntime(id int64) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if r := d.runtime[id]; r != nil {
		if r.settling != nil {
			r.settling.timer.Stop()
			r.settling = nil
		}
		delete(d.runtime, id)
	}
}

func orDefault(v, def time.Duration) time.Duration {
	if v > 0 {
		return v
	}
	return def
}

func (d *DurableTasks) jevConfigured() bool { return d.d.Jev != nil && d.d.Jev.Configured() }

func (d *DurableTasks) cancelSettle(id int64) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if r := d.runtime[id]; r != nil && r.settling != nil {
		r.settling.timer.Stop()
		r.settling = nil
	}
}

func (d *DurableTasks) isSettling(id int64) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	r := d.runtime[id]
	return r != nil && r.settling != nil
}

func (d *DurableTasks) isStarting(id int64) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	r := d.runtime[id]
	return r != nil && r.starting
}

func (d *DurableTasks) isReviving(id int64) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	r := d.runtime[id]
	return r != nil && r.reviving != nil
}

func (d *DurableTasks) agentCount(id int64) int {
	d.mu.Lock()
	defer d.mu.Unlock()
	r := d.runtime[id]
	if r == nil {
		return 0
	}
	return len(r.agents)
}

func (d *DurableTasks) running(id int64, progress string) {
	d.runningSubstate(id, progress, SubstateNone)
}

func (d *DurableTasks) runningSubstate(id int64, progress, substate string) {
	if t := d.d.Store.Get(id); t == nil || t.Status != Running {
		d.d.Store.SetStatus(id, Running, StatusFields{Progress: progress})
	} else {
		d.d.Store.Progress(id, progress)
	}
	d.d.Store.SetDurable(id, DurableFields{Substate: &substate})
}

func (d *DurableTasks) finished(id int64) {
	if d.d.OnFinished != nil {
		if t := d.d.Store.Get(id); t != nil {
			d.d.OnFinished(t)
		}
	}
}

func (d *DurableTasks) rex(host string) *Rex {
	if d.d.Rex != nil {
		return NewRex(d.d.Rex(host))
	}
	return HostRex(d.d.Hosts[host], 0)
}

func (d *DurableTasks) term(t *Task) *Rex { return d.rex(hostOf(t)) }

func (d *DurableTasks) reader(host string) ReadFile {
	if d.d.ReadFile != nil {
		return d.d.ReadFile(host)
	}
	cfg := d.d.Hosts[host]
	return func(path string) (string, error) {
		return HostRun(cfg, cfg.Cat, []string{path}, nil, 20*time.Second)
	}
}

func hostOf(t *Task) string {
	if t.Host == nil {
		return HostEC2
	}
	return *t.Host
}

// Transcript is the task's conversation so far (empty until SessionStart has reported).
// limit 0 means 200.
func (d *DurableTasks) Transcript(id int64, limit int) ([]TranscriptEntry, error) {
	if limit <= 0 {
		limit = 200
	}
	t := d.d.Store.Get(id)
	if t == nil || Str(t.Transcript) == "" {
		return []TranscriptEntry{}, nil
	}
	raw, err := d.reader(hostOf(t))(*t.Transcript)
	if err != nil {
		return nil, err
	}
	d.takeTitle(t, raw)
	out := AgentOf(t).Transcript(raw)
	d.takePR(t, out)
	if len(out) > limit {
		out = out[len(out)-limit:]
	}
	return out, nil
}

// takeTitle: an agent that titles its own session is preferred over any generated
// title. Its rate limits come along with the same read.
func (d *DurableTasks) takeTitle(t *Task, transcript string) {
	a := AgentOf(t)
	if title := a.Title(transcript, Str(t.Transcript), d.reader(hostOf(t))); title != "" && title != Str(t.Title) {
		d.d.Store.SetTitle(t.ID, title, false)
	}
	if l := a.Limits(transcript); l != nil && d.d.OnUsage != nil {
		d.d.OnUsage(a.ID(), l)
	}
}

// RefreshTitle picks up the agent's title and any PR it opened after a turn (one read of
// the transcript).
func (d *DurableTasks) RefreshTitle(id int64) {
	t := d.d.Store.Get(id)
	if t == nil || Str(t.Transcript) == "" {
		return
	}
	raw, err := d.reader(hostOf(t))(*t.Transcript)
	if err != nil {
		return
	}
	d.takeTitle(t, raw)
	d.takePR(t, AgentOf(t).Transcript(raw))
}

// blockAt is the nth block of a window (0 the agent, 1 shell, 2 dev), "" when the
// window has fewer.
func blockAt(rx *Rex, window string, n int) (string, error) {
	blocks, err := rx.Blocks(window)
	if err != nil || n >= len(blocks) {
		return "", err
	}
	return blocks[n], nil
}

func (d *DurableTasks) blockOf(t *Task, n int) (string, error) {
	if Str(t.Window) == "" {
		return "", fmt.Errorf("task #%d has no window", t.ID)
	}
	id, err := blockAt(d.term(t), *t.Window, n)
	if err != nil {
		return "", err
	}
	if id == "" {
		return "", fmt.Errorf("task #%d has no block %d", t.ID, n)
	}
	return id, nil
}

// Pump starts every queued durable task whose host is reachable. Safe to call often.
func (d *DurableTasks) Pump() {
	for _, t := range d.d.Store.Queued(Durable) {
		d.mu.Lock()
		r := d.rt(t.ID)
		busy := r.starting
		r.starting = true
		d.mu.Unlock()
		if busy {
			continue
		}
		go func(t *Task) {
			defer func() {
				d.mu.Lock()
				if r := d.runtime[t.ID]; r != nil {
					r.starting = false
				}
				d.mu.Unlock()
			}()
			d.start(t)
		}(t)
	}
}

func (d *DurableTasks) start(t *Task) {
	host := hostOf(t)
	cfg := d.d.Hosts[host]
	rx := d.term(t)
	cwd := Str(t.Cwd)
	if t.Cwd == nil {
		cwd = cfg.WorkRoot
	}
	if repo := Str(t.Repo); repo != "" {
		if t.MainCheckout == 0 {
			cwd = WorktreePath(cfg.WorkRoot, repo, t.ID)
		} else if t.Cwd == nil || cwd == cfg.WorkRoot {
			cwd = RepoCheckoutPath(cfg.WorkRoot, repo)
		}
	}
	windowID, err := func() (string, error) {
		if err := rx.EnsureSession(); err != nil {
			return "", err
		}
		return rx.NewWindow(fmt.Sprintf("task-%d", t.ID))
	}()
	if err != nil {
		// Usually the Mac is asleep or offline: stay queued and try again on the next tick.
		note := waitingNote(host, err)
		if cur := d.d.Store.Get(t.ID); cur == nil || Str(cur.Progress) != note {
			d.d.Store.Progress(t.ID, note)
		}
		// But a host that refuses neopoke (bad key, missing rex) does not start working by
		// itself: say so once, and keep retrying so the task can start unattended once fixed.
		if PermanentHostError(err.Error()) && d.d.OnHostLost != nil {
			d.mu.Lock()
			r := d.rt(t.ID)
			announce := r.lostNote != note
			if announce {
				r.lostNote = note
			}
			d.mu.Unlock()
			if announce {
				d.d.OnHostLost(t, note)
			}
		}
		return
	}
	a := AgentOf(t)
	token := randomHex(16)
	none := ""
	// Stopped or closed while the host was slow to answer: drop the window unused.
	abandon := func() {
		_ = rx.CloseWindow(windowID)
		d.d.Store.SetDurable(t.ID, DurableFields{Window: &none, HookToken: &none})
	}
	d.d.Store.SetDurable(t.ID, DurableFields{Window: &windowID, HookToken: &token, Cwd: &cwd})
	if !d.d.Store.Move(t.ID, Running, StatusFields{Progress: fmt.Sprintf("Starting %s in %s on %s", a.Name(), cwd, host)}, Queued) {
		abandon()
		return
	}
	// Stop and Message wait out a start (see starting), but say so; check before each step
	// that can't be taken back.
	cancelled := errors.New("stopped while starting")
	still := func() error {
		if cur := d.d.Store.Get(t.ID); cur == nil || cur.Status != Running {
			return cancelled
		}
		return nil
	}
	err = func() error {
		blocks, err := rx.Blocks(windowID)
		if err != nil {
			return err
		}
		if len(blocks) == 0 {
			return fmt.Errorf("rex window %s has no blocks", windowID)
		}
		agentBlock := blocks[0]
		if err := rx.Split(agentBlock, "below", 30); err != nil {
			return err
		}
		shellBlock, err := blockAt(rx, windowID, 1)
		if err != nil {
			return err
		}
		if shellBlock == "" {
			return fmt.Errorf("rex window %s has no shell block", windowID)
		}
		if repo := Str(t.Repo); repo != "" {
			d.d.Store.Progress(t.ID, fmt.Sprintf("Preparing %s on %s", repo, host))
			newCwd, wt, br, err := d.prepareRepo(t, host, cfg, rx, shellBlock)
			if err != nil {
				return err
			}
			cwd = newCwd
			fields := DurableFields{Cwd: &cwd}
			if wt != "" {
				fields.Worktree = &wt
				fields.Branch = &br
			}
			d.d.Store.SetDurable(t.ID, fields)
			if wt != "" {
				d.d.Store.MoveWorktree(t.ID, WorktreeActive, "")
			}
			if d.d.OnRepoCloned != nil {
				d.d.OnRepoCloned(repo, host)
			}
			if latest := d.d.Store.Get(t.ID); latest != nil {
				t = latest
			}
		}
		cd := CdCommand(cwd)
		launch := Launch{TaskID: t.ID, Base: cfg.HookBase(), Token: token, Repo: cfg.Repo, Model: d.model(a.ID())}
		if err := d.run(rx, shellBlock, cd); err != nil {
			return err
		}
		if err := still(); err != nil {
			return err
		}
		if err := d.run(rx, agentBlock, cd+" && "+a.Command(launch)); err != nil {
			return err
		}
		if err := d.waitReady(rx, agentBlock, a, host); err != nil {
			return err
		}
		text, err := d.localize(host, FirstPrompt(t))
		if err != nil {
			return err
		}
		if err := still(); err != nil {
			return err
		}
		if err := d.paste(rx, agentBlock, text); err != nil {
			return err
		}
		d.d.Store.Progress(t.ID, working(t))
		return nil
	}()
	if err != nil && (errors.Is(err, cancelled) || still() != nil) {
		abandon()
		return
	}
	if err != nil && TransientHostError(err.Error()) {
		// The link dropped partway through: throw the half-built window away and start
		// again from scratch on the next tick, as if the host had never answered.
		abandon()
		d.d.Store.Move(t.ID, Queued, StatusFields{Progress: waitingNote(host, err)}, Running)
		return
	}
	if err != nil && d.d.Store.Move(t.ID, Failed, StatusFields{Error: fmt.Sprintf("could not start %s: %s", a.Name(), err.Error())}, Running) {
		d.cleanupRuntime(t.ID)
		d.finished(t.ID)
	}
}

func waitingNote(host string, err error) string {
	return fmt.Sprintf("waiting for %s: %s", host, SliceUTF16(err.Error(), 160))
}

func (d *DurableTasks) model(agent string) string {
	if d.d.Model == nil {
		return ""
	}
	return d.d.Model(agent)
}

func working(t *Task) string { return AgentOf(t).Name() + " is working" }

var (
	zshMissingRe  = regexp.MustCompile(`command not found: ([\w.-]+)`)
	bashMissingRe = regexp.MustCompile(`([\w.-]+): command not found`)
)

func missingCommand(screen string) string {
	for _, re := range []*regexp.Regexp{zshMissingRe, bashMissingRe} {
		if m := re.FindStringSubmatch(screen); m != nil {
			return m[1]
		}
	}
	return ""
}

// waitReady gets the agent to its empty prompt: answer the folder-trust question, dismiss popups.
func (d *DurableTasks) waitReady(rx *Rex, block string, a Agent, host string) error {
	deadline := time.Now().Add(orDefault(d.d.ReadyTimeout, 90*time.Second))
	poll := orDefault(d.d.Poll, 2*time.Second)
	for time.Now().Before(deadline) {
		time.Sleep(poll)
		screen, err := rx.Capture(block, 0)
		if err != nil {
			return err
		}
		if cmd := missingCommand(screen); cmd != "" {
			return fmt.Errorf("%s is not installed on %s", cmd, host)
		}
		ready, keys := a.Startup(screen)
		if ready {
			return nil
		}
		for _, k := range keys {
			if err := rx.Keys(block, k); err != nil {
				return err
			}
		}
	}
	return fmt.Errorf("%s did not reach its prompt within the startup timeout", a.Name())
}

var mediaPathRe = regexp.MustCompile(`chat-media/([0-9a-f-]{36}\.(?:png|jpg|gif|webp))`)

// localize: an agent on the box opens the daemon's pictures where they are (ubuntu
// shares the daemon's group). The Mac can't see them, so each one the text names is
// copied over SSH and its path swapped for the copy's.
func (d *DurableTasks) localize(host, text string) (string, error) {
	if host != HostMac || d.d.Picture == nil {
		return text, nil
	}
	seen := map[string]bool{}
	var ids []string
	for _, m := range mediaPathRe.FindAllStringSubmatch(text, -1) {
		if !seen[m[1]] {
			seen[m[1]] = true
			ids = append(ids, m[1])
		}
	}
	for _, id := range ids {
		data, path, ok := d.d.Picture(id)
		if ok && strings.Contains(text, path) {
			there, err := d.upload(host, id, data)
			if err != nil {
				return "", err
			}
			text = strings.ReplaceAll(text, path, there)
		}
	}
	return text, nil
}

func (d *DurableTasks) upload(host, name string, data []byte) (string, error) {
	if d.d.Upload != nil {
		return d.d.Upload(host, name, data)
	}
	script := `d="$HOME/.cache/neopoke/pictures" && mkdir -p "$d" && cat > "$d/$1" && printf %s "$d/$1"`
	return HostRun(d.d.Hosts[host], "/bin/sh", []string{"-c", script, "sh", name}, data, 60*time.Second)
}

// paste pastes text into a block as one bracketed paste (multi-line safe), then submits it.
func (d *DurableTasks) paste(rx *Rex, block, text string) error {
	if err := rx.Paste(block, text); err != nil {
		return err
	}
	time.Sleep(orDefault(d.d.PasteDelay, 300*time.Millisecond))
	return rx.Keys(block, "enter")
}

// run types a command line into a block and presses enter.
func (d *DurableTasks) run(rx *Rex, block, command string) error {
	if err := rx.Type(block, command); err != nil {
		return err
	}
	return rx.Keys(block, "enter")
}

// Authorize reports whether token is this durable task's hook token.
func (d *DurableTasks) Authorize(id int64, token string) bool {
	t := d.d.Store.Get(id)
	return t != nil && t.Kind == Durable && Str(t.HookToken) != "" && token == *t.HookToken
}

// Hook handles a hook report. False if the token does not match (the caller answers 401).
func (d *DurableTasks) Hook(id int64, token string, body HookBody) bool {
	t := d.d.Store.Get(id)
	if t == nil || !d.Authorize(id, token) {
		return false
	}
	body, keep := AgentOf(t).Hook(body)
	if !keep {
		return true
	}
	at := db.Now()
	d.d.Store.SetDurable(id, DurableFields{LastHookAt: &at})
	d.forgetIdle(id)
	ev := body.HookEventName
	// Only new work cancels a stop that has not been announced yet. Claude Code's own helper
	// agents send a SubagentStop (with no SubagentStart) right after a turn that used tools.
	if ev == "UserPromptSubmit" || ev == "SubagentStart" {
		d.cancelSettle(id)
	}
	if ev == "SessionStart" {
		d.d.Store.SetDurable(id, DurableFields{AgentSession: &body.SessionID, Transcript: &body.TranscriptPath})
		return true
	}
	if t.Status == Failed {
		return true
	}
	if ev == "UserPromptSubmit" {
		// Also revives a stopped task when Hanz types into the window himself, and fires when
		// the agent resumes on its own after background work finishes. Done stays done.
		if t.Status != Running {
			d.d.Store.SetStatus(id, Running, StatusFields{Progress: working(t)})
		} else {
			none := SubstateNone
			d.d.Store.SetDurable(id, DurableFields{Substate: &none})
		}
		return true
	}
	if ev == "SubagentStart" || ev == "SubagentStop" {
		d.mu.Lock()
		r := d.rt(id)
		if r.agents == nil {
			r.agents = map[string]bool{}
		}
		if body.AgentID != "" {
			if ev == "SubagentStart" {
				r.agents[body.AgentID] = true
			} else {
				delete(r.agents, body.AgentID)
			}
		}
		d.mu.Unlock()
		if ev == "SubagentStart" && t.Status != Stopped {
			d.running(id, working(t))
		}
		return true
	}
	if t.Status == Stopped {
		return true
	}
	if ev == "Notification" {
		// idle_prompt duplicates Stop; permission and elicitation prompts need Hanz.
		if needsHanz[body.NotificationType] {
			msg := body.Message
			if msg == "" {
				msg = AgentOf(t).Name() + " is waiting for input"
			}
			d.block(t, msg)
		}
		return true
	}
	if ev == "Stop" {
		d.onStop(t, body.LastAssistantMessage)
	}
	return true
}

var endsInQuestion = regexp.MustCompile(`\?\s*$`)

func (d *DurableTasks) onStop(t *Task, last string) {
	d.cancelSettle(t.ID)
	go d.RefreshTitle(t.ID)
	// An agent ends its turn while subagents keep running and resumes when they report back;
	// that is still working, not a stop to announce.
	if n := d.agentCount(t.ID); n > 0 {
		s := "s"
		if n == 1 {
			s = ""
		}
		d.running(t.ID, fmt.Sprintf("Waiting on %d background agent%s", n, s))
		return
	}
	fallback := func() string {
		if endsInQuestion.MatchString(jsTrim(last)) {
			return VerdictNeedsHanz
		}
		return VerdictFinished
	}
	var verdict string
	if d.jevConfigured() {
		state := struct {
			Goal        string `json:"goal"`
			LastMessage string `json:"last_message"`
		}{t.Goal, lastUTF16(last, 4000)}
		res, err := d.d.Jev.Evaluate(context.Background(), state, StopQuestions())
		if err != nil || res == nil {
			verdict = fallback()
		} else {
			verdict = StopDecision(res.Answers)
			d.d.Log.Record("durable.stop", state, StopQuestions(), res, map[string]any{"task": t.ID, "verdict": verdict})
		}
	} else {
		verdict = fallback()
	}
	if verdict == VerdictContinuing {
		d.runningSubstate(t.ID, continuing, SubstateContinuing)
		return
	}
	// Announce only if the stop stands: background work that finishes makes the agent resume
	// (UserPromptSubmit) within seconds, and that cancels this.
	d.runningSubstate(t.ID, wrappingUp, SubstateWrappingUp)
	s := &settleTimer{}
	d.mu.Lock()
	r := d.rt(t.ID)
	s.timer = time.AfterFunc(orDefault(d.d.Settle, 20*time.Second), func() {
		d.mu.Lock()
		rt := d.runtime[t.ID]
		mine := rt != nil && rt.settling == s
		if mine {
			rt.settling = nil
		}
		agents := 0
		if rt != nil {
			agents = len(rt.agents)
		}
		d.mu.Unlock()
		if !mine {
			return
		}
		now := d.d.Store.Get(t.ID)
		if now == nil || now.Status != Running || agents > 0 {
			return
		}
		d.settleStop(now, last, verdict)
	})
	r.settling = s
	d.mu.Unlock()
}

func (d *DurableTasks) settleStop(t *Task, last, verdict string) {
	if verdict == VerdictNeedsHanz {
		d.block(t, last)
		return
	}
	// The agent finished its turn. Not done: the window waits for more instructions until Hanz marks it done.
	result := last
	if result == "" {
		result = fmt.Sprintf("(%s stopped without a message)", AgentOf(t).Name())
	}
	if !d.d.Store.SetStatus(t.ID, Awaiting, StatusFields{Result: result, Progress: "Finished its turn; awaiting instructions"}) {
		return
	}
	d.finished(t.ID)
}

func (d *DurableTasks) block(t *Task, question string) {
	if cur := d.d.Store.Get(t.ID); cur != nil && cur.Status == Blocked {
		return
	}
	if !d.d.Store.SetStatus(t.ID, Blocked, StatusFields{Progress: "waiting on " + owner.Name() + ": " + SliceUTF16(question, 200)}) {
		return
	}
	if d.d.OnBlocked != nil {
		if cur := d.d.Store.Get(t.ID); cur != nil {
			d.d.OnBlocked(cur, question)
		}
	}
}

// Message types a message to the agent (a follow-up, or Hanz's answer to a blocker), with
// markers for any pictures (the daemon's paths; only Path is used).
func (d *DurableTasks) Message(id int64, text string, pictures []Picture) (string, error) {
	t := d.d.Store.Get(id)
	if t == nil || Str(t.Window) == "" {
		return fmt.Sprintf("task #%d has no live window", id), nil
	}
	if t.Status == Queued || d.isStarting(id) {
		return fmt.Sprintf("task #%d has not started yet", id), nil
	}
	// Into a bare shell the message would run as a command.
	if _, err := d.revive(t); err != nil {
		return "", err
	}
	if t = d.d.Store.Get(id); t == nil {
		return fmt.Sprintf("no task #%d", id), nil
	}
	host := hostOf(t)
	text = withMarkers(text, pictures)
	block, err := d.blockOf(t, 0)
	if err != nil {
		return "", err
	}
	local, err := d.localize(host, text)
	if err != nil {
		return "", err
	}
	if err := d.paste(d.term(t), block, local); err != nil {
		return "", err
	}
	d.d.Store.Event(id, "steer", text)
	d.forgetIdle(id)
	if t.Status != Running {
		d.d.Store.SetStatus(id, Running, StatusFields{Progress: working(t)})
	} else {
		none := SubstateNone
		d.d.Store.SetDurable(id, DurableFields{Substate: &none})
	}
	return fmt.Sprintf("sent to %s in task #%d", AgentOf(t).Name(), id), nil
}

// Shell runs a command in the task's shell block.
func (d *DurableTasks) Shell(id int64, command string) (string, error) {
	t := d.d.Store.Get(id)
	if t == nil || Str(t.Window) == "" {
		return fmt.Sprintf("task #%d has no live window", id), nil
	}
	shellBlock, err := d.blockOf(t, 1)
	if err != nil {
		return "", err
	}
	if err := d.run(d.term(t), shellBlock, command); err != nil {
		return "", err
	}
	d.d.Store.Event(id, "message", "shell: "+command)
	return fmt.Sprintf("running in task #%d's shell", id), nil
}

// Dev starts (or replaces) the dev-server block with a command, or stops it with "".
func (d *DurableTasks) Dev(id int64, command string) (string, error) {
	t := d.d.Store.Get(id)
	if t == nil || Str(t.Window) == "" {
		return fmt.Sprintf("task #%d has no live window", id), nil
	}
	rx := d.term(t)
	old, err := blockAt(rx, *t.Window, 2)
	if err != nil {
		return "", err
	}
	if old != "" {
		if err := rx.CloseBlock(old); err != nil {
			return "", err
		}
	}
	if command == "" {
		return fmt.Sprintf("dev pane stopped for task #%d", id), nil
	}
	shellBlock, err := d.blockOf(t, 1)
	if err != nil {
		return "", err
	}
	if err := rx.Split(shellBlock, "right", 50); err != nil {
		return "", err
	}
	devBlock, err := d.blockOf(t, 2)
	if err != nil {
		return "", err
	}
	cwd := Str(t.Cwd)
	if t.Cwd == nil {
		cwd = d.d.Hosts[hostOf(t)].WorkRoot
	}
	if err := d.run(rx, devBlock, CdCommand(cwd)+" && "+command); err != nil {
		return "", err
	}
	d.d.Store.Event(id, "message", "dev: "+command)
	return fmt.Sprintf("dev pane running `%s` for task #%d", command, id), nil
}

// Capture is a block's screen and the lines of history above it (block 0 the agent, 1
// shell, 2 dev), for status checks and the board. lines 0 means 80.
func (d *DurableTasks) Capture(id int64, block, lines int) (string, error) {
	if lines <= 0 {
		lines = 80
	}
	t := d.d.Store.Get(id)
	if t == nil || Str(t.Window) == "" {
		return "", nil
	}
	rx := d.term(t)
	target, err := blockAt(rx, *t.Window, block)
	if err != nil || target == "" {
		return "", err
	}
	return rx.Capture(target, lines)
}

// Stop interrupts the agent's current work. The window stays so Hanz or neo can carry on.
func (d *DurableTasks) Stop(id int64) (string, error) {
	d.cancelSettle(id)
	t := d.d.Store.Get(id)
	if t == nil {
		return fmt.Sprintf("no task #%d", id), nil
	}
	if t.Status == Queued && d.d.Store.Move(id, Stopped, StatusFields{}, Queued) {
		return fmt.Sprintf("task #%d removed from queue", id), nil
	}
	if d.isStarting(id) {
		// Its agent isn't up to take keys yet; start sees this and drops the window.
		d.d.Store.Move(id, Stopped, StatusFields{Progress: "Stopped before it started"}, Queued, Running)
		return fmt.Sprintf("stopped task #%d before it started", id), nil
	}
	if Str(t.Window) != "" {
		block, err := d.blockOf(t, 0)
		if err != nil {
			return "", err
		}
		// Keys sent in one write read as a single chord (Escape Escape as Alt+Escape).
		for i, k := range AgentOf(t).Interrupt() {
			if i > 0 {
				time.Sleep(orDefault(d.d.PasteDelay, 300*time.Millisecond))
			}
			if err := d.term(t).Keys(block, k); err != nil {
				return "", err
			}
		}
	}
	d.d.Store.SetStatus(id, Stopped, StatusFields{Progress: "Interrupted; window still open"})
	return fmt.Sprintf("interrupted %s in task #%d; the window is still open (close_task to remove it)", AgentOf(t).Name(), id), nil
}

// Close is Hanz's call that he is done with it: kill the window, safely clean up any
// automatic worktree when clean/merged, and mark the task done.
func (d *DurableTasks) Close(id int64) string {
	d.cleanupRuntime(id)
	t := d.d.Store.Get(id)
	if t == nil {
		return fmt.Sprintf("no task #%d", id)
	}
	wtNote := ""
	if Str(t.Window) != "" {
		if Str(t.Worktree) != "" && Str(t.Repo) != "" && Str(t.WorktreeState) != WorktreeRemoved {
			rx := d.term(t)
			shellBlock, berr := blockAt(rx, *t.Window, 1)
			if berr != nil || shellBlock == "" {
				errMsg := "shell block unavailable"
				if berr != nil {
					errMsg = berr.Error()
				}
				d.d.Store.MoveWorktree(id, WorktreeKept, "worktree kept (cleanup failed: "+errMsg+")")
				wtNote = " (kept worktree: cleanup failed)"
			} else {
				merged := t.PR != nil && t.PR.State == PRMerged
				removed, err := d.cleanupWorktree(t, hostOf(t), d.d.Hosts[hostOf(t)], rx, shellBlock, merged, false)
				if err != nil {
					d.d.Store.MoveWorktree(id, WorktreeKept, "worktree kept (cleanup failed: "+err.Error()+")")
					wtNote = " (kept worktree: cleanup failed)"
				} else if removed {
					d.d.Store.MoveWorktree(id, WorktreeRemoved, "")
				} else {
					d.d.Store.MoveWorktree(id, WorktreeKept, "")
					wtNote = " (kept worktree with unpushed changes)"
				}
			}
		}
		_ = d.term(t).CloseWindow(*t.Window)
	}
	none := ""
	d.d.Store.SetDurable(id, DurableFields{Window: &none})
	switch t.Status {
	case Backlog, Queued, Running, Blocked, Awaiting, Stopped:
		d.d.Store.SetStatus(id, Done, StatusFields{Progress: "closed" + wtNote})
	}
	return fmt.Sprintf("closed task #%d%s", id, wtNote)
}

func (d *DurableTasks) defaultBranch(repo string) string {
	if d.d.DefaultBranch != nil {
		if b := d.d.DefaultBranch(repo); b != "" {
			return b
		}
	}
	return "main"
}

func (d *DurableTasks) prepareRepo(t *Task, host string, cfg HostConfig, rx *Rex, shellBlock string) (string, string, string, error) {
	if d.d.PrepareWorktree != nil {
		return d.d.PrepareWorktree(t, host, cfg, rx, shellBlock)
	}
	repo := Str(t.Repo)
	poll := orDefault(d.d.Poll, 500*time.Millisecond)
	if poll > time.Second {
		poll = 500 * time.Millisecond
	}
	if t.MainCheckout != 0 {
		base := RepoCheckoutPath(cfg.WorkRoot, repo)
		if err := d.run(rx, shellBlock, MainCheckoutSetupCommand(cfg.WorkRoot, repo)); err != nil {
			return "", "", "", err
		}
		hit, _, err := waitSentinel(rx, shellBlock, poll, 90*time.Second, wtOK, wtErr)
		if err != nil {
			return "", "", "", err
		}
		if hit == wtErr {
			return "", "", "", fmt.Errorf("could not clone %s on %s", repo, host)
		}
		return base, "", "", nil
	}
	wt := WorktreePath(cfg.WorkRoot, repo, t.ID)
	br := WorktreeBranch(t.ID)
	cmd := WorktreeSetupCommand(cfg.WorkRoot, repo, d.defaultBranch(repo), t.ID)
	if err := d.run(rx, shellBlock, cmd); err != nil {
		return "", "", "", err
	}
	hit, _, err := waitSentinel(rx, shellBlock, poll, 120*time.Second, wtOK, wtErr)
	if err != nil {
		return "", "", "", err
	}
	if hit == wtErr {
		return "", "", "", fmt.Errorf("could not prepare worktree for %s on %s", repo, host)
	}
	return wt, wt, br, nil
}

func (d *DurableTasks) cleanupWorktree(t *Task, host string, cfg HostConfig, rx *Rex, shellBlock string, merged, force bool) (bool, error) {
	if d.d.CleanupWorktree != nil {
		return d.d.CleanupWorktree(t, host, cfg, rx, shellBlock, merged, force)
	}
	cmd := WorktreeCleanupCommand(cfg.WorkRoot, Str(t.Repo), Str(t.Worktree), Str(t.Branch), d.defaultBranch(Str(t.Repo)), merged, force)
	if err := d.run(rx, shellBlock, cmd); err != nil {
		return false, err
	}
	hit, _, err := waitSentinel(rx, shellBlock, 300*time.Millisecond, 15*time.Second, wtRemoved, wtKept)
	if err != nil {
		return false, err
	}
	return hit == wtRemoved, nil
}

// RemoveWorktree forces removal of a task's kept worktree (even after its Rex window closed).
func (d *DurableTasks) RemoveWorktree(id int64) (string, error) {
	t := d.d.Store.Get(id)
	if t == nil {
		return "", fmt.Errorf("no task #%d", id)
	}
	if Str(t.Worktree) == "" || Str(t.Repo) == "" {
		return fmt.Sprintf("task #%d has no worktree", id), nil
	}
	host := hostOf(t)
	cfg := d.d.Hosts[host]
	rx := d.term(t)
	if Str(t.Window) != "" {
		if shellBlock, err := blockAt(rx, *t.Window, 1); err == nil && shellBlock != "" {
			if _, err := d.cleanupWorktree(t, host, cfg, rx, shellBlock, true, true); err != nil {
				return "", err
			}
			d.d.Store.MoveWorktree(id, WorktreeRemoved, "worktree removed")
			return fmt.Sprintf("removed worktree for task #%d", id), nil
		}
	}
	// Window is already closed: run cleanup in a brief ephemeral Rex window on the host.
	if err := rx.EnsureSession(); err != nil {
		return "", err
	}
	win, err := rx.NewWindow(fmt.Sprintf("cleanup-%d", id))
	if err != nil {
		return "", err
	}
	defer func() { _ = rx.CloseWindow(win) }()
	blk, err := blockAt(rx, win, 0)
	if err != nil || blk == "" {
		return "", fmt.Errorf("could not open cleanup shell on %s", host)
	}
	if _, err := d.cleanupWorktree(t, host, cfg, rx, blk, true, true); err != nil {
		return "", err
	}
	d.d.Store.MoveWorktree(id, WorktreeRemoved, "worktree removed")
	return fmt.Sprintf("removed worktree for task #%d", id), nil
}

// Adopt, after a daemon restart: keep tasks whose window still exists, fail the rest.
func (d *DurableTasks) Adopt() {
	live := d.d.Store.LiveDurable()
	for _, host := range Hosts {
		var mine []*Task
		for _, t := range live {
			if hostOf(t) == host {
				mine = append(mine, t)
			}
		}
		if len(mine) == 0 {
			continue
		}
		windows := map[string]bool{}
		ids, err := d.rex(host).Windows()
		if err != nil {
			// No session at all means every window is gone; an unreachable Mac is not that.
			if host == HostMac {
				continue
			}
		}
		for _, w := range ids {
			windows[w] = true
		}
		for _, t := range mine {
			if windows[Str(t.Window)] {
				continue
			}
			d.cleanupRuntime(t.ID)
			none := ""
			d.d.Store.SetDurable(t.ID, DurableFields{Window: &none})
			// A task that was only waiting for instructions, or was interrupted and left,
			// has nothing left to lose.
			if t.Status == Awaiting || t.Status == Stopped {
				d.d.Store.SetStatus(t.ID, Done, StatusFields{Progress: "window gone"})
			} else if t.Status != Done {
				d.d.Store.SetStatus(t.ID, Failed, StatusFields{Error: "its Rex window is gone"})
			}
		}
	}
}

// parseTime is Date.parse for the store's ISO stamps; ok false where JS gives NaN.
func parseTime(s *string) (time.Time, bool) {
	if s == nil {
		return time.Time{}, false
	}
	t, err := time.Parse(time.RFC3339Nano, *s)
	return t, err == nil
}

func (d *DurableTasks) maybeCheckPRs(now time.Time) {
	d.mu.Lock()
	if d.prChecking || (!d.lastPRCheck.IsZero() && now.Sub(d.lastPRCheck) < 5*time.Minute) {
		d.mu.Unlock()
		return
	}
	d.prChecking = true
	d.lastPRCheck = now
	d.mu.Unlock()
	go func() {
		defer func() {
			d.mu.Lock()
			d.prChecking = false
			d.mu.Unlock()
		}()
		d.checkPRs(now)
	}()
}

// Tick is the watchdog, every minute: start queued tasks, and look at sessions that went quiet.
func (d *DurableTasks) Tick(now time.Time) {
	d.Pump()
	d.maybeCheckPRs(now)
	// Hooks catch nearly every stop; this screen read is the rare fallback, so it only looks
	// after an hour of silence (each look is a Jev call).
	quiet := orDefault(d.d.Quiet, time.Hour)
	stale := orDefault(d.d.Stale, 24*time.Hour)
	for _, t := range d.d.Store.LiveDurable() {
		if (t.Status == Running || t.Status == Blocked || t.Status == Awaiting) && !d.isStarting(t.ID) && !d.isReviving(t.ID) && d.agentGone(t) {
			go d.revive(t)
			continue
		}
		// A daemon restart (a deploy) loses the settle timer of a stop it had not announced yet.
		heard, ok := parseTime(t.LastHookAt)
		if t.Status == Running && Str(t.Substate) == SubstateWrappingUp && !d.isSettling(t.ID) && ok && now.Sub(heard) >= time.Minute {
			d.onStop(t, d.lastSaid(t.ID))
			continue
		}
		since := t.LastHookAt
		if since == nil {
			since = t.StartedAt
		}
		// Open windows pile up otherwise. Never closed for him: he is asked once, and
		// stale_notified_at records that he was.
		if t.Status == Awaiting && t.StaleNotifiedAt == nil {
			if at, ok := parseTime(since); ok && now.Sub(at) >= stale {
				note := staleNote + "; still open"
				if d.d.OnStale != nil {
					note = staleNote + "; asked whether to close it"
				}
				stamp := db.ISO(now)
				d.d.Store.SetDurable(t.ID, DurableFields{StaleNotifiedAt: &stamp})
				d.d.Store.Progress(t.ID, note)
				if d.d.OnStale != nil {
					if cur := d.d.Store.Get(t.ID); cur != nil {
						d.d.OnStale(cur)
					}
				}
			}
			continue
		}
		if t.Status != Running {
			continue
		}
		last, ok := parseTime(since)
		var screen string
		captured := false
		if ok && now.Sub(last) >= time.Minute {
			screen, _ = d.Capture(t.ID, 0, 40)
			captured = true
			if a, can := AgentOf(t).(signedOut); can && a.SignedOut(screen) {
				d.block(t, a.Name()+" is logged out on "+hostLabel(t)+". Sign it in from this task, then tell it to carry on.")
				continue
			}
			if d.settleIdle(t, screen, now.Sub(last)) {
				continue
			}
		} else {
			d.forgetIdle(t.ID)
		}
		if !d.jevConfigured() {
			continue
		}
		if !ok || now.Sub(last) < quiet {
			continue
		}
		if !captured {
			screen, _ = d.Capture(t.ID, 0, 40)
		}
		if screen == "" {
			continue
		}
		state := struct {
			Goal   string `json:"goal"`
			Screen string `json:"screen"`
		}{t.Goal, lastUTF16(screen, 3000)}
		res, err := d.d.Jev.Evaluate(context.Background(), state, StuckQuestions)
		if err != nil || res == nil {
			continue
		}
		d.d.Log.Record("durable.stuck", state, StuckQuestions, res, map[string]any{"task": t.ID})
		// Either way, don't ask again for another quiet stretch.
		stamp := db.ISO(now)
		d.d.Store.SetDurable(t.ID, DurableFields{LastHookAt: &stamp})
		if res.Answers["waiting"].Noul >= 0.7 {
			lines := strings.Split(jsTrim(screen), "\n")
			if len(lines) > 12 {
				lines = lines[len(lines)-12:]
			}
			d.block(t, AgentOf(t).Name()+" looks stuck at a prompt:\n"+strings.Join(lines, "\n"))
		}
	}
}

// turnReader is an agent that can tell from its screen whether a turn is running. known
// is false when the screen shows something else (a dialog, a menu, a shell).
type turnReader interface {
	Agent
	Busy(screen string) (busy, known bool)
}

// settleIdle catches a running task whose agent sits idle at its prompt, which hooks
// alone miss: an agent relaunched by hand without neopoke's hooks, a message that never
// reached the prompt, or Jev reading a finished turn as still going. It needs two looks a
// tick apart, and gives a turn Jev judged still going the Background period first. True
// when it settled the task.
func (d *DurableTasks) settleIdle(t *Task, screen string, silent time.Duration) bool {
	a, can := AgentOf(t).(turnReader)
	busy, known := false, false
	if can {
		busy, known = a.Busy(screen)
	}
	if !known || busy || d.isSettling(t.ID) || d.agentCount(t.ID) > 0 {
		d.forgetIdle(t.ID)
		return false
	}
	if Str(t.Substate) == SubstateContinuing && silent < orDefault(d.d.Background, 30*time.Minute) {
		return false
	}
	d.mu.Lock()
	r := d.rt(t.ID)
	seen := r.idle
	r.idle = true
	d.mu.Unlock()
	if !seen {
		return false
	}
	d.forgetIdle(t.ID)
	said := d.lastSaid(t.ID)
	if said == "" || said == Str(t.Result) {
		// Nothing new to announce: its last reply was announced already.
		d.d.Store.Move(t.ID, Awaiting, StatusFields{Progress: idleNote}, Running)
		return true
	}
	verdict := VerdictFinished
	if endsInQuestion.MatchString(jsTrim(said)) {
		verdict = VerdictNeedsHanz
	}
	d.settleStop(t, said, verdict)
	return true
}

func (d *DurableTasks) forgetIdle(id int64) {
	d.mu.Lock()
	if r := d.runtime[id]; r != nil {
		r.idle = false
	}
	d.mu.Unlock()
}

// lastSaid is the last text the agent wrote in its transcript.
func (d *DurableTasks) lastSaid(id int64) string {
	entries, _ := d.Transcript(id, 0)
	said := ""
	for _, e := range entries {
		if e.Role == "assistant" && e.Kind == "text" {
			said = e.Text
		}
	}
	return said
}

// agentGone reports whether the task's agent block holds a bare shell.
func (d *DurableTasks) agentGone(t *Task) bool {
	block, err := d.blockOf(t, 0)
	if err != nil {
		return false
	}
	bare, err := d.term(t).Bare(block)
	return err == nil && bare
}

// revive starts the agent again in its block when the block holds a bare shell: the agent
// quit, or a Rex restart restored the window without it. It resumes the agent's own
// session, so the window shows the same conversation, under the task's hook token. A turn
// it was in the middle of is lost, so a running or blocked task waits for instructions.
// True when it restarted the agent; a second caller waits for the first.
func (d *DurableTasks) revive(t *Task) (bool, error) {
	d.mu.Lock()
	r := d.rt(t.ID)
	if wait := r.reviving; wait != nil {
		d.mu.Unlock()
		<-wait
		return false, nil
	}
	done := make(chan struct{})
	r.reviving = done
	d.mu.Unlock()
	defer func() {
		d.mu.Lock()
		if cur := d.runtime[t.ID]; cur != nil && cur.reviving == done {
			cur.reviving = nil
		}
		d.mu.Unlock()
		close(done)
	}()
	rx := d.term(t)
	block, err := d.blockOf(t, 0)
	if err != nil {
		return false, err
	}
	if bare, err := rx.Bare(block); err != nil || !bare {
		return false, nil
	}
	host := hostOf(t)
	cfg := d.d.Hosts[host]
	cwd := Str(t.Cwd)
	if t.Cwd == nil {
		cwd = cfg.WorkRoot
	}
	a := AgentOf(t)
	session := Str(t.AgentSession)
	launch := Launch{TaskID: t.ID, Base: cfg.HookBase(), Token: Str(t.HookToken), Repo: cfg.Repo, Model: d.model(a.ID()), Session: session}
	if err := d.run(rx, block, CdCommand(cwd)+" && "+a.Command(launch)); err != nil {
		return false, err
	}
	if err := d.waitReady(rx, block, a, host); err != nil {
		return false, err
	}
	if session == "" {
		text, err := d.localize(host, FirstPrompt(t))
		if err != nil {
			return false, err
		}
		if err := d.paste(rx, block, text); err != nil {
			return false, err
		}
		d.d.Store.Event(t.ID, "message", a.Name()+" was gone from the window; started it again")
		d.running(t.ID, working(t))
		return true, nil
	}
	d.d.Store.Event(t.ID, "message", a.Name()+" was gone from the window; resumed its session")
	d.d.Store.Move(t.ID, Awaiting, StatusFields{Progress: a.Name() + " restarted; its last turn was cut off"}, Running, Blocked)
	return true, nil
}

// signedOut is an agent that can tell from its screen that its login has lapsed.
type signedOut interface {
	Agent
	SignedOut(screen string) bool
}

func hostLabel(t *Task) string {
	if h := Str(t.Host); h != "" && h != HostEC2 {
		return h
	}
	return "the server"
}

// Keys sends keystrokes to one of the task's blocks (0 the agent, 1 shell, 2 dev): Ctrl-C,
// Escape, Enter, arrows, or text typed without an Enter, for interactive prompts the
// agent or a command puts up. Each item is a key name (see KeyName) or literal text.
func (d *DurableTasks) Keys(id int64, block int, items []string) (string, error) {
	if block < 0 || block > 2 {
		return "", fmt.Errorf("no pane %d: 0 is the agent, 1 the shell, 2 the dev server", block)
	}
	ks, err := ParseKeys(items)
	if err != nil {
		return "", err
	}
	t := d.d.Store.Get(id)
	if t == nil || Str(t.Window) == "" {
		return fmt.Sprintf("task #%d has no live window", id), nil
	}
	if t.Status == Queued {
		return fmt.Sprintf("task #%d has not started yet", id), nil
	}
	rx := d.term(t)
	target, err := d.blockOf(t, block)
	if err != nil {
		return "", err
	}
	// One write per key: keys sent together read as a chord (Escape Escape as Alt+Escape).
	for i, k := range ks {
		if i > 0 {
			time.Sleep(orDefault(d.d.PasteDelay, 300*time.Millisecond))
		}
		if k.Key != "" {
			err = rx.Keys(target, k.Key)
		} else {
			err = rx.Type(target, k.Text)
		}
		if err != nil {
			return "", err
		}
	}
	where := []string{AgentOf(t).Name(), "shell", "dev"}[block]
	d.d.Store.Event(id, "message", fmt.Sprintf("keys to %s: %s", where, Describe(ks)))
	// Keys to the agent answer its prompt, so it is working again.
	if block == 0 && t.Status == Blocked {
		d.d.Store.SetStatus(id, Running, StatusFields{Progress: working(t)})
	}
	return fmt.Sprintf("sent %s to %s in task #%d", Describe(ks), where, id), nil
}

// Term is a durable task's pane (0 the agent, 1 shell, 2 dev) to show in a terminal
// emulator: its screen as escape sequences, raw input typed into it, and resizing.
func (d *DurableTasks) Term(id int64, pane int) (*Rex, string, error) {
	t := d.d.Store.Get(id)
	if t == nil || Str(t.Window) == "" {
		return nil, "", fmt.Errorf("task #%d has no window", id)
	}
	rx := d.term(t)
	block, err := blockAt(rx, *t.Window, pane)
	if err != nil {
		return nil, "", err
	}
	if block == "" {
		return nil, "", fmt.Errorf("task #%d has no pane %d", id, pane)
	}
	return rx, block, nil
}
