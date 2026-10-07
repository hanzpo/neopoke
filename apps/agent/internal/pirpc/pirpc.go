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
}

type pending struct {
	message string
	images  []Image
	text    string
	timeout time.Duration
	done    chan result
	timer   *time.Timer
}

type result struct {
	reply string
	err   error
}

// Pi is one running pi process.
type Pi struct {
	opts     Options
	cmd      *exec.Cmd
	stdin    io.WriteCloser
	mu       sync.Mutex
	queue    []*pending
	current  *pending
	closed   bool
	aborting bool
	exited   chan struct{}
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
	p.closed = true
	cur := p.current
	p.current = nil
	q := p.queue
	p.queue = nil
	p.mu.Unlock()
	if cur != nil {
		if cur.timer != nil {
			cur.timer.Stop()
		}
		cur.done <- result{err: err}
	}
	for _, x := range q {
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
	p.mu.Unlock()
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
			if content, ok := msg["content"].([]any); ok {
				var b strings.Builder
				for _, c := range content {
					if m, ok := c.(map[string]any); ok && m["type"] == "text" {
						s, _ := m["text"].(string)
						b.WriteString(s)
					}
				}
				if strings.TrimSpace(b.String()) != "" {
					p.mu.Lock()
					cur.text = b.String()
					p.mu.Unlock()
				}
			}
		}
	case "agent_settled":
		p.finish(nil)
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

func (p *Pi) finish(err error) {
	p.mu.Lock()
	cur := p.current
	if cur == nil {
		p.mu.Unlock()
		return
	}
	p.current = nil
	if cur.timer != nil {
		cur.timer.Stop()
	}
	var r result
	switch {
	case err != nil:
		r.err = err
	case p.aborting:
		p.aborting = false
		r.reply = cur.text
		if r.reply == "" {
			r.reply = "(stopped)"
		}
	default:
		r.reply = cur.text
		if r.reply == "" {
			r.reply = "(no response)"
		}
	}
	p.mu.Unlock()
	cur.done <- r
	p.pump()
}

func (p *Pi) pump() {
	p.mu.Lock()
	if p.current != nil || p.closed || len(p.queue) == 0 {
		p.mu.Unlock()
		return
	}
	next := p.queue[0]
	p.queue = p.queue[1:]
	p.current = next
	next.timer = time.AfterFunc(next.timeout, func() {
		p.mu.Lock()
		still := p.current == next
		p.mu.Unlock()
		if still {
			p.finish(errors.New("pi prompt timed out"))
		}
	})
	p.mu.Unlock()
	msg := map[string]any{"type": "prompt", "message": next.message}
	if len(next.images) > 0 {
		msg["images"] = next.images
	}
	p.send(msg)
}

// ErrClosed is returned when prompting a closed process.
var ErrClosed = errors.New("pi process is closed")

// Prompt sends a prompt and waits for the assistant's final text when the turn
// settles. Prompts are serialized per process. timeout 0 means DefaultTimeout.
func (p *Pi) Prompt(message string, timeout time.Duration, images []Image) (string, error) {
	if timeout == 0 {
		timeout = DefaultTimeout
	}
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return "", ErrClosed
	}
	x := &pending{message: message, images: images, timeout: timeout, done: make(chan result, 1)}
	p.queue = append(p.queue, x)
	p.mu.Unlock()
	p.pump()
	r := <-x.done
	return r.reply, r.err
}

// Steer redirects a running turn before its next model call. False when idle.
func (p *Pi) Steer(message string, images []Image) bool {
	p.mu.Lock()
	ok := !p.closed && p.current != nil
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
	ok := !p.closed && p.current != nil
	if ok {
		p.aborting = true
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
	return p.current != nil
}

func (p *Pi) send(obj any) {
	b, err := json.Marshal(obj)
	if err != nil {
		return
	}
	_, _ = p.stdin.Write(append(b, '\n'))
}

// Close asks pi to exit and terminates it.
func (p *Pi) Close() {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	p.closed = true
	p.mu.Unlock()
	p.send(map[string]any{"type": "exit"})
	if p.cmd.Process != nil {
		_ = p.cmd.Process.Signal(sigterm)
	}
}

// Exited is closed when the process has gone.
func (p *Pi) Exited() <-chan struct{} { return p.exited }
