package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/hanzpo/neopoke/apps/agent/internal/tasks"
)

// TermPane opens a task pane as a live terminal.
type TermPane interface {
	OpenTerm(ctx context.Context, block string) (tasks.TermStream, error)
}

// serveTerm streams a pane to a terminal emulator on the board and types what Hanz types
// into it. The board gets the screen once as a text message, then the program's output
// as binary messages as Rex streams it.
func serveTerm(w http.ResponseWriter, r *http.Request, rx TermPane, block string) error {
	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{"bearer"}, InsecureSkipVerify: true})
	if err != nil {
		return nil
	}
	defer ws.CloseNow()
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	fail := func(err error) error {
		msg, _ := json.Marshal(map[string]string{"t": "error", "error": err.Error()})
		ws.Write(r.Context(), websocket.MessageText, msg)
		return nil
	}
	slow := time.AfterFunc(20*time.Second, cancel)
	term, err := rx.OpenTerm(ctx, block)
	if err != nil {
		return fail(err)
	}
	defer term.Close()
	out := make(chan []byte, 256)
	readErr := make(chan error, 1)
	go func() {
		defer close(out)
		for {
			b, err := term.Read(ctx)
			if err != nil {
				readErr <- err
				return
			}
			out <- b
		}
	}()
	screen, err := term.CaptureVT(ctx)
	if !slow.Stop() || err != nil {
		if err == nil {
			err = context.DeadlineExceeded
		}
		return fail(err)
	}
	// Output that came in while the screen was captured is mostly in it already.
	for drained := false; !drained; {
		select {
		case <-out:
		default:
			drained = true
		}
	}
	msg, _ := json.Marshal(map[string]string{"t": "screen", "vt": screen})
	if ws.Write(ctx, websocket.MessageText, msg) != nil {
		return nil
	}

	var mu sync.Mutex
	var pending strings.Builder
	typed := make(chan struct{}, 1)
	go func() {
		for {
			_, open := <-typed
			mu.Lock()
			text := pending.String()
			pending.Reset()
			mu.Unlock()
			if text != "" {
				term.Type(ctx, text)
			}
			if !open {
				return
			}
		}
	}()
	go func() {
		defer cancel()
		defer close(typed)
		for {
			_, data, err := ws.Read(ctx)
			if err != nil {
				return
			}
			var m struct {
				T          string
				Data       string
				Cols, Rows int
			}
			if json.Unmarshal(data, &m) != nil {
				continue
			}
			switch m.T {
			case "input":
				mu.Lock()
				pending.WriteString(m.Data)
				mu.Unlock()
				select {
				case typed <- struct{}{}:
				default:
				}
			case "resize":
				if m.Cols >= 20 && m.Rows >= 5 && m.Cols <= 400 && m.Rows <= 200 {
					term.Resize(ctx, m.Cols, m.Rows)
				}
			}
		}
	}()
	for {
		select {
		case b, ok := <-out:
			if !ok {
				if err := <-readErr; ctx.Err() == nil {
					return fail(err)
				}
				return nil
			}
			if ws.Write(ctx, websocket.MessageBinary, b) != nil {
				return nil
			}
		case <-ctx.Done():
			return nil
		}
	}
}
