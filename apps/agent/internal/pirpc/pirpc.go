// Package pirpc wraps a `pi --mode rpc` subprocess: one per conversation or
// worker. pi carries the auth, extensions (incl. the neopoke router) and session
// persistence, so this is prompt in, reply out, plus steer (mid-run redirect)
// and abort (stop the run). The protocol is strict JSONL on stdin/stdout.
package pirpc

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/hanzpo/neopoke/apps/agent/internal/jsjson"
)

// Image is pi's ImageContent: base64 bytes plus their type.
type Image struct {
	Type     string `json:"type"` // always "image"
	Data     string `json:"data"`
	MimeType string `json:"mimeType"`
}

// Entry is one finished message, tool call or tool result, for a task's transcript.
type Entry struct {
	Role string // user | assistant
	Kind string // text | tool | result | thinking
	Text string
}

// Options configure the process.
type Options struct {
	Cwd         string
	SessionName string
	// Args are extra flags, e.g. --no-builtin-tools.
	Args []string
	// SystemPromptFile is appended to pi's system prompt (--append-system-prompt).
	SystemPromptFile string
	// ContextText is per-session context appended after the persona.
	ContextText string
	// Extensions are loaded with -e.
	Extensions []string
	// Env is extra environment for pi.
	Env map[string]string
	// RunAs runs pi as this user via sudo. The env is then NOT inherited: only Env
	// plus PATH/LANG are passed, so secrets stay with the daemon.
	RunAs string
	// Bin overrides the pi executable (tests). Default "pi" (or /usr/local/bin/pi under sudo).
	Bin      string
	OnNotice func(text string)
	OnDelta  func(delta string)
	OnTool   func(name string)
	OnEntry  func(Entry)
	// StopWait is how long a timed-out turn may take to stop before the next prompt is
	// sent anyway. Default 10s.
	StopWait time.Duration
}

type pending struct {
	message string
	images  []Image
	text    string
	timeout time.Duration
	done    chan result
	timer   *time.Timer
	// onReply gets each finished answer as it lands; a steered turn can answer more than once.
	onReply func(string)
	replies chan string
	// settled: pi went idle, but steered messages are still unaccounted for.
	settled bool
	// modelErr: the latest model call failed (bad key, quota, outage). A later call that
	// succeeds clears it; if it is still set when the turn settles, the turn fails.
	modelErr string
	// aborted: Abort was called on this turn, so it ends with the text it has.
	aborted bool
}

// endReplies closes the answer stream. Called once, by whoever takes x off the Pi.
func (x *pending) endReplies() {
	if x.replies != nil {
		close(x.replies)
	}
}

// steered is a message sent into the running turn. acked once pi has queued it; it
// leaves p.steers when pi delivers it to the model.
type steered struct {
	message string
	images  []Image
	acked   bool
}

type result struct {
	reply string
	err   error
}

type piState int

const (
	piIdle piState = iota
	piRunning
	piDrainingAbort
	piClosed
)

// Pi is one running pi process.
type Pi struct {
	opts    Options
	cmd     *exec.Cmd
	stdin   io.WriteCloser
	writeMu sync.Mutex
	mu      sync.Mutex
	queue   []*pending
	current *pending
	state   piState
	// stopTimer bounds how long piDrainingAbort waits for agent_settled after a timeout abort.
	stopTimer *time.Timer
	stopGen   uint64
	exited    chan struct{}
	// steers are messages steered into the current prompt that pi has not delivered yet.
	steers []*steered
	// queued is pi's steering queue as of its last queue_update.
	queued []string
}

// DefaultTimeout is how long one prompt may run.
const DefaultTimeout = 300 * time.Second

// Start spawns pi.
func Start(opts Options) (*Pi, error) {
	args := []string{"--mode", "rpc"}
	if opts.SessionName != "" {
		args = append(args, "--name", opts.SessionName)
	}
	if opts.SystemPromptFile != "" {
		args = append(args, "--append-system-prompt", opts.SystemPromptFile)
	}
	if opts.ContextText != "" {
		args = append(args, "--append-system-prompt", opts.ContextText)
	}
	for _, e := range opts.Extensions {
		args = append(args, "-e", e)
	}
	args = append(args, opts.Args...)

	var cmd *exec.Cmd
	if opts.RunAs != "" {
		env := map[string]string{"PATH": getenv("PATH", "/usr/local/bin:/usr/bin:/bin"), "LANG": getenv("LANG", "C.UTF-8")}
		for k, v := range opts.Env {
			env[k] = v
		}
		bin := opts.Bin
		if bin == "" {
			bin = "/usr/local/bin/pi"
		}
		// sudoers grants SETENV for this one command, so VAR=value args are the whole env.
		sudoArgs := []string{"-n", "-u", opts.RunAs, "-H"}
		sudoArgs = append(sudoArgs, envList(env, true)...)
		sudoArgs = append(sudoArgs, bin)
		cmd = exec.Command("sudo", append(sudoArgs, args...)...)
		cmd.Env = envList(env, false)
	} else {
		bin := opts.Bin
		if bin == "" {
			bin = "pi"
		}
		cmd = exec.Command(bin, args...)
		cmd.Env = os.Environ()
		for k, v := range opts.Env {
			cmd.Env = append(cmd.Env, k+"="+v)
		}
	}
	cmd.Dir = opts.Cwd
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	p := &Pi{opts: opts, cmd: cmd, stdin: stdin, exited: make(chan struct{})}
	name := opts.SessionName
	if name == "" {
		name = "?"
	}
	go func() {
		sc := bufio.NewScanner(stderr)
		sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
		for sc.Scan() {
			if s := strings.TrimSpace(sc.Text()); s != "" {
				log.Printf("[pi:%s] %s", name, clip(s, 400))
			}
		}
	}()
	go p.read(stdout)
	return p, nil
}

func getenv(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func envList(env map[string]string, skipEmpty bool) []string {
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := []string{}
	for _, k := range keys {
		if skipEmpty && env[k] == "" {
			continue
		}
		out = append(out, k+"="+env[k])
	}
	return out
}

func (p *Pi) read(stdout io.Reader) {
	r := bufio.NewReaderSize(stdout, 1<<20)
	for {
		line, err := r.ReadString('\n')
		if len(line) > 0 && (err == nil || err == io.EOF) {
			line = strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
			if strings.TrimSpace(line) != "" {
				var ev map[string]any
				if json.Unmarshal([]byte(line), &ev) == nil {
					p.onEvent(ev, line)
				}
			}
		}
		if err != nil {
			break
		}
	}
	waitErr := p.cmd.Wait()
	code := -1
	if p.cmd.ProcessState != nil {
		code = p.cmd.ProcessState.ExitCode()
	}
	_ = waitErr
	err := fmt.Errorf("pi exited with code %s", exitCode(code))
	p.mu.Lock()
	p.state = piClosed
	if p.stopTimer != nil {
		p.stopTimer.Stop()
		p.stopTimer = nil
	}
	cur := p.current
	p.current = nil
	q := p.queue
	p.queue = nil
	p.mu.Unlock()
	if cur != nil {
		if cur.timer != nil {
			cur.timer.Stop()
		}
		cur.endReplies()
		cur.done <- result{err: err}
	}
	for _, x := range q {
		x.endReplies()
		x.done <- result{err: err}
	}
	close(p.exited)
}

func exitCode(c int) string {
	if c < 0 {
		return "null"
	}
	return fmt.Sprint(c)
}

func (p *Pi) onEvent(ev map[string]any, line string) {
	p.mu.Lock()
	cur := p.current
	settledOld := cur == nil && p.state == piDrainingAbort && ev["type"] == "agent_settled"
	if settledOld {
		if p.stopTimer != nil {
			p.stopTimer.Stop()
			p.stopTimer = nil
		}
		p.state = piIdle
	}
	p.mu.Unlock()
	if settledOld {
		p.pump()
	}
	if cur == nil {
		return
	}
	switch ev["type"] {
	case "message_update":
		e, _ := ev["assistantMessageEvent"].(map[string]any)
		if e == nil {
			return
		}
		if e["type"] == "text_delta" && p.opts.OnDelta != nil {
			d, _ := e["delta"].(string)
			p.opts.OnDelta(d)
		}
		if e["type"] == "toolcall_start" && p.opts.OnTool != nil {
			n, _ := e["toolName"].(string)
			p.opts.OnTool(n)
		}
	case "message_end":
		msg, _ := ev["message"].(map[string]any)
		if p.opts.OnEntry != nil {
			p.entries(msg, toolArgs(line))
		}
		if msg != nil && msg["role"] == "assistant" {
			p.mu.Lock()
			if msg["stopReason"] == "error" {
				cur.modelErr, _ = msg["errorMessage"].(string)
				if cur.modelErr == "" {
					cur.modelErr = "unknown error"
				}
			} else {
				cur.modelErr = ""
			}
			p.mu.Unlock()
			if content, ok := msg["content"].([]any); ok {
				var b strings.Builder
				for _, c := range content {
					if m, ok := c.(map[string]any); ok && m["type"] == "text" {
						s, _ := m["text"].(string)
						b.WriteString(s)
					}
				}
				if strings.TrimSpace(b.String()) != "" {
					stop, _ := msg["stopReason"].(string)
					p.mu.Lock()
					cur.text = b.String()
					// Text beside tool calls is narration; an answer is a message that ends the step.
					if stop != "toolUse" && cur.replies != nil && p.current == cur {
						cur.replies <- b.String()
					}
					p.mu.Unlock()
				}
			}
		}
	case "agent_settled":
		p.mu.Lock()
		cur.settled = true
		p.mu.Unlock()
		p.reconcile()
	case "queue_update":
		var q []string
		if raw, ok := ev["steering"].([]any); ok {
			for _, x := range raw {
				if s, ok := x.(string); ok {
					q = append(q, s)
				}
			}
		}
		p.mu.Lock()
		p.queued = q
		p.dropDelivered()
		p.mu.Unlock()
		p.reconcile()
	case "response":
		if ev["command"] != "steer" {
			return
		}
		p.mu.Lock()
		for _, st := range p.steers {
			if !st.acked {
				st.acked = true
				break
			}
		}
		p.dropDelivered()
		p.mu.Unlock()
		p.reconcile()
	case "extension_error":
		if p.opts.OnNotice != nil {
			msg := "unknown"
			if s, ok := ev["error"].(string); ok && s != "" {
				msg = s
			} else if s, ok := ev["message"].(string); ok && s != "" {
				msg = s
			}
			p.opts.OnNotice("extension error: " + msg)
		}
	}
}

func clip(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

func (p *Pi) entries(msg map[string]any, args []json.RawMessage) {
	emit := p.opts.OnEntry
	if msg == nil {
		return
	}
	content, _ := msg["content"].([]any)
	switch msg["role"] {
	case "assistant":
		if content == nil {
			return
		}
		for i, c := range content {
			m, ok := c.(map[string]any)
			if !ok {
				continue
			}
			switch m["type"] {
			case "text":
				if s, _ := m["text"].(string); strings.TrimSpace(s) != "" {
					emit(Entry{Role: "assistant", Kind: "text", Text: s})
				}
			case "thinking":
				if s, _ := m["thinking"].(string); strings.TrimSpace(s) != "" {
					emit(Entry{Role: "assistant", Kind: "thinking", Text: clip(s, 2000)})
				}
			case "toolCall":
				// The arguments as JSON.stringify writes them: pi's key order, no HTML escaping.
				text := "{}"
				if i < len(args) && len(args[i]) > 0 && string(args[i]) != "null" {
					text = jsjson.Stringify(args[i])
				}
				name, _ := m["name"].(string)
				emit(Entry{Role: "assistant", Kind: "tool", Text: name + " " + clip(text, 600)})
			}
		}
	case "toolResult":
		var b strings.Builder
		for _, c := range content {
			m, ok := c.(map[string]any)
			if !ok {
				continue
			}
			switch m["type"] {
			case "text":
				s, _ := m["text"].(string)
				b.WriteString(s)
			case "image":
				b.WriteString("[image]")
			}
		}
		emit(Entry{Role: "user", Kind: "result", Text: clip(b.String(), 1500)})
	}
}

// toolArgs returns each content item's raw "arguments" of a message_end line, by index.
func toolArgs(line string) []json.RawMessage {
	var ev struct {
		Message struct {
			Content []struct {
				Arguments json.RawMessage `json:"arguments"`
			} `json:"content"`
		} `json:"message"`
	}
	if json.Unmarshal([]byte(line), &ev) != nil {
		return nil
	}
	out := make([]json.RawMessage, len(ev.Message.Content))
	for i, c := range ev.Message.Content {
		out[i] = c.Arguments
	}
	return out
}

// dropDelivered forgets acked steers pi no longer holds in its queue: the model has them.
// Caller holds p.mu.
func (p *Pi) dropDelivered() {
	left := map[string]int{}
	for _, q := range p.queued {
		left[q]++
	}
	keep := p.steers[:0]
	for _, st := range p.steers {
		switch {
		case !st.acked:
			keep = append(keep, st)
		case left[st.message] > 0:
			left[st.message]--
			keep = append(keep, st)
		}
	}
	p.steers = keep
}

// reconcile ends the current prompt once pi is idle and every steered message reached
// the model. A steer that landed just after pi went idle sits in pi's queue until the
// next prompt; it is pulled back out and sent as a prompt of its own, inside this turn.
func (p *Pi) reconcile() {
	p.mu.Lock()
	cur := p.current
	if cur == nil || !cur.settled {
		p.mu.Unlock()
		return
	}
	if len(p.steers) == 0 {
		p.mu.Unlock()
		p.finish(nil)
		return
	}
	for _, st := range p.steers {
		if !st.acked {
			p.mu.Unlock()
			return
		}
	}
	var texts []string
	var images []Image
	for _, st := range p.steers {
		texts = append(texts, st.message)
		images = append(images, st.images...)
	}
	p.steers = nil
	p.queued = nil
	cur.settled = false
	p.writeMu.Lock()
	p.mu.Unlock()
	p.writeLocked(map[string]any{"type": "clear_queue"})
	msg := map[string]any{"type": "prompt", "message": strings.Join(texts, "\n\n")}
	if len(images) > 0 {
		msg["images"] = images
	}
	p.writeLocked(msg)
	p.writeMu.Unlock()
}

func (p *Pi) finish(err error) { p.end(nil, err, false) }

// end finishes turn x (the current one when nil), if it is still the one running, and
// says whether it did. stop marks pi as draining an abort, so the next prompt waits.
func (p *Pi) end(x *pending, err error, stop bool) bool {
	p.mu.Lock()
	cur := p.current
	if cur == nil || (x != nil && cur != x) {
		p.mu.Unlock()
		return false
	}
	p.current = nil
	p.steers = nil
	if cur.timer != nil {
		cur.timer.Stop()
	}
	if p.state != piClosed {
		if stop {
			p.state = piDrainingAbort
			if p.stopTimer != nil {
				p.stopTimer.Stop()
			}
			wait := p.opts.StopWait
			if wait == 0 {
				wait = 10 * time.Second
			}
			p.stopGen++
			gen := p.stopGen
			p.stopTimer = time.AfterFunc(wait, func() {
				p.onStopTimeout(gen)
			})
		} else {
			p.state = piIdle
		}
	}
	var r result
	switch {
	case err != nil:
		r.err = err
	case cur.aborted:
		r.reply = cur.text
		if r.reply == "" {
			r.reply = "(stopped)"
		}
	case cur.modelErr != "":
		r.err = modelError(cur.modelErr)
	default:
		r.reply = cur.text
		if r.reply == "" {
			r.reply = "(no response)"
		}
	}
	cur.endReplies()
	p.mu.Unlock()
	cur.done <- r
	p.pump()
	return true
}

func (p *Pi) onStopTimeout(gen uint64) {
	p.mu.Lock()
	if p.state != piDrainingAbort || p.stopGen != gen {
		p.mu.Unlock()
		return
	}
	p.stopTimer = nil
	p.state = piIdle
	p.mu.Unlock()
	p.pump()
}

// modelError shortens pi's "401: {json}" provider errors to "model call failed (401): message".
func modelError(s string) error {
	status, body, ok := strings.Cut(s, ": ")
	var e struct {
		Message string `json:"message"`
		Error   struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if ok && json.Unmarshal([]byte(body), &e) == nil {
		if m := strings.TrimSpace(e.Message + e.Error.Message); m != "" {
			return fmt.Errorf("model call failed (%s): %s", status, clip(m, 300))
		}
	}
	return errors.New("model call failed: " + clip(s, 300))
}

func (p *Pi) pump() {
	p.mu.Lock()
	if p.state != piIdle || len(p.queue) == 0 {
		p.mu.Unlock()
		return
	}
	next := p.queue[0]
	p.queue = p.queue[1:]
	p.current = next
	p.state = piRunning
	next.timer = time.AfterFunc(next.timeout, func() {
		// pi is still working on it: end the turn here first (so the settle the abort brings
		// can't be taken for it), then stop pi, and hold the next prompt until it has, or
		// its late answer would be taken for the next prompt's.
		if !p.end(next, errors.New("pi prompt timed out"), true) {
			return
		}
		p.send(map[string]any{"type": "abort"})
	})
	p.writeMu.Lock()
	p.mu.Unlock()
	msg := map[string]any{"type": "prompt", "message": next.message}
	if len(next.images) > 0 {
		msg["images"] = next.images
	}
	p.writeLocked(msg)
	p.writeMu.Unlock()
}

// ErrClosed is returned when prompting a closed process.
var ErrClosed = errors.New("pi process is closed")

// Prompt sends a prompt and waits for the assistant's final text when the turn
// settles. Prompts are serialized per process. timeout 0 means DefaultTimeout.
func (p *Pi) Prompt(message string, timeout time.Duration, images []Image) (string, error) {
	t, err := p.Start(message, timeout, images, nil)
	if err != nil {
		return "", err
	}
	return t.Wait()
}

// Turn is one prompt: queued, then running, then settled. Messages steered into it
// while it runs are answered inside it, so it can produce any number of answers.
type Turn struct {
	p *Pi
	x *pending
	// replied is closed once every answer has gone to onReply.
	replied chan struct{}
}

// Start queues a prompt without waiting. onReply, if set, gets each answer in order
// as soon as the model finishes it, on its own goroutine.
func (p *Pi) Start(message string, timeout time.Duration, images []Image, onReply func(string)) (*Turn, error) {
	if timeout == 0 {
		timeout = DefaultTimeout
	}
	p.mu.Lock()
	if p.state == piClosed {
		p.mu.Unlock()
		return nil, ErrClosed
	}
	x := &pending{message: message, images: images, timeout: timeout, done: make(chan result, 1), onReply: onReply}
	t := &Turn{p: p, x: x, replied: make(chan struct{})}
	if onReply != nil {
		x.replies = make(chan string, 64)
		go func() {
			defer close(t.replied)
			for r := range x.replies {
				onReply(r)
			}
		}()
	} else {
		close(t.replied)
	}
	p.queue = append(p.queue, x)
	p.mu.Unlock()
	p.pump()
	return t, nil
}

// Wait blocks until the turn settles and every answer has been handed to onReply. The
// result is the last text, or a placeholder when there was none.
func (t *Turn) Wait() (string, error) {
	r := <-t.x.done
	t.x.done <- r
	<-t.replied
	return r.reply, r.err
}

// Steer sends a message into this turn while it runs. False when the turn is not the
// one running (still queued, or over); the caller then sends it as its own prompt.
func (t *Turn) Steer(message string, images []Image) bool {
	return t.p.steer(t.x, message, images)
}

// Steer redirects the running turn before its next model call. False when idle.
func (p *Pi) Steer(message string, images []Image) bool {
	return p.steer(nil, message, images)
}

func (p *Pi) steer(x *pending, message string, images []Image) bool {
	p.mu.Lock()
	ok := p.state == piRunning && p.current != nil && (x == nil || p.current == x)
	if ok {
		p.steers = append(p.steers, &steered{message: message, images: images})
	}
	p.mu.Unlock()
	if !ok {
		return false
	}
	msg := map[string]any{"type": "steer", "message": message}
	if len(images) > 0 {
		msg["images"] = images
	}
	p.send(msg)
	return true
}

// Abort stops the current run; the in-flight prompt resolves with whatever text exists.
func (p *Pi) Abort() bool {
	p.mu.Lock()
	ok := p.state == piRunning && p.current != nil
	if ok {
		p.current.aborted = true
	}
	p.mu.Unlock()
	if !ok {
		return false
	}
	p.send(map[string]any{"type": "abort"})
	return true
}

// Busy reports whether a prompt is running.
func (p *Pi) Busy() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.state == piRunning
}

func (p *Pi) send(obj any) {
	p.writeMu.Lock()
	p.writeLocked(obj)
	p.writeMu.Unlock()
}

func (p *Pi) writeLocked(obj any) {
	b, err := json.Marshal(obj)
	if err != nil {
		return
	}
	_, _ = p.stdin.Write(append(b, '\n'))
}

// Close asks pi to exit and terminates it.
func (p *Pi) Close() {
	p.mu.Lock()
	if p.state == piClosed {
		p.mu.Unlock()
		return
	}
	p.state = piClosed
	if p.stopTimer != nil {
		p.stopTimer.Stop()
		p.stopTimer = nil
	}
	p.mu.Unlock()
	p.send(map[string]any{"type": "exit"})
	if p.cmd.Process != nil {
		_ = p.cmd.Process.Signal(sigterm)
	}
}

// Exited is closed when the process has gone.
func (p *Pi) Exited() <-chan struct{} { return p.exited }
