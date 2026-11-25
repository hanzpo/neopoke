// A live connection to a Rex server: its control WebSocket, and a data WebSocket that
// streams one terminal's output as it is written. The daemon reaches each server through
// `rex __internal dial-stdio` run on the host, so both connections are HTTP over that
// process's standard input and output.

package tasks

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/coder/websocket"
)

const (
	rexAPIRevision   = 14
	rexControlProto  = "rex.control.v1"
	rexTerminalProto = "rex.data.terminal.v1"
)

// RexDial opens a raw connection to a host's Rex server.
type RexDial func(ctx context.Context) (net.Conn, error)

// HostRexDial connects to the host's Rex server through rex's stdio bridge.
func HostRexDial(cfg HostConfig) RexDial {
	return func(ctx context.Context) (net.Conn, error) {
		args := []string{"__internal", "dial-stdio", "--autostart=false"}
		if cfg.RexServer != "" {
			args = append(args, "-S", cfg.RexServer)
		}
		argv := hostArgv(cfg, cfg.Rex, args)
		cmd := exec.Command(argv[0], argv[1:]...)
		in, err := cmd.StdinPipe()
		if err != nil {
			return nil, err
		}
		out, err := cmd.StdoutPipe()
		if err != nil {
			return nil, err
		}
		if err := cmd.Start(); err != nil {
			return nil, err
		}
		return &cmdConn{r: out, w: in, cmd: cmd}, nil
	}
}

type cmdConn struct {
	r    io.Reader
	w    io.WriteCloser
	cmd  *exec.Cmd
	once sync.Once
}

func (c *cmdConn) Read(b []byte) (int, error)  { return c.r.Read(b) }
func (c *cmdConn) Write(b []byte) (int, error) { return c.w.Write(b) }
func (c *cmdConn) Close() error {
	c.once.Do(func() {
		c.w.Close()
		c.cmd.Process.Signal(syscall.SIGTERM)
		go func() {
			t := time.AfterFunc(2*time.Second, func() { c.cmd.Process.Kill() })
			c.cmd.Wait()
			t.Stop()
		}()
	})
	return nil
}
func (c *cmdConn) LocalAddr() net.Addr              { return stdioAddr{} }
func (c *cmdConn) RemoteAddr() net.Addr             { return stdioAddr{} }
func (c *cmdConn) SetDeadline(time.Time) error      { return nil }
func (c *cmdConn) SetReadDeadline(time.Time) error  { return nil }
func (c *cmdConn) SetWriteDeadline(time.Time) error { return nil }

type stdioAddr struct{}

func (stdioAddr) Network() string { return "stdio" }
func (stdioAddr) String() string  { return "rex" }

// RexLive is one control connection to a Rex server.
type RexLive struct {
	hc   *http.Client
	ctl  *websocket.Conn
	ctx  context.Context
	stop context.CancelFunc

	mu    sync.Mutex
	next  int
	waits map[string]chan rexResponse
	err   error
}

type rexResponse struct {
	Payload json.RawMessage `json:"payload"`
	Error   *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

// DialRexLive opens a control connection and says hello.
func DialRexLive(ctx context.Context, dial RexDial) (*RexLive, error) {
	hc := &http.Client{Transport: &http.Transport{
		DialContext:       func(ctx context.Context, _, _ string) (net.Conn, error) { return dial(ctx) },
		DisableKeepAlives: true,
	}}
	ctl, _, err := websocket.Dial(ctx, "ws://rex/api/control", &websocket.DialOptions{
		HTTPClient: hc, Subprotocols: []string{rexControlProto}, CompressionMode: websocket.CompressionDisabled,
	})
	if err != nil {
		return nil, rexDialError(err)
	}
	ctl.SetReadLimit(8 << 20)
	hello, _ := json.Marshal(map[string]any{
		"type": "hello", "api_revision": rexAPIRevision,
		"client": map[string]any{"kind": "cli", "name": "neopoke", "version": "1"},
	})
	if err := ctl.Write(ctx, websocket.MessageText, hello); err != nil {
		ctl.CloseNow()
		return nil, err
	}
	_, b, err := ctl.Read(ctx)
	if err != nil {
		ctl.CloseNow()
		return nil, err
	}
	var welcome struct{ Type, Protocol string }
	if json.Unmarshal(b, &welcome) != nil || welcome.Type != "welcome" || welcome.Protocol != rexControlProto {
		ctl.CloseNow()
		return nil, fmt.Errorf("rex: unexpected welcome %q", SliceUTF16(string(b), 200))
	}
	lctx, stop := context.WithCancel(context.Background())
	l := &RexLive{hc: hc, ctl: ctl, ctx: lctx, stop: stop, waits: map[string]chan rexResponse{}}
	go l.read()
	return l, nil
}

func rexDialError(err error) error {
	if rexDownRe.MatchString(err.Error()) || strings.Contains(err.Error(), "EOF") {
		return errors.New("the Rex server is not running")
	}
	return err
}

func (l *RexLive) read() {
	for {
		_, b, err := l.ctl.Read(l.ctx)
		if err != nil {
			l.mu.Lock()
			l.err = err
			for id, ch := range l.waits {
				close(ch)
				delete(l.waits, id)
			}
			l.mu.Unlock()
			l.stop()
			return
		}
		var m struct {
			Type string `json:"type"`
			ID   string `json:"id"`
			rexResponse
		}
		if json.Unmarshal(b, &m) != nil || m.Type != "response" {
			continue
		}
		l.mu.Lock()
		ch := l.waits[m.ID]
		delete(l.waits, m.ID)
		l.mu.Unlock()
		if ch != nil {
			ch <- m.rexResponse
		}
	}
}

// Call runs a server method and decodes its result into out.
func (l *RexLive) Call(ctx context.Context, method string, payload, out any) error {
	l.mu.Lock()
	if l.err != nil {
		err := l.err
		l.mu.Unlock()
		return err
	}
	l.next++
	id := strconv.Itoa(l.next)
	ch := make(chan rexResponse, 1)
	l.waits[id] = ch
	l.mu.Unlock()
	req, _ := json.Marshal(map[string]any{"type": "request", "id": id, "method": method, "payload": payload})
	if err := l.ctl.Write(ctx, websocket.MessageText, req); err != nil {
		l.mu.Lock()
		delete(l.waits, id)
		l.mu.Unlock()
		return err
	}
	select {
	case res, ok := <-ch:
		if !ok {
			return fmt.Errorf("rex %s: the connection closed", method)
		}
		if res.Error != nil {
			return fmt.Errorf("rex %s: %s", method, res.Error.Message)
		}
		if out == nil {
			return nil
		}
		return json.Unmarshal(res.Payload, out)
	case <-ctx.Done():
		l.mu.Lock()
		delete(l.waits, id)
		l.mu.Unlock()
		return ctx.Err()
	}
}

// Done is closed when the control connection ends.
func (l *RexLive) Done() <-chan struct{} { return l.ctx.Done() }

// Close ends the connection.
func (l *RexLive) Close() {
	l.ctl.Close(websocket.StatusNormalClosure, "")
	l.stop()
}

// Attach attaches to the session labeled label and returns its ID.
func (l *RexLive) Attach(ctx context.Context, label string) (string, error) {
	var list struct {
		Sessions []struct {
			SessionID string `json:"session_id"`
			Label     string `json:"label"`
		} `json:"sessions"`
	}
	if err := l.Call(ctx, "session.list", map[string]any{}, &list); err != nil {
		return "", err
	}
	for _, s := range list.Sessions {
		if s.Label == label {
			return s.SessionID, l.Call(ctx, "session.attach", map[string]any{"session_id": s.SessionID}, nil)
		}
	}
	return "", fmt.Errorf("rex: no session %s", label)
}

// BlockCall runs a block's own method.
func (l *RexLive) BlockCall(ctx context.Context, session, block, method string, args map[string]any, out any) error {
	return l.Call(ctx, method, map[string]any{"session_id": session, "block_id": block, "args": args}, out)
}

// RexTerm is one terminal block on a live connection: its output as it is written, and
// typing, resizing and screen captures through the control connection.
type RexTerm struct {
	live    *RexLive
	session string
	block   string
	data    *websocket.Conn
	filter  *termFilter
}

// OpenRexTerm connects to block in the session labeled session and starts its stream.
func OpenRexTerm(ctx context.Context, dial RexDial, session, block string) (*RexTerm, error) {
	live, err := DialRexLive(ctx, dial)
	if err != nil {
		return nil, err
	}
	t, err := live.term(ctx, session, block)
	if err != nil {
		live.Close()
		return nil, err
	}
	return t, nil
}

func (l *RexLive) term(ctx context.Context, label, block string) (*RexTerm, error) {
	session, err := l.Attach(ctx, label)
	if err != nil {
		return nil, err
	}
	var ticket struct {
		Ticket string `json:"ticket"`
	}
	if err := l.Call(ctx, "data.connect", map[string]any{
		"session_id": session, "block_id": block, "data_ref_id": "terminal", "subprotocol": rexTerminalProto,
	}, &ticket); err != nil {
		return nil, err
	}
	raw, err := base64.RawURLEncoding.DecodeString(ticket.Ticket)
	if err != nil || len(raw) != 16 {
		return nil, fmt.Errorf("rex: bad data ticket %q", ticket.Ticket)
	}
	data, _, err := websocket.Dial(ctx, "ws://rex/api/data", &websocket.DialOptions{
		HTTPClient: l.hc, Subprotocols: []string{rexTerminalProto}, CompressionMode: websocket.CompressionDisabled,
	})
	if err != nil {
		return nil, rexDialError(err)
	}
	data.SetReadLimit(4 << 20)
	if err := data.Write(ctx, websocket.MessageBinary, append([]byte{0x01}, raw...)); err != nil {
		data.CloseNow()
		return nil, err
	}
	_, w, err := data.Read(ctx)
	if err != nil {
		data.CloseNow()
		return nil, err
	}
	if len(w) == 2 && w[0] == 0x82 {
		data.CloseNow()
		return nil, fmt.Errorf("rex refused the terminal stream (reason %d)", w[1])
	}
	if len(w) != 32 || w[0] != 0x81 {
		data.CloseNow()
		return nil, fmt.Errorf("rex: unexpected stream welcome %x", w)
	}
	nonce := binary.LittleEndian.Uint64(w[24:32])
	return &RexTerm{live: l, session: session, block: block, data: data, filter: newTermFilter(nonce)}, nil
}

// Read waits for the next output from the terminal's program. The stream's opening
// snapshot and Rex's own messages are left out, so it may wait for more than one chunk.
func (t *RexTerm) Read(ctx context.Context) ([]byte, error) {
	for {
		_, b, err := t.data.Read(ctx)
		if err != nil {
			return nil, err
		}
		if out := t.filter.feed(b); len(out) > 0 {
			return out, nil
		}
	}
}

// CaptureVT is the block's screen and recent scrollback as escape sequences.
func (t *RexTerm) CaptureVT(ctx context.Context) (string, error) {
	return captureVT(t.block, func(_, method string, args map[string]any, out any) error {
		return t.live.BlockCall(ctx, t.session, t.block, method, args, out)
	})
}

// Type types text into the block as it is.
func (t *RexTerm) Type(ctx context.Context, text string) error {
	return t.live.BlockCall(ctx, t.session, t.block, "com.superlogical.terminal.write", map[string]any{"data": text}, nil)
}

// Resize asks for a size in columns and rows.
func (t *RexTerm) Resize(ctx context.Context, cols, rows int) error {
	return t.live.BlockCall(ctx, t.session, t.block, "com.superlogical.terminal.resize", map[string]any{"columns": cols, "rows": rows}, nil)
}

// Close ends the stream and the control connection.
func (t *RexTerm) Close() {
	t.data.Close(websocket.StatusNormalClosure, "")
	t.live.Close()
}

// termFilter takes a terminal stream apart: it drops the Ghostty snapshot the stream opens
// with (the first Rex message ends it) and Rex's own messages, ESC _ rex1;<nonce>;<json> ESC \.
type termFilter struct {
	marker   []byte
	snapshot bool
	pend     []byte
}

func newTermFilter(nonce uint64) *termFilter {
	return &termFilter{marker: []byte(fmt.Sprintf("\x1b_rex1;%d;", nonce)), snapshot: true}
}

func (f *termFilter) feed(b []byte) []byte {
	f.pend = append(f.pend, b...)
	var out []byte
	for {
		i := bytes.Index(f.pend, f.marker)
		if i < 0 {
			keep := partialSuffix(f.pend, f.marker)
			if !f.snapshot {
				out = append(out, f.pend[:len(f.pend)-keep]...)
			}
			f.pend = append([]byte{}, f.pend[len(f.pend)-keep:]...)
			return out
		}
		if !f.snapshot {
			out = append(out, f.pend[:i]...)
		}
		end := bytes.Index(f.pend[i:], []byte("\x1b\\"))
		if end < 0 {
			f.pend = append([]byte{}, f.pend[i:]...)
			return out
		}
		f.snapshot = false
		f.pend = f.pend[i+end+2:]
	}
}

// partialSuffix is the length of the longest end of b that starts marker.
func partialSuffix(b, marker []byte) int {
	for n := min(len(b), len(marker)-1); n > 0; n-- {
		if bytes.HasPrefix(marker, b[len(b)-n:]) {
			return n
		}
	}
	return 0
}
