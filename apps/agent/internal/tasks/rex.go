// Rex (experimental, superlogical.com/rex): a Mac durable task Hanz chose to run in Rex
// instead of tmux (the board's Terminal toggle, Task.Terminal). tmux stays the default.
//
// rexTmux answers the tmux commands durable.go sends, so the controller is unchanged:
// tmux's session, windows and panes are a Rex session, its windows and their blocks.
// Rex IDs ("window:…", "block:…") never look like tmux's ("@5", "%11"), so a started
// task stays with the terminal it opened in, and a tmux window that reaches Rex (Adopt
// lists both) is passed on to tmux.

package tasks

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// BackendRex is Task.Terminal for a task run in Rex.
const BackendRex = "rex"

// Bracketed paste, which tmux's paste-buffer -p adds and rex send does not.
const (
	pasteStart = "\x1b[200~"
	pasteEnd   = "\x1b[201~"
)

// rexSessionMu: Rex allows two sessions with one label (tmux refuses the second), and
// every later lookup by label would then be ambiguous. Creating it is serialized.
var rexSessionMu sync.Mutex

var rexDownRe = regexp.MustCompile(`rex server is not running|connecting to Rex server`)

// RexRunner runs the rex CLI on the host.
type RexRunner func(args []string, input string) (string, error)

type rexTmux struct {
	rex RexRunner
	// tmux takes the windows tmux opened before the switch.
	tmux Tmux

	mu      sync.Mutex
	buffers map[string]string
	cols    int
	rows    int
}

// HostRex runs Rex on the host, with tmux kept for windows it already has. timeout 0
// means 15s.
func HostRex(cfg HostConfig, timeout time.Duration) Tmux {
	return newRexTmux(func(args []string, input string) (string, error) {
		// Never start a server of our own: a Mac without Rex running is asleep, as far as
		// neopoke cares, and the task stays queued.
		out, err := HostRun(cfg, cfg.Rex, append(append([]string{}, args...), "--autostart=false"), []byte(input), timeout)
		if err != nil && rexDownRe.MatchString(err.Error()) {
			// Its dial error says "no such file or directory", which would read as permanent.
			where, _, _ := strings.Cut(err.Error(), ": ")
			return "", errors.New(where + ": the Rex server is not running")
		}
		return out, err
	}, HostTmux(cfg, timeout))
}

func newRexTmux(rex RexRunner, tmux Tmux) *rexTmux {
	return &rexTmux{rex: rex, tmux: tmux, buffers: map[string]string{}, cols: 200, rows: 50}
}

// flagValue is the word after flag, or "".
func flagValue(args []string, flag string) string {
	for i := 0; i < len(args)-1; i++ {
		if args[i] == flag {
			return args[i+1]
		}
	}
	return ""
}

// Run answers one tmux command.
func (r *rexTmux) Run(args []string, input string) (string, error) {
	target := flagValue(args, "-t")
	if strings.HasPrefix(target, "@") || strings.HasPrefix(target, "%") {
		return r.tmux.Run(args, input)
	}
	switch args[0] {
	case "has-session":
		_, err := r.rex([]string{"session", "inspect", Session, "--json"}, "")
		return "", err
	case "new-session":
		rexSessionMu.Lock()
		defer rexSessionMu.Unlock()
		if _, err := r.rex([]string{"session", "inspect", Session, "--json"}, ""); err == nil {
			return "", nil
		}
		_, err := r.rex([]string{"new", Session, "--window", flagValue(args, "-n"), "--json"}, "")
		return "", err
	case "set-option":
		// default-size: Rex has none, so each new block is sized instead.
		if len(args) > 4 && args[3] == "default-size" {
			c, rows, ok := strings.Cut(args[4], "x")
			cols, err1 := strconv.Atoi(c)
			n, err2 := strconv.Atoi(rows)
			if ok && err1 == nil && err2 == nil {
				r.mu.Lock()
				r.cols, r.rows = cols, n
				r.mu.Unlock()
			}
		}
		return "", nil
	case "new-window":
		out, err := r.rex([]string{"window", "new", "-s", Session, flagValue(args, "-n"), "--focus=false", "--json"}, "")
		if err != nil {
			return "", err
		}
		var w struct {
			WindowID string   `json:"window_id"`
			BlockIDs []string `json:"block_ids"`
		}
		if err := json.Unmarshal([]byte(out), &w); err != nil || w.WindowID == "" {
			return "", fmt.Errorf("rex window new: unexpected output %q", SliceUTF16(out, 200))
		}
		for _, b := range w.BlockIDs {
			r.size(b)
		}
		return w.WindowID + "\n", nil
	case "list-windows":
		out, err := r.rex([]string{"window", "ls", "-s", Session, "--json"}, "")
		if err != nil {
			return "", err
		}
		var s struct {
			Windows []struct {
				WindowID string `json:"window_id"`
			} `json:"windows"`
		}
		if err := json.Unmarshal([]byte(out), &s); err != nil {
			return "", err
		}
		var b strings.Builder
		for _, w := range s.Windows {
			b.WriteString(w.WindowID + "\n")
		}
		// tmux's own windows too, if it still has any.
		if old, err := r.tmux.Run(args, input); err == nil {
			b.WriteString(old)
		}
		return b.String(), nil
	case "list-panes":
		blocks, err := r.blocks(target)
		if err != nil {
			return "", err
		}
		var b strings.Builder
		for i, id := range blocks {
			fmt.Fprintf(&b, "%d %s\n", i, id)
		}
		return b.String(), nil
	case "split-window":
		anchor := target
		if strings.HasPrefix(target, "window:") {
			blocks, err := r.blocks(target)
			if err != nil {
				return "", err
			}
			if len(blocks) == 0 {
				return "", fmt.Errorf("rex window %s has no blocks", target)
			}
			anchor = blocks[0]
		}
		dir := "right"
		if slices.Contains(args, "-v") {
			dir = "below"
		}
		ratio := strings.TrimSuffix(flagValue(args, "-l"), "%")
		if ratio == "" {
			ratio = "50"
		}
		out, err := r.rex([]string{"split", "-s", Session, "-b", anchor, "--split", dir, "--ratio", ratio, "--focus=false", "--json"}, "")
		if err != nil {
			return "", err
		}
		var s struct {
			BlockIDs []string `json:"block_ids"`
		}
		if err := json.Unmarshal([]byte(out), &s); err != nil {
			return "", err
		}
		for _, b := range s.BlockIDs {
			r.size(b)
		}
		return "", nil
	case "send-keys":
		if slices.Contains(args, "-l") {
			_, err := r.rex([]string{"send", "-s", Session, "-b", target}, args[len(args)-1])
			return "", err
		}
		keys := []string{"send-key", "-s", Session, "-b", target}
		for _, k := range args[3:] {
			keys = append(keys, rexKey(k))
		}
		_, err := r.rex(keys, "")
		return "", err
	case "load-buffer":
		r.mu.Lock()
		r.buffers[flagValue(args, "-b")] = input
		r.mu.Unlock()
		return "", nil
	case "paste-buffer":
		name := flagValue(args, "-b")
		r.mu.Lock()
		text, ok := r.buffers[name]
		if slices.Contains(args, "-d") {
			delete(r.buffers, name)
		}
		r.mu.Unlock()
		if !ok {
			return "", fmt.Errorf("no buffer %s", name)
		}
		// tmux pastes line feeds as carriage returns, which is what Claude has always got.
		text = strings.ReplaceAll(text, "\n", "\r")
		if slices.Contains(args, "-p") {
			text = pasteStart + text + pasteEnd
		}
		_, err := r.rex([]string{"send", "-s", Session, "-b", target}, text)
		return "", err
	case "capture-pane":
		return r.capture(target, slices.Contains(args, "-J"), flagValue(args, "-S"))
	case "kill-pane":
		_, err := r.rex([]string{"block", "close", "-s", Session, target}, "")
		return "", err
	case "kill-window":
		_, err := r.rex([]string{"window", "close", "-s", Session, target}, "")
		return "", err
	}
	return "", fmt.Errorf("rex: tmux %s is not supported", args[0])
}

// blocks are a window's blocks in the order they were made, which is tmux's pane order
// for durable.go's layout (Claude, then the shell below it, then the dev server beside
// that). Rex IDs are UUIDv7, so they sort by creation.
func (r *rexTmux) blocks(window string) ([]string, error) {
	out, err := r.rex([]string{"block", "ls", "-s", Session, "-w", window, "--json"}, "")
	if err != nil {
		return nil, err
	}
	var l struct {
		Blocks []struct {
			BlockID string `json:"block_id"`
		} `json:"blocks"`
	}
	if err := json.Unmarshal([]byte(out), &l); err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(l.Blocks))
	for _, b := range l.Blocks {
		ids = append(ids, b.BlockID)
	}
	sort.Strings(ids)
	return ids, nil
}

// size gives a new block the default size. A block no app is showing is 80x24, which
// cramps Claude's UI and the board's screen view (tmux's default-size, for Rex); an
// app that opens the session sizes it to fit. Best effort.
func (r *rexTmux) size(block string) {
	r.mu.Lock()
	cols, rows := r.cols, r.rows
	r.mu.Unlock()
	_, _ = r.rex([]string{"api", "call", "-s", Session, "com.superlogical.terminal.resize",
		fmt.Sprintf(`{"block_id":%q,"args":{"columns":%d,"rows":%d}}`, block, cols, rows)}, "")
}

// capture is capture-pane: the visible screen, plus history lines when start is -N.
// rex capture prints the scrollback as well, so it is cut to the screen's height.
func (r *rexTmux) capture(block string, unwrap bool, start string) (string, error) {
	out, err := r.rex([]string{"api", "call", "-s", Session, "com.superlogical.terminal.size", fmt.Sprintf(`{"block_id":%q}`, block)}, "")
	if err != nil {
		return "", err
	}
	var size struct {
		Rows int `json:"rows"`
	}
	if err := json.Unmarshal([]byte(out), &size); err != nil {
		return "", err
	}
	keep := size.Rows
	if n, err := strconv.Atoi(start); err == nil && n < 0 {
		keep -= n
	}
	args := []string{"capture", "-s", Session, "-b", block}
	if unwrap {
		args = append(args, "--unwrap")
	}
	screen, err := r.rex(args, "")
	if err != nil {
		return "", err
	}
	lines := strings.Split(strings.TrimSuffix(screen, "\n"), "\n")
	if keep > 0 && len(lines) > keep {
		lines = lines[len(lines)-keep:]
	}
	return strings.Join(lines, "\n") + "\n", nil
}

// rexKey is a tmux key name as Rex writes it: Enter is enter, C-c is ctrl+c.
func rexKey(k string) string {
	if rest, ok := strings.CutPrefix(k, "C-"); ok {
		return "ctrl+" + strings.ToLower(rest)
	}
	return strings.ToLower(k)
}
