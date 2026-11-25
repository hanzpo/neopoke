package daemon

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/hanzpo/neopoke/apps/agent/internal/cdp"
)

// viewMsg is everything the viewer sends: its size, Hanz's input, and answers to the
// page's dialogs and file pickers.
type viewMsg struct {
	T       string  `json:"t"`
	W       float64 `json:"w"`
	H       float64 `json:"h"`
	DPR     float64 `json:"dpr"`
	Type    string  `json:"type"`
	X       float64 `json:"x"`
	Y       float64 `json:"y"`
	Button  string  `json:"button"`
	Clicks  int     `json:"clicks"`
	DX      float64 `json:"dx"`
	DY      float64 `json:"dy"`
	Key     string  `json:"key"`
	Code    string  `json:"code"`
	KeyCode int     `json:"keyCode"`
	Text    string  `json:"text"`
	Mods    int     `json:"mods"`
	Command string  `json:"command"`
	URL     string  `json:"url"`
	Accept  bool    `json:"accept"`
	Files   []struct {
		Name string `json:"name"`
		Data string `json:"data"`
	} `json:"files"`
}

// liveTab is one viewer's session with a tab: its own CDP connection, sized to the
// viewer, streaming frames and page state, taking input in the order it was sent.
type liveTab struct {
	b       *Browsers
	id      string
	conn    *cdp.Conn
	ws      *websocket.Conn
	mu      sync.Mutex
	chooser int64 // backendNodeId of the file input waiting on Hanz, 0 for none
	w, h    float64
	dpr     float64
	// out carries everything but frames, in order; frame holds only the newest frame,
	// so a slow viewer skips frames instead of falling behind.
	out   chan []byte
	frame chan liveFrame
}

type liveFrame struct {
	data    string
	session int
}

func (lt *liveTab) send(v any) {
	b, _ := json.Marshal(v)
	select {
	case lt.out <- b:
	default:
	}
}

func (lt *liveTab) sendFrame(f liveFrame) {
	for {
		select {
		case lt.frame <- f:
			return
		default:
		}
		select {
		case old := <-lt.frame:
			go lt.conn.Call(context.Background(), "Page.screencastFrameAck", map[string]any{"sessionId": old.session}, nil)
		default:
		}
	}
}

// write sends to the viewer. A frame is acknowledged to Chrome only once it has gone
// out, so Chrome paces its frames to what the connection carries.
func (lt *liveTab) write(ctx context.Context) {
	put := func(b []byte) bool {
		wctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		return lt.ws.Write(wctx, websocket.MessageText, b) == nil
	}
	for {
		select {
		case <-ctx.Done():
			return
		case b := <-lt.out:
			if !put(b) {
				return
			}
		case f := <-lt.frame:
			lt.mu.Lock()
			w, h := lt.w, lt.h
			lt.mu.Unlock()
			b, _ := json.Marshal(map[string]any{"t": "frame", "data": f.data, "w": w, "h": h})
			ok := put(b)
			if f.session != 0 {
				lt.conn.Call(ctx, "Page.screencastFrameAck", map[string]any{"sessionId": f.session}, nil)
			}
			if !ok {
				return
			}
		}
	}
}

func (b *Browsers) serveLive(w http.ResponseWriter, r *http.Request, id string) error {
	conn, err := b.Chrome.Attach(r.Context(), id)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return nil
	}
	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{"bearer"}, InsecureSkipVerify: true})
	if err != nil {
		conn.Close()
		return nil
	}
	ws.SetReadLimit(32 << 20)
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	lt := &liveTab{b: b, id: id, conn: conn, ws: ws, w: 1280, h: 800, dpr: 1, out: make(chan []byte, 256), frame: make(chan liveFrame, 1)}
	defer conn.Close()
	defer ws.CloseNow()
	for _, m := range []string{"Page.enable", "Runtime.enable"} {
		conn.Call(ctx, m, nil, nil)
	}
	conn.Call(ctx, "Page.setInterceptFileChooserDialog", map[string]any{"enabled": true}, nil)
	go lt.events(ctx, cancel)
	go func() {
		lt.write(ctx)
		cancel()
	}()
	lt.state(ctx)
	// Input runs in order on its own goroutine. A click that opens an alert doesn't
	// return until the alert is answered, so answers to dialogs skip the queue.
	queue := make(chan viewMsg, 1024)
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case m := <-queue:
				lt.run(ctx, m)
			}
		}
	}()
	for {
		_, data, err := ws.Read(ctx)
		if err != nil {
			return nil
		}
		var m viewMsg
		if json.Unmarshal(data, &m) != nil {
			continue
		}
		if m.T != "view" {
			b.Hold(id, "hanz", "")
		}
		if m.T == "dialog" {
			go lt.run(ctx, m)
			continue
		}
		select {
		case queue <- m:
		default:
			lt.send(map[string]string{"t": "error", "error": "input is backed up"})
		}
	}
}

func (lt *liveTab) run(ctx context.Context, m viewMsg) {
	if err := lt.handle(ctx, m); err != nil {
		lt.send(map[string]string{"t": "error", "error": err.Error()})
	}
}

func (lt *liveTab) screencast(ctx context.Context) {
	lt.mu.Lock()
	w, h, dpr := lt.w, lt.h, lt.dpr
	lt.mu.Unlock()
	lt.conn.Call(ctx, "Page.stopScreencast", nil, nil)
	lt.conn.Call(ctx, "Page.startScreencast", map[string]any{"format": "jpeg", "quality": 80, "maxWidth": int(w * dpr), "maxHeight": int(h * dpr)}, nil)
	if f, err := still(ctx, lt.conn); err == nil {
		lt.sendFrame(liveFrame{data: f.Data})
	}
}

func (lt *liveTab) state(ctx context.Context) {
	var h struct {
		Current int `json:"currentIndex"`
		Entries []struct {
			URL   string `json:"url"`
			Title string `json:"title"`
		} `json:"entries"`
	}
	if lt.conn.Call(ctx, "Page.getNavigationHistory", nil, &h) != nil || h.Current >= len(h.Entries) {
		return
	}
	e := h.Entries[h.Current]
	lt.send(map[string]any{"t": "nav", "url": e.URL, "title": e.Title, "back": h.Current > 0, "forward": h.Current < len(h.Entries)-1})
}

func (lt *liveTab) events(ctx context.Context, done context.CancelFunc) {
	defer done()
	for {
		select {
		case <-ctx.Done():
			return
		case ev, ok := <-lt.conn.Events():
			if !ok {
				lt.send(map[string]string{"t": "gone"})
				time.Sleep(200 * time.Millisecond)
				lt.ws.Close(websocket.StatusNormalClosure, "tab closed")
				return
			}
			switch ev.Method {
			case "Page.screencastFrame":
				var f struct {
					Data      string `json:"data"`
					SessionID int    `json:"sessionId"`
					Metadata  struct {
						W float64 `json:"deviceWidth"`
						H float64 `json:"deviceHeight"`
					} `json:"metadata"`
				}
				if json.Unmarshal(ev.Params, &f) == nil {
					// Frames go out at the viewer's size in CSS pixels; Chrome's metadata is
					// in device pixels on some versions.
					lt.sendFrame(liveFrame{data: f.Data, session: f.SessionID})
				}
			case "Page.frameStartedLoading":
				lt.send(map[string]any{"t": "loading", "on": true})
			case "Page.frameStoppedLoading", "Page.loadEventFired":
				lt.send(map[string]any{"t": "loading", "on": false})
				go lt.state(ctx)
			case "Page.frameNavigated", "Page.navigatedWithinDocument":
				go lt.state(ctx)
			case "Page.javascriptDialogOpening":
				var d struct {
					Type, Message, DefaultPrompt string
				}
				json.Unmarshal(ev.Params, &d)
				lt.send(map[string]any{"t": "dialog", "type": d.Type, "message": d.Message, "default": d.DefaultPrompt})
			case "Page.fileChooserOpened":
				var f struct {
					BackendNodeID int64  `json:"backendNodeId"`
					Mode          string `json:"mode"`
				}
				json.Unmarshal(ev.Params, &f)
				lt.mu.Lock()
				lt.chooser = f.BackendNodeID
				lt.mu.Unlock()
				lt.send(map[string]any{"t": "files", "multiple": f.Mode == "selectMultiple"})
			}
		}
	}
}

// editing are the ⌘ shortcuts a Mac sends that Chrome on Linux knows as commands.
var editing = map[string]string{"a": "selectAll", "z": "undo", "Z": "redo", "x": "cut", "c": "copy", "v": "paste"}

func (lt *liveTab) handle(ctx context.Context, m viewMsg) error {
	c := lt.conn
	switch m.T {
	case "view":
		if m.W < 200 || m.H < 150 {
			return nil
		}
		dpr := min(max(m.DPR, 1), 2)
		lt.mu.Lock()
		lt.w, lt.h, lt.dpr = m.W, m.H, dpr
		lt.mu.Unlock()
		if err := c.Call(ctx, "Emulation.setDeviceMetricsOverride", map[string]any{"width": int(m.W), "height": int(m.H), "deviceScaleFactor": dpr, "mobile": false}, nil); err != nil {
			return err
		}
		lt.screencast(ctx)
	case "mouse":
		typ := map[string]string{"down": "mousePressed", "up": "mouseReleased", "move": "mouseMoved", "wheel": "mouseWheel"}[m.Type]
		if typ == "" {
			return fmt.Errorf("unknown mouse event %q", m.Type)
		}
		p := map[string]any{"type": typ, "x": m.X, "y": m.Y, "modifiers": m.Mods}
		switch m.Type {
		case "down":
			p["button"], p["clickCount"], p["buttons"] = orStr(m.Button, "left"), max(m.Clicks, 1), 1
		case "up":
			p["button"], p["clickCount"] = orStr(m.Button, "left"), max(m.Clicks, 1)
		case "move":
			if m.Button == "left" {
				p["button"], p["buttons"] = "left", 1
			}
		case "wheel":
			p["deltaX"], p["deltaY"] = m.DX, m.DY
		}
		return c.Call(ctx, "Input.dispatchMouseEvent", p, nil)
	case "key":
		mods := m.Mods
		var commands []string
		if mods&4 != 0 { // ⌘ on the Mac is Ctrl to Chrome on Linux
			mods = mods&^4 | 2
			if cmd := editing[m.Key]; cmd != "" && m.Type == "down" {
				commands = []string{cmd}
			}
		}
		p := map[string]any{"key": m.Key, "code": m.Code, "windowsVirtualKeyCode": m.KeyCode, "nativeVirtualKeyCode": m.KeyCode, "modifiers": mods}
		switch {
		case m.Type == "up":
			p["type"] = "keyUp"
		case m.Text != "" && mods&^8 == 0:
			p["type"], p["text"], p["unmodifiedText"] = "keyDown", m.Text, m.Text
		default:
			p["type"] = "rawKeyDown"
			if len(commands) > 0 {
				p["commands"] = commands
			}
		}
		return c.Call(ctx, "Input.dispatchKeyEvent", p, nil)
	case "text":
		return c.Call(ctx, "Input.insertText", map[string]any{"text": m.Text}, nil)
	case "copy":
		var text string
		c.Eval(ctx, `(() => { const a = document.activeElement; if (a && typeof a.selectionStart === "number" && a.selectionEnd > a.selectionStart) return a.value.slice(a.selectionStart, a.selectionEnd); return String(getSelection() || ""); })()`, &text)
		lt.send(map[string]any{"t": "copied", "text": text})
	case "nav":
		return c.Call(ctx, "Page.navigate", map[string]any{"url": withScheme(m.URL)}, nil)
	case "back", "forward":
		var h struct {
			Current int `json:"currentIndex"`
			Entries []struct {
				ID int `json:"id"`
			} `json:"entries"`
		}
		if err := c.Call(ctx, "Page.getNavigationHistory", nil, &h); err != nil {
			return err
		}
		i := h.Current - 1
		if m.T == "forward" {
			i = h.Current + 1
		}
		if i < 0 || i >= len(h.Entries) {
			return nil
		}
		return c.Call(ctx, "Page.navigateToHistoryEntry", map[string]any{"entryId": h.Entries[i].ID}, nil)
	case "reload":
		return c.Call(ctx, "Page.reload", nil, nil)
	case "stop":
		return c.Call(ctx, "Page.stopLoading", nil, nil)
	case "dialog":
		return c.Call(ctx, "Page.handleJavaScriptDialog", map[string]any{"accept": m.Accept, "promptText": m.Text}, nil)
	case "files":
		lt.mu.Lock()
		hasChooser := lt.chooser != 0
		lt.mu.Unlock()
		if !hasChooser {
			return fmt.Errorf("the page isn't asking for a file")
		}
		dir, err := os.MkdirTemp("", "neopoke-upload-")
		if err != nil {
			return err
		}
		var paths []string
		for _, f := range m.Files {
			b, err := base64.StdEncoding.DecodeString(f.Data)
			if err != nil {
				os.RemoveAll(dir)
				return fmt.Errorf("%s isn't base64", f.Name)
			}
			p := filepath.Join(dir, filepath.Base(strings.ReplaceAll(f.Name, "\x00", "")))
			if err := os.WriteFile(p, b, 0o644); err != nil {
				os.RemoveAll(dir)
				return err
			}
			paths = append(paths, p)
		}
		lt.mu.Lock()
		node := lt.chooser
		lt.chooser = 0
		lt.mu.Unlock()
		if node == 0 {
			os.RemoveAll(dir)
			return fmt.Errorf("the page isn't asking for a file")
		}
		time.AfterFunc(10*time.Minute, func() { os.RemoveAll(dir) })
		return c.Call(ctx, "DOM.setFileInputFiles", map[string]any{"files": paths, "backendNodeId": node}, nil)
	default:
		return fmt.Errorf("unknown message %q", m.T)
	}
	return nil
}

func orStr(s, def string) string {
	if s == "" {
		return def
	}
	return s
}
