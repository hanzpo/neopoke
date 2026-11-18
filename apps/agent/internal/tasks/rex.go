// Rex (superlogical.com/rex) is the terminal every durable task runs in, driven with the
// rex CLI on its host. Each host has one session (Session), one window per task, and
// blocks in that window for the agent, its shell and a dev server.

package tasks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// Bracketed paste, which rex send does not add itself.
const (
	pasteStart = "\x1b[200~"
	pasteEnd   = "\x1b[201~"
)

// A block no app is showing is 80x24, which cramps Claude's UI and the board's screen
// view; an app that opens the session sizes it to fit.
const (
	blockCols = 200
	blockRows = 50
)

// rexSessionMu: Rex allows two sessions with one label, and every later lookup by label
// would then be ambiguous. Creating it is serialized.
var rexSessionMu sync.Mutex

var rexDownRe = regexp.MustCompile(`rex server is not running|connecting to Rex server`)

// RexRunner runs the rex CLI on the host.
type RexRunner func(args []string, input string) (string, error)

// Rex is the Rex server on one host.
type Rex struct {
	run  RexRunner
	dial RexDial
}

// NewRex drives Rex through run.
func NewRex(run RexRunner) *Rex { return &Rex{run: run} }

// HostRex runs Rex on the host. timeout 0 means 15s.
func HostRex(cfg HostConfig, timeout time.Duration) *Rex {
	r := NewRex(func(args []string, input string) (string, error) {
		// Never start a server of our own: a Mac without Rex running is asleep, as far as
		// neopoke cares, and the task stays queued. On EC2 systemd keeps one running.
		args = append(append([]string{}, args...), "--autostart=false")
		if cfg.RexServer != "" {
			args = append(args, "-S", cfg.RexServer)
		}
		out, err := HostRun(cfg, cfg.Rex, args, []byte(input), timeout)
		if err != nil && rexDownRe.MatchString(err.Error()) {
			// Its dial error says "no such file or directory", which would read as permanent.
			where, _, _ := strings.Cut(err.Error(), ": ")
			return "", errors.New(where + ": the Rex server is not running")
		}
		return out, err
	})
	r.dial = HostRexDial(cfg)
	return r
}

// WithDial lets a Rex open live connections through dial.
func (r *Rex) WithDial(dial RexDial) *Rex {
	r.dial = dial
	return r
}

// TermStream is a live terminal block (rexlive.go).
type TermStream interface {
	Read(ctx context.Context) ([]byte, error)
	CaptureVT(ctx context.Context) (string, error)
	Type(ctx context.Context, text string) error
	Resize(ctx context.Context, cols, rows int) error
	Close()
}

// OpenTerm streams a block of the task session live.
func (r *Rex) OpenTerm(ctx context.Context, block string) (TermStream, error) {
	if r.dial == nil {
		return nil, errors.New("no live connection to this host's Rex")
	}
	return OpenRexTerm(ctx, r.dial, Session, block)
}

// EnsureSession makes the session unless it is there already.
func (r *Rex) EnsureSession() error {
	rexSessionMu.Lock()
	defer rexSessionMu.Unlock()
	if _, err := r.run([]string{"session", "inspect", Session, "--json"}, ""); err == nil {
		return nil
	}
	_, err := r.run([]string{"new", Session, "--window", "home", "--json"}, "")
	return err
}

// NewWindow opens a window in the background and returns its ID.
func (r *Rex) NewWindow(name string) (string, error) {
	out, err := r.run([]string{"window", "new", "-s", Session, name, "--focus=false", "--json"}, "")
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
	return w.WindowID, nil
}

// Windows are the session's window IDs.
func (r *Rex) Windows() ([]string, error) {
	out, err := r.run([]string{"window", "ls", "-s", Session, "--json"}, "")
	if err != nil {
		return nil, err
	}
	var s struct {
		Windows []struct {
			WindowID string `json:"window_id"`
		} `json:"windows"`
	}
	if err := json.Unmarshal([]byte(out), &s); err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(s.Windows))
	for _, w := range s.Windows {
		ids = append(ids, w.WindowID)
	}
	return ids, nil
}

// Blocks are a window's blocks in the order they were made (the agent, the shell, the
// dev server). Rex IDs are UUIDv7, so they sort by creation.
func (r *Rex) Blocks(window string) ([]string, error) {
	out, err := r.run([]string{"block", "ls", "-s", Session, "-w", window, "--json"}, "")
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

// Split opens a block beside block (dir is right or below) taking percent of its space.
func (r *Rex) Split(block, dir string, percent int) error {
	out, err := r.run([]string{"split", "-s", Session, "-b", block, "--split", dir, "--ratio", fmt.Sprint(percent), "--focus=false", "--json"}, "")
	if err != nil {
		return err
	}
	var s struct {
		BlockIDs []string `json:"block_ids"`
	}
	if err := json.Unmarshal([]byte(out), &s); err != nil {
		return err
	}
	for _, b := range s.BlockIDs {
		r.size(b)
	}
	return nil
}

// Type types text into a block as it is.
func (r *Rex) Type(block, text string) error {
	_, err := r.run([]string{"send", "-s", Session, "-b", block}, text)
	return err
}

// Keys presses keys in a block, in one write (Rex's key names: enter, escape, ctrl+c).
func (r *Rex) Keys(block string, keys ...string) error {
	_, err := r.run(append([]string{"send-key", "-s", Session, "-b", block}, keys...), "")
	return err
}

// Paste pastes text as one bracketed paste, line feeds as the carriage returns a terminal
// sends.
func (r *Rex) Paste(block, text string) error {
	return r.Type(block, pasteStart+strings.ReplaceAll(text, "\n", "\r")+pasteEnd)
}

// Capture is a block's screen, plus history lines of scrollback above it, wrapped lines
// joined. rex capture prints all the scrollback, so it is cut to the screen's height.
func (r *Rex) Capture(block string, history int) (string, error) {
	out, err := r.run([]string{"api", "call", "-s", Session, "com.superlogical.terminal.size", fmt.Sprintf(`{"block_id":%q}`, block)}, "")
	if err != nil {
		return "", err
	}
	var size struct {
		Rows int `json:"rows"`
	}
	if err := json.Unmarshal([]byte(out), &size); err != nil {
		return "", err
	}
	keep := size.Rows + history
	screen, err := r.run([]string{"capture", "-s", Session, "-b", block, "--unwrap"}, "")
	if err != nil {
		return "", err
	}
	lines := strings.Split(strings.TrimSuffix(screen, "\n"), "\n")
	if keep > 0 && len(lines) > keep {
		lines = lines[len(lines)-keep:]
	}
	return strings.Join(lines, "\n") + "\n", nil
}

// Bare reports whether a block's shell has nothing running in it: the program typed into
// it exited, or Rex restarted and restored the block as a new shell.
func (r *Rex) Bare(block string) (bool, error) {
	type proc struct {
		PID int `json:"pid"`
	}
	var p struct {
		Child      *proc `json:"child"`
		Foreground *proc `json:"foreground"`
	}
	if err := r.call(block, "com.superlogical.terminal.process", map[string]any{}, &p); err != nil {
		return false, err
	}
	return p.Child != nil && p.Foreground != nil && p.Foreground.PID == p.Child.PID, nil
}

// CloseBlock closes a block and whatever runs in it.
func (r *Rex) CloseBlock(block string) error {
	_, err := r.run([]string{"block", "close", "-s", Session, block}, "")
	return err
}

// CloseWindow closes a window and every block in it.
func (r *Rex) CloseWindow(window string) error {
	_, err := r.run([]string{"window", "close", "-s", Session, window}, "")
	return err
}

// size gives a new block the default size. Best effort.
func (r *Rex) size(block string) {
	_, _ = r.run([]string{"api", "call", "-s", Session, "com.superlogical.terminal.resize",
		fmt.Sprintf(`{"block_id":%q,"args":{"columns":%d,"rows":%d}}`, block, blockCols, blockRows)}, "")
}

// CaptureVT is a block's screen and recent scrollback as escape sequences that redraw it
// with its colors, modes and cursor, for a terminal emulator to show. Long scrollback is
// cut to its last vtTail bytes at a line break, keeping the modes set at the start.
func (r *Rex) CaptureVT(block string) (string, error) { return captureVT(block, r.call) }

type blockCall func(block, method string, args map[string]any, out any) error

func captureVT(block string, call blockCall) (string, error) {
	var head struct {
		Content string `json:"content"`
		ID      int64  `json:"id"`
		Total   int    `json:"total"`
	}
	if err := call(block, "com.superlogical.terminal.format", map[string]any{
		"format": "vt", "max_bytes": vtTail, "extra_cursor": true, "extra_modes": true,
		"extra_style": true, "extra_scrolling_region": true,
	}, &head); err != nil {
		return "", err
	}
	if head.ID == 0 {
		return head.Content, nil
	}
	var tail strings.Builder
	for off := max(head.Total-vtTail, 0); ; {
		var part struct {
			Data string `json:"data"`
			EOF  bool   `json:"eof"`
		}
		if err := call(block, "com.superlogical.terminal.blob_read", map[string]any{"id": head.ID, "offset": off, "max_bytes": 983040}, &part); err != nil {
			return "", err
		}
		tail.WriteString(part.Data)
		off += len(part.Data)
		if part.EOF || part.Data == "" {
			break
		}
	}
	rest := tail.String()
	if i := strings.Index(rest, "\r\n"); i >= 0 {
		rest = rest[i+2:]
	}
	return vtModes.FindString(head.Content) + rest, nil
}

const vtTail = 256 << 10

var vtModes = regexp.MustCompile(`^(\x1b\[[0-9;?]*[a-zA-Z])*`)

func (r *Rex) call(block, method string, args map[string]any, out any) error {
	req, _ := json.Marshal(map[string]any{"block_id": block, "args": args})
	res, err := r.run([]string{"api", "call", "-s", Session, method, string(req)}, "")
	if err != nil {
		return err
	}
	return json.Unmarshal([]byte(res), out)
}

// Resize asks for a block size in columns and rows.
func (r *Rex) Resize(block string, cols, rows int) error {
	_, err := r.run([]string{"api", "call", "-s", Session, "com.superlogical.terminal.resize",
		fmt.Sprintf(`{"block_id":%q,"args":{"columns":%d,"rows":%d}}`, block, cols, rows)}, "")
	return err
}
