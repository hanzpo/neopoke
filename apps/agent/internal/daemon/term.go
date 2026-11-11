package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
)

// TermPane is a task pane as a terminal: its screen as escape sequences, typed input and
// its size.
type TermPane interface {
	CaptureVT(block string) (string, error)
	Type(block, text string) error
	Resize(block string, cols, rows int) error
}

// serveTerm streams a pane's screen to a terminal emulator on the board and types what
// Hanz types into it. Rex's live output stream isn't public, so the screen is captured
// whenever it may have changed (often right after input, rarely when idle) and sent
// only when it did.
func serveTerm(w http.ResponseWriter, r *http.Request, rx TermPane, block string) error {
	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{"bearer"}, InsecureSkipVerify: true})
	if err != nil {
		return nil
	}
	defer ws.CloseNow()
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	poke := make(chan struct{}, 1)
	wake := func() {
		select {
		case poke <- struct{}{}:
		default:
		}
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
				rx.Type(block, text)
				wake()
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
					rx.Resize(block, m.Cols, m.Rows)
				}
			}
			wake()
		}
	}()
	last := ""
	lastChange := time.Now()
	lastInput := time.Now()
	for {
		screen, err := rx.CaptureVT(block)
		if err != nil {
			msg, _ := json.Marshal(map[string]string{"t": "error", "error": err.Error()})
			ws.Write(ctx, websocket.MessageText, msg)
			return nil
		}
		if screen != last {
			last, lastChange = screen, time.Now()
			msg, _ := json.Marshal(map[string]string{"t": "screen", "vt": screen})
			if ws.Write(ctx, websocket.MessageText, msg) != nil {
				return nil
			}
		}
		wait := 250 * time.Millisecond
		switch {
		case time.Since(lastInput) < 2*time.Second:
			wait = 80 * time.Millisecond
		case time.Since(lastChange) > 10*time.Second:
			wait = time.Second
		}
		select {
		case <-ctx.Done():
			return nil
		case <-poke:
			lastInput = time.Now()
			time.Sleep(40 * time.Millisecond)
		case <-time.After(wait):
		}
	}
}
