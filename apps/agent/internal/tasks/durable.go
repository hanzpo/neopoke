// Durable tasks: a coding agent (agent.go: Claude Code, Codex or OpenCode) running
// interactively in a tmux window, on EC2 or the Mac.
//
// Window layout (tmux session "neopoke-agent", one window per task, named task-<id>):
//   pane 0  the agent, in its permissive mode, driven by pasting text into it
//   pane 1  a shell in the task's directory, for commands the gatekeeper forwards
//   pane 2  optional dev server (npm run dev etc.), created on demand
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
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hanzpo/neopoke/apps/agent/internal/db"
	"github.com/hanzpo/neopoke/apps/agent/internal/jev"
	"github.com/hanzpo/neopoke/apps/agent/internal/usage"
)

// Session is the tmux session of neo's windows: its own name, so they never mix with
// Hanz's tmux sessions (on the Mac it shares his tmux server).
const Session = "neopoke-agent"

const (
	staleNote  = "Waiting a day for instructions"
	wrappingUp = "Wrapping up"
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
	// (an unauthorised key, a moved tmux); called once per distinct cause, and the task
	// stays queued meanwhile.
	OnHostLost func(t *Task, note string)

	// Picture is a picture the daemon keeps, by id; Mac tasks get a copy of any it names.
	Picture func(id string) (data []byte, path string, ok bool)
	Model   func(agent string) string
	OnUsage func(agent string, l *usage.Limits)

	// For tests: replace the real tmux and Rex runners, file reader and picture upload
	// (which resolves with the copy's path on the host).
	Tmux     func(host string) Tmux
	Rex      func(host string) Tmux
	ReadFile func(host string) ReadFile
	Upload   func(host, name string, data []byte) (string, error)
	// GH runs gh (GHCommand when nil).
	GH func(ctx context.Context, args ...string) ([]byte, error)

	// ReadyTimeout is how long to wait for the agent to come up (90s); Poll is the pause
	// between screen polls (2s); PasteDelay the pause before submitting a paste (300ms).
	ReadyTimeout time.Duration
	Poll         time.Duration
	PasteDelay   time.Duration
	// Quiet is the silence after which the watchdog looks at a running session (1h).
	Quiet time.Duration
	// Settle is how long a stop must stand (no new turn, no subagent) before it is announced (20s).
	Settle time.Duration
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
// tmux binary is gone). A Mac that is merely asleep or offline times out instead,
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
	return strings.Join([]string{
		t.Goal,
		ctx,
		fmt.Sprintf("\nYou are durable task #%d, started by neo (Hanz's assistant) from his chat. Hanz may attach to this terminal or send follow-ups through neo.", t.ID),
		"When you are done, say so plainly with a short summary. If you need anything only Hanz can give (a decision, access, a credential), ask him directly and stop.",
	}, "\n")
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

// AttachCommand is how Hanz attaches to a task's window.
func AttachCommand(t *Task) string {
	// A Rex task (rex.go) is shown in the Rex app instead, which needs Remote Control on.
	if isRex(t) {
		cmd := fmt.Sprintf(`rex do session.select session_id="$(rex session inspect %s --json | jq -r .session_id)"`, Session)
		if w := Str(t.Tmux); w != "" {
			cmd += " window_id=" + w
		}
		return cmd
	}
	inside := fmt.Sprintf(`tmux attach -t %s \; select-window -t task-%d`, Session, t.ID)
	if Str(t.Host) == HostMac {
		return inside
	}
	return fmt.Sprintf("ssh neopoke -t '%s'", inside)
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

type settleTimer struct{ timer *time.Timer }

// DurableTasks controls durable tasks.
type DurableTasks struct {
	d DurableOptions

	mu       sync.Mutex
	starting map[int64]bool
	// agents are the subagents each task's agent has running, from SubagentStart/SubagentStop.
	agents map[int64]map[string]bool
	// settling are the stops waiting out the settle period before they are announced.
	settling map[int64]*settleTimer
	// lostNotes is the last host-lost note announced per task, so Hanz is not told repeatedly.
	lostNotes map[int64]string
}

// NewDurableTasks makes the durable controller.
func NewDurableTasks(opts DurableOptions) *DurableTasks {
	return &DurableTasks{
		d:         opts,
		starting:  map[int64]bool{},
		agents:    map[int64]map[string]bool{},
		settling:  map[int64]*settleTimer{},
		lostNotes: map[int64]string{},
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
	if s := d.settling[id]; s != nil {
		s.timer.Stop()
	}
	delete(d.settling, id)
}

func (d *DurableTasks) isSettling(id int64) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.settling[id] != nil
}

func (d *DurableTasks) agentCount(id int64) int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.agents[id])
}

func (d *DurableTasks) running(id int64, progress string) {
	if t := d.d.Store.Get(id); t == nil || t.Status != Running {
		d.d.Store.SetStatus(id, Running, StatusFields{Progress: progress})
	} else {
		d.d.Store.Progress(id, progress)
	}
}

func (d *DurableTasks) finished(id int64) {
	if d.d.OnFinished != nil {
		if t := d.d.Store.Get(id); t != nil {
			d.d.OnFinished(t)
		}
	}
}

func (d *DurableTasks) tmux(host string) Tmux {
	if d.d.Tmux != nil {
		return d.d.Tmux(host)
	}
	return HostTmux(d.d.Hosts[host], 0)
}

func (d *DurableTasks) rex(host string) Tmux {
	if d.d.Rex != nil {
		return d.d.Rex(host)
	}
	return HostRex(d.d.Hosts[host], 0)
}

// term is the task's terminal: Rex if it was started there or Hanz chose it, else tmux.
func (d *DurableTasks) term(t *Task) Tmux {
	if isRex(t) {
		return d.rex(hostOf(t))
	}
	return d.tmux(hostOf(t))
}

func isRex(t *Task) bool {
	if w := Str(t.Tmux); w != "" {
		return strings.HasPrefix(w, "window:")
	}
	return Str(t.Terminal) == BackendRex
}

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

// paneAt is the nth pane of a window (0 the agent, 1 shell, 2 dev) as a pane id. Panes
// are found by position, never by index: a tmux config with pane-base-index 1 (Hanz's
// Mac) numbers them from 1. "" when the window has fewer panes.
func paneAt(tm Tmux, windowID string, n int) (string, error) {
	out, err := tm.Run([]string{"list-panes", "-t", windowID, "-F", "#{pane_index} #{pane_id}"}, "")
	if err != nil {
		return "", err
	}
	type pane struct {
		idx float64
		id  string
	}
	var panes []pane
	for _, l := range strings.Split(out, "\n") {
		if l == "" {
			continue
		}
		parts := strings.Split(l, " ")
		p := pane{}
		p.idx, _ = strconv.ParseFloat(parts[0], 64)
		if len(parts) > 1 {
			p.id = parts[1]
		}
		panes = append(panes, p)
	}
	sort.SliceStable(panes, func(i, j int) bool { return panes[i].idx < panes[j].idx })
	if n < len(panes) {
		return panes[n].id, nil
	}
	return "", nil
}

func (d *DurableTasks) pane(t *Task, n int) (string, error) {
	if Str(t.Tmux) == "" {
		return "", fmt.Errorf("task #%d has no tmux window", t.ID)
	}
	id, err := paneAt(d.term(t), *t.Tmux, n)
	if err != nil {
		return "", err
	}
	if id == "" {
		return "", fmt.Errorf("task #%d has no pane %d", t.ID, n)
	}
	return id, nil
}

// Pump starts every queued durable task whose host is reachable. Safe to call often.
func (d *DurableTasks) Pump() {
	for _, t := range d.d.Store.Queued(Durable) {
		d.mu.Lock()
		busy := d.starting[t.ID]
		d.starting[t.ID] = true
		d.mu.Unlock()
		if busy {
			continue
		}
		go func(t *Task) {
			defer func() {
				d.mu.Lock()
				delete(d.starting, t.ID)
				d.mu.Unlock()
			}()
			d.start(t)
		}(t)
	}
}

func (d *DurableTasks) start(t *Task) {
	host := hostOf(t)
	cfg := d.d.Hosts[host]
	tm := d.term(t)
	cwd := Str(t.Cwd)
	if t.Cwd == nil {
		cwd = cfg.WorkRoot
	}
	windowID, err := func() (string, error) {
		if _, err := tm.Run([]string{"has-session", "-t", Session}, ""); err != nil {
			if _, err := tm.Run([]string{"new-session", "-d", "-s", Session, "-n", "home", "-x", "200", "-y", "50"}, ""); err != nil {
				return "", err
			}
		}
		// Detached windows default to 80x24, which cramps Claude's UI and the board's screen view.
		// default-size applies while nobody is attached; an attached terminal still resizes it.
		if _, err := tm.Run([]string{"set-option", "-t", Session, "default-size", "200x50"}, ""); err != nil {
			return "", err
		}
		out, err := tm.Run([]string{"new-window", "-d", "-P", "-F", "#{window_id}", "-t", Session + ":", "-n", fmt.Sprintf("task-%d", t.ID)}, "")
		return jsTrim(out), err
	}()
	if err != nil {
		// Usually the Mac is asleep or offline: stay queued and try again on the next tick.
		note := waitingNote(host, err)
		if cur := d.d.Store.Get(t.ID); cur == nil || Str(cur.Progress) != note {
			d.d.Store.Progress(t.ID, note)
		}
		// But a host that refuses neopoke (bad key, missing tmux) does not start working by
		// itself: say so once, and keep retrying so the task can start unattended once fixed.
		if PermanentHostError(err.Error()) && d.d.OnHostLost != nil {
			d.mu.Lock()
			announce := d.lostNotes[t.ID] != note
			if announce {
				d.lostNotes[t.ID] = note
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
	d.d.Store.SetDurable(t.ID, DurableFields{Tmux: &windowID, HookToken: &token, Cwd: &cwd})
	d.d.Store.SetStatus(t.ID, Running, StatusFields{Progress: fmt.Sprintf("Starting %s in %s on %s", a.Name(), cwd, host)})
	err = func() error {
		if _, err := tm.Run([]string{"split-window", "-d", "-v", "-l", "30%", "-t", windowID}, ""); err != nil {
			return err
		}
		cd := CdCommand(cwd)
		agentPane, err := paneAt(tm, windowID, 0)
		if err != nil {
			return err
		}
		shellPane, err := paneAt(tm, windowID, 1)
		if err != nil {
			return err
		}
		launch := Launch{TaskID: t.ID, Base: cfg.HookBase(), Token: token, Repo: cfg.Repo, Model: d.model(a.ID())}
		for _, args := range [][]string{
			{"send-keys", "-t", shellPane, "-l", cd},
			{"send-keys", "-t", shellPane, "Enter"},
			{"send-keys", "-t", agentPane, "-l", cd + " && " + a.Command(launch)},
			{"send-keys", "-t", agentPane, "Enter"},
		} {
			if _, err := tm.Run(args, ""); err != nil {
				return err
			}
		}
		if err := d.waitReady(tm, agentPane, a, host); err != nil {
			return err
		}
		text, err := d.localize(host, FirstPrompt(t))
		if err != nil {
			return err
		}
		if err := d.paste(tm, agentPane, text); err != nil {
			return err
		}
		d.d.Store.Progress(t.ID, working(t))
		return nil
	}()
	if err != nil && TransientHostError(err.Error()) {
		// The link dropped partway through: throw the half-built window away and start
		// again from scratch on the next tick, as if the host had never answered.
		_, _ = tm.Run([]string{"kill-window", "-t", windowID}, "")
		none := ""
		d.d.Store.SetDurable(t.ID, DurableFields{Tmux: &none, HookToken: &none})
		d.d.Store.SetStatus(t.ID, Queued, StatusFields{Progress: waitingNote(host, err)})
		return
	}
	if err != nil {
		d.d.Store.SetStatus(t.ID, Failed, StatusFields{Error: fmt.Sprintf("could not start %s: %s", a.Name(), err.Error())})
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
func (d *DurableTasks) waitReady(tm Tmux, pane string, a Agent, host string) error {
	deadline := time.Now().Add(orDefault(d.d.ReadyTimeout, 90*time.Second))
	poll := orDefault(d.d.Poll, 2*time.Second)
	for time.Now().Before(deadline) {
		time.Sleep(poll)
		screen, err := tm.Run([]string{"capture-pane", "-p", "-t", pane}, "")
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
			if _, err := tm.Run([]string{"send-keys", "-t", pane, k}, ""); err != nil {
				return err
			}
		}
	}
	return fmt.Errorf("%s did not reach its prompt within the startup timeout", a.Name())
}

var mediaPathRe = regexp.MustCompile(`chat-media/([0-9a-f-]{36}\.(?:png|jpg|gif|webp))`)

// localize: an agent on EC2 opens the daemon's pictures where they are (the ubuntu user
// shares the daemon's group). The Mac can't see them, so each one the text names is
// copied over SSH and its path swapped for the copy's.
func (d *DurableTasks) localize(host, text string) (string, error) {
	if host == HostEC2 || d.d.Picture == nil {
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

// paste pastes text into a pane as one bracketed paste (multi-line safe), then submits it.
func (d *DurableTasks) paste(tm Tmux, pane, text string) error {
	buf := "neo-" + randomHex(4)
	if _, err := tm.Run([]string{"load-buffer", "-b", buf, "-"}, text); err != nil {
		return err
	}
	if _, err := tm.Run([]string{"paste-buffer", "-p", "-d", "-b", buf, "-t", pane}, ""); err != nil {
		return err
	}
	time.Sleep(orDefault(d.d.PasteDelay, 300*time.Millisecond))
	_, err := tm.Run([]string{"send-keys", "-t", pane, "Enter"}, "")
	return err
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
		// Also revives a stopped or finished task when Hanz types into the window himself, and
		// fires when the agent resumes on its own after background work finishes.
		if t.Status != Running {
			d.d.Store.SetStatus(id, Running, StatusFields{Progress: working(t)})
		}
		return true
	}
	if ev == "SubagentStart" || ev == "SubagentStop" {
		d.mu.Lock()
		set := d.agents[id]
		if set == nil {
			set = map[string]bool{}
			d.agents[id] = set
		}
		if body.AgentID != "" {
			if ev == "SubagentStart" {
				set[body.AgentID] = true
			} else {
				delete(set, body.AgentID)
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
		res, err := d.d.Jev.Evaluate(context.Background(), state, StopQuestions)
		if err != nil || res == nil {
			verdict = fallback()
		} else {
			verdict = StopDecision(res.Answers)
			d.d.Log.Record("durable.stop", state, StopQuestions, res, map[string]any{"task": t.ID, "verdict": verdict})
		}
	} else {
		verdict = fallback()
	}
	if verdict == VerdictContinuing {
		d.running(t.ID, "Continuing in the background")
		return
	}
	// Announce only if the stop stands: background work that finishes makes the agent resume
	// (UserPromptSubmit) within seconds, and that cancels this.
	d.running(t.ID, wrappingUp)
	s := &settleTimer{}
	d.mu.Lock()
	s.timer = time.AfterFunc(orDefault(d.d.Settle, 20*time.Second), func() {
		d.mu.Lock()
		mine := d.settling[t.ID] == s
		if mine {
			delete(d.settling, t.ID)
		}
		agents := len(d.agents[t.ID])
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
	d.settling[t.ID] = s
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
	d.d.Store.SetStatus(t.ID, Awaiting, StatusFields{Result: result, Progress: "Finished its turn; awaiting instructions"})
	d.finished(t.ID)
}

func (d *DurableTasks) block(t *Task, question string) {
	if cur := d.d.Store.Get(t.ID); cur != nil && cur.Status == Blocked {
		return
	}
	d.d.Store.SetStatus(t.ID, Blocked, StatusFields{Progress: "waiting on Hanz: " + SliceUTF16(question, 200)})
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
	if t == nil || Str(t.Tmux) == "" {
		return fmt.Sprintf("task #%d has no live window", id), nil
	}
	if t.Status == Queued {
		return fmt.Sprintf("task #%d has not started yet", id), nil
	}
	host := hostOf(t)
	text = withMarkers(text, pictures)
	pane, err := d.pane(t, 0)
	if err != nil {
		return "", err
	}
	local, err := d.localize(host, text)
	if err != nil {
		return "", err
	}
	if err := d.paste(d.term(t), pane, local); err != nil {
		return "", err
	}
	d.d.Store.Event(id, "steer", text)
	if t.Status != Running {
		d.d.Store.SetStatus(id, Running, StatusFields{Progress: working(t)})
	}
	return fmt.Sprintf("sent to %s in task #%d", AgentOf(t).Name(), id), nil
}

// Shell runs a command in the task's shell pane.
func (d *DurableTasks) Shell(id int64, command string) (string, error) {
	t := d.d.Store.Get(id)
	if t == nil || Str(t.Tmux) == "" {
		return fmt.Sprintf("task #%d has no live window", id), nil
	}
	tm := d.term(t)
	shellPane, err := d.pane(t, 1)
	if err != nil {
		return "", err
	}
	if _, err := tm.Run([]string{"send-keys", "-t", shellPane, "-l", command}, ""); err != nil {
		return "", err
	}
	if _, err := tm.Run([]string{"send-keys", "-t", shellPane, "Enter"}, ""); err != nil {
		return "", err
	}
	d.d.Store.Event(id, "message", "shell: "+command)
	return fmt.Sprintf("running in task #%d's shell", id), nil
}

// Dev starts (or replaces) the dev-server pane with a command, or stops it with "".
func (d *DurableTasks) Dev(id int64, command string) (string, error) {
	t := d.d.Store.Get(id)
	if t == nil || Str(t.Tmux) == "" {
		return fmt.Sprintf("task #%d has no live window", id), nil
	}
	tm := d.term(t)
	old, err := paneAt(tm, *t.Tmux, 2)
	if err != nil {
		return "", err
	}
	if old != "" {
		if _, err := tm.Run([]string{"kill-pane", "-t", old}, ""); err != nil {
			return "", err
		}
	}
	if command == "" {
		return fmt.Sprintf("dev pane stopped for task #%d", id), nil
	}
	shellPane, err := d.pane(t, 1)
	if err != nil {
		return "", err
	}
	if _, err := tm.Run([]string{"split-window", "-d", "-h", "-t", shellPane}, ""); err != nil {
		return "", err
	}
	devPane, err := d.pane(t, 2)
	if err != nil {
		return "", err
	}
	cwd := Str(t.Cwd)
	if t.Cwd == nil {
		cwd = d.d.Hosts[hostOf(t)].WorkRoot
	}
	if _, err := tm.Run([]string{"send-keys", "-t", devPane, "-l", CdCommand(cwd) + " && " + command}, ""); err != nil {
		return "", err
	}
	if _, err := tm.Run([]string{"send-keys", "-t", devPane, "Enter"}, ""); err != nil {
		return "", err
	}
	d.d.Store.Event(id, "message", "dev: "+command)
	return fmt.Sprintf("dev pane running `%s` for task #%d", command, id), nil
}

// Capture is the last lines of a pane (0 the agent, 1 shell, 2 dev), for status checks
// and the board. lines 0 means 80.
func (d *DurableTasks) Capture(id int64, pane, lines int) (string, error) {
	if lines <= 0 {
		lines = 80
	}
	t := d.d.Store.Get(id)
	if t == nil || Str(t.Tmux) == "" {
		return "", nil
	}
	tm := d.term(t)
	target, err := paneAt(tm, *t.Tmux, pane)
	if err != nil || target == "" {
		return "", err
	}
	return tm.Run([]string{"capture-pane", "-p", "-J", "-S", fmt.Sprintf("-%d", lines), "-t", target}, "")
}

// Stop interrupts the agent's current work. The window stays so Hanz or neo can carry on.
func (d *DurableTasks) Stop(id int64) (string, error) {
	d.cancelSettle(id)
	t := d.d.Store.Get(id)
	if t == nil {
		return fmt.Sprintf("no task #%d", id), nil
	}
	if t.Status == Queued {
		d.d.Store.SetStatus(id, Stopped, StatusFields{})
		return fmt.Sprintf("task #%d removed from queue", id), nil
	}
	if Str(t.Tmux) != "" {
		pane, err := d.pane(t, 0)
		if err != nil {
			return "", err
		}
		// Keys sent in one write read as a single chord (Escape Escape as Alt+Escape).
		for i, k := range AgentOf(t).Interrupt() {
			if i > 0 {
				time.Sleep(orDefault(d.d.PasteDelay, 300*time.Millisecond))
			}
			if _, err := d.term(t).Run([]string{"send-keys", "-t", pane, k}, ""); err != nil {
				return "", err
			}
		}
	}
	d.d.Store.SetStatus(id, Stopped, StatusFields{Progress: "Interrupted; window still open"})
	return fmt.Sprintf("interrupted %s in task #%d; the window is still open (close_task to remove it)", AgentOf(t).Name(), id), nil
}

// Close is Hanz's call that he is done with it: kill the window and mark the task done.
func (d *DurableTasks) Close(id int64) string {
	d.cancelSettle(id)
	t := d.d.Store.Get(id)
	if t == nil {
		return fmt.Sprintf("no task #%d", id)
	}
	if Str(t.Tmux) != "" {
		_, _ = d.term(t).Run([]string{"kill-window", "-t", *t.Tmux}, "")
	}
	none := ""
	d.d.Store.SetDurable(id, DurableFields{Tmux: &none})
	switch t.Status {
	case Queued, Running, Blocked, Awaiting:
		d.d.Store.SetStatus(id, Done, StatusFields{Progress: "closed"})
	}
	return fmt.Sprintf("closed task #%d", id)
}

// Adopt, after a daemon restart: keep tasks whose window still exists, fail the rest.
func (d *DurableTasks) Adopt() {
	live := d.d.Store.LiveDurable()
	for _, host := range []string{HostEC2, HostMac} {
		var mine []*Task
		rex := false
		for _, t := range live {
			if hostOf(t) == host {
				mine = append(mine, t)
				rex = rex || isRex(t)
			}
		}
		if len(mine) == 0 {
			continue
		}
		// Rex lists its own windows and tmux's.
		tm := d.tmux(host)
		if rex {
			tm = d.rex(host)
		}
		windows := map[string]bool{}
		out, err := tm.Run([]string{"list-windows", "-t", Session, "-F", "#{window_id}"}, "")
		if err != nil {
			// No session at all means every window is gone; an unreachable Mac is not that.
			if host == HostMac {
				continue
			}
		} else {
			for _, w := range strings.Split(out, "\n") {
				if w != "" {
					windows[w] = true
				}
			}
		}
		for _, t := range mine {
			if windows[Str(t.Tmux)] {
				continue
			}
			none := ""
			d.d.Store.SetDurable(t.ID, DurableFields{Tmux: &none})
			// A task that was only waiting for instructions has nothing left to lose.
			if t.Status == Awaiting {
				d.d.Store.SetStatus(t.ID, Done, StatusFields{Progress: "window gone"})
			} else if t.Status != Done {
				d.d.Store.SetStatus(t.ID, Failed, StatusFields{Error: "its tmux window is gone"})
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

// Tick is the watchdog, every minute: start queued tasks, and look at sessions that went quiet.
func (d *DurableTasks) Tick(now time.Time) {
	d.Pump()
	d.checkPRs(now)
	// Hooks catch nearly every stop; this screen read is the rare fallback, so it only looks
	// after an hour of silence (each look is a Jev call).
	quiet := orDefault(d.d.Quiet, time.Hour)
	stale := orDefault(d.d.Stale, 24*time.Hour)
	for _, t := range d.d.Store.LiveDurable() {
		// A daemon restart (a deploy) loses the settle timer of a stop it had not announced yet.
		heard, ok := parseTime(t.LastHookAt)
		if t.Status == Running && Str(t.Progress) == wrappingUp && !d.isSettling(t.ID) && ok && now.Sub(heard) >= time.Minute {
			entries, _ := d.Transcript(t.ID, 0)
			said := ""
			for _, e := range entries {
				if e.Role == "assistant" && e.Kind == "text" {
					said = e.Text
				}
			}
			d.onStop(t, said)
			continue
		}
		since := t.LastHookAt
		if since == nil {
			since = t.StartedAt
		}
		// Open windows pile up otherwise. Never closed for him: he is asked once, and the
		// progress line records that he was.
		if t.Status == Awaiting && !strings.HasPrefix(Str(t.Progress), staleNote) {
			if at, ok := parseTime(since); ok && now.Sub(at) >= stale {
				note := staleNote + "; still open"
				if d.d.OnStale != nil {
					note = staleNote + "; asked whether to close it"
				}
				d.d.Store.Progress(t.ID, note)
				if d.d.OnStale != nil {
					if cur := d.d.Store.Get(t.ID); cur != nil {
						d.d.OnStale(cur)
					}
				}
			}
			continue
		}
		if t.Status != Running || !d.jevConfigured() {
			continue
		}
		last, ok := parseTime(since)
		if !ok || now.Sub(last) < quiet {
			continue
		}
		screen, _ := d.Capture(t.ID, 0, 40)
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
