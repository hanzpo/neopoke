package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/hanzpo/neopoke/apps/agent/internal/cdp"
)

// Browsers lets Hanz watch the box's Chrome tabs and drive one himself: a screencast
// of the tab streamed to the board, and his clicks and keys sent back as input. Tabs
// an agent is filling in are marked, and an agent leaves a tab alone once Hanz has
// touched it.
type Browsers struct {
	Chrome *cdp.Browser
	// Jobs are the tabs job applications were filled in, by tab ID, with a label; they
	// count as Hanz's even after a restart forgets who held them.
	Jobs func() map[string]string
	// Opened are the tabs Hanz opened from the board, kept in OpenedFile across restarts.
	OpenedFile string
	opened     map[string]bool

	mu      sync.Mutex
	casts   map[string]*screencast
	holders map[string]Holder
}

// Holder is who has a tab: an agent working in it, or Hanz.
type Holder struct {
	By    string    `json:"by"`
	Label string    `json:"label,omitempty"`
	Since time.Time `json:"since"`
}

func NewBrowsers(chrome *cdp.Browser) *Browsers {
	return &Browsers{Chrome: chrome, casts: map[string]*screencast{}, holders: map[string]Holder{}, opened: map[string]bool{}}
}

// LoadOpened reads the tabs Hanz opened before a restart.
func (b *Browsers) LoadOpened(path string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.OpenedFile = path
	var ids []string
	if raw, err := os.ReadFile(path); err == nil && json.Unmarshal(raw, &ids) == nil {
		for _, id := range ids {
			b.opened[id] = true
		}
	}
}

// saveOpened writes the opened tabs; the caller holds b.mu.
func (b *Browsers) saveOpened() {
	if b.OpenedFile == "" {
		return
	}
	ids := make([]string, 0, len(b.opened))
	for id := range b.opened {
		ids = append(ids, id)
	}
	raw, _ := json.Marshal(ids)
	os.WriteFile(b.OpenedFile, raw, 0o600)
}

// Hold marks a tab as an agent's (label says what for), unless Hanz has it.
func (b *Browsers) Hold(tab, by, label string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if h, ok := b.holders[tab]; ok && h.By == "hanz" && by != "hanz" {
		return false
	}
	b.holders[tab] = Holder{By: by, Label: label, Since: time.Now()}
	return true
}

// Release lets go of a tab held by by.
func (b *Browsers) Release(tab, by string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if h, ok := b.holders[tab]; ok && h.By == by {
		delete(b.holders, tab)
	}
}

// HanzHas is whether Hanz took the tab over.
func (b *Browsers) HanzHas(tab string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.holders[tab].By == "hanz"
}

type browserTab struct {
	cdp.Tab
	Holder *Holder `json:"holder,omitempty"`
	// Yours is a tab Hanz cares about: one he opened or used, or a job's. The rest are
	// the agents' background tabs (warm logins, blank pages).
	Yours bool `json:"yours"`
}

func (b *Browsers) tabs(ctx context.Context) ([]browserTab, error) {
	list, err := b.Chrome.Tabs(ctx)
	if err != nil {
		return nil, err
	}
	var jobs map[string]string
	if b.Jobs != nil {
		jobs = b.Jobs()
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]browserTab, 0, len(list))
	seen := map[string]bool{}
	for _, t := range list {
		t.WS = ""
		bt := browserTab{Tab: t}
		if h, ok := b.holders[t.ID]; ok {
			bt.Holder = &h
		} else if label, ok := jobs[t.ID]; ok {
			bt.Holder = &Holder{By: "job", Label: label}
		}
		_, isJob := jobs[t.ID]
		bt.Yours = (b.opened[t.ID] || isJob) && t.URL != "about:blank"
		seen[t.ID] = true
		out = append(out, bt)
	}
	for id := range b.holders {
		if !seen[id] {
			delete(b.holders, id)
		}
	}
	for id := range b.opened {
		if !seen[id] {
			delete(b.opened, id)
			b.saveOpened()
		}
	}
	return out, nil
}

// screencast is one tab's frames, shared by everyone watching it.
type screencast struct {
	conn *cdp.Conn
	subs map[chan []byte]struct{}
	last []byte
	stop context.CancelFunc
}

func (b *Browsers) watch(ctx context.Context, id string) (chan []byte, func(), error) {
	b.mu.Lock()
	sc := b.casts[id]
	b.mu.Unlock()
	if sc == nil {
		conn, err := b.Chrome.Attach(ctx, id)
		if err != nil {
			return nil, nil, err
		}
		cctx, cancel := context.WithCancel(context.Background())
		sc = &screencast{conn: conn, subs: map[chan []byte]struct{}{}, stop: cancel}
		if err := conn.Call(ctx, "Page.enable", nil, nil); err != nil {
			conn.Close()
			cancel()
			return nil, nil, err
		}
		if err := conn.Call(ctx, "Page.startScreencast", map[string]any{"format": "jpeg", "quality": 70, "maxWidth": 1600, "maxHeight": 1200, "everyNthFrame": 1}, nil); err != nil {
			conn.Close()
			cancel()
			return nil, nil, err
		}
		b.mu.Lock()
		if other := b.casts[id]; other != nil {
			b.mu.Unlock()
			conn.Close()
			cancel()
			sc = other
		} else {
			b.casts[id] = sc
			b.mu.Unlock()
			go b.pump(cctx, id, sc)
			// The screencast only sends a frame when the page paints; a still page
			// would show nothing, so start from a screenshot.
			if f, err := still(ctx, conn); err == nil {
				msg, _ := json.Marshal(f)
				b.mu.Lock()
				if sc.last == nil {
					sc.last = msg
				}
				b.mu.Unlock()
			}
		}
	}
	ch := make(chan []byte, 8)
	b.mu.Lock()
	if b.casts[id] != sc {
		// The last viewer left and stopped it after it was looked up: start a new one.
		b.mu.Unlock()
		return b.watch(ctx, id)
	}
	sc.subs[ch] = struct{}{}
	last := sc.last
	b.mu.Unlock()
	if last != nil {
		ch <- last
	}
	leave := func() {
		b.mu.Lock()
		delete(sc.subs, ch)
		empty := len(sc.subs) == 0
		if empty && b.casts[id] == sc {
			delete(b.casts, id)
		}
		b.mu.Unlock()
		if empty {
			sc.stop()
			sc.conn.Call(context.Background(), "Page.stopScreencast", nil, nil)
			sc.conn.Close()
		}
	}
	return ch, leave, nil
}

func (b *Browsers) pump(ctx context.Context, id string, sc *screencast) {
	send := func(v any) {
		msg, _ := json.Marshal(v)
		b.mu.Lock()
		if f, ok := v.(frameMsg); ok && f.Type == "frame" {
			sc.last = msg
		}
		for ch := range sc.subs {
			select {
			case ch <- msg:
			default:
			}
		}
		b.mu.Unlock()
	}
	for {
		select {
		case <-ctx.Done():
			return
		case ev, ok := <-sc.conn.Events():
			if !ok {
				send(map[string]string{"type": "gone"})
				return
			}
			switch ev.Method {
			case "Page.screencastFrame":
				var f struct {
					Data      string `json:"data"`
					SessionID int    `json:"sessionId"`
					Metadata  struct {
						DeviceWidth  float64 `json:"deviceWidth"`
						DeviceHeight float64 `json:"deviceHeight"`
					} `json:"metadata"`
				}
				if json.Unmarshal(ev.Params, &f) != nil {
					continue
				}
				go sc.conn.Call(context.Background(), "Page.screencastFrameAck", map[string]any{"sessionId": f.SessionID}, nil)
				send(frameMsg{Type: "frame", Data: f.Data, W: f.Metadata.DeviceWidth, H: f.Metadata.DeviceHeight})
			case "Page.frameNavigated":
				var n struct {
					Frame struct {
						ParentID string `json:"parentId"`
						URL      string `json:"url"`
					} `json:"frame"`
				}
				if json.Unmarshal(ev.Params, &n) == nil && n.Frame.ParentID == "" {
					send(map[string]string{"type": "nav", "url": n.Frame.URL})
				}
			}
		}
	}
}

type frameMsg struct {
	Type string  `json:"type"`
	Data string  `json:"data"`
	W    float64 `json:"w"`
	H    float64 `json:"h"`
}

// Input is one thing Hanz did in the viewer, in the page's CSS pixels.
type Input struct {
	Kind      string  `json:"kind"`
	X         float64 `json:"x"`
	Y         float64 `json:"y"`
	Button    string  `json:"button"`
	Clicks    int     `json:"clicks"`
	DX        float64 `json:"dx"`
	DY        float64 `json:"dy"`
	Key       string  `json:"key"`
	Code      string  `json:"code"`
	Text      string  `json:"text"`
	Modifiers int     `json:"modifiers"`
	URL       string  `json:"url"`
}

// keyCodes are the Windows virtual key codes CDP needs for keys that aren't text.
var keyCodes = map[string]int{
	"Backspace": 8, "Tab": 9, "Enter": 13, "Escape": 27, "PageUp": 33, "PageDown": 34, "End": 35, "Home": 36,
	"ArrowLeft": 37, "ArrowUp": 38, "ArrowRight": 39, "ArrowDown": 40, "Delete": 46, " ": 32,
}

func (b *Browsers) input(ctx context.Context, id string, in Input) error {
	b.mu.Lock()
	sc := b.casts[id]
	b.mu.Unlock()
	var conn *cdp.Conn
	if sc != nil {
		conn = sc.conn
	} else {
		c, err := b.Chrome.Attach(ctx, id)
		if err != nil {
			return err
		}
		defer c.Close()
		conn = c
	}
	b.Hold(id, "hanz", "")
	button := in.Button
	if button == "" {
		button = "left"
	}
	mouse := func(typ string, extra map[string]any) error {
		p := map[string]any{"type": typ, "x": in.X, "y": in.Y, "modifiers": in.Modifiers}
		for k, v := range extra {
			p[k] = v
		}
		return conn.Call(ctx, "Input.dispatchMouseEvent", p, nil)
	}
	switch in.Kind {
	case "move":
		return mouse("mouseMoved", nil)
	case "down":
		return mouse("mousePressed", map[string]any{"button": button, "clickCount": max(1, in.Clicks)})
	case "up":
		return mouse("mouseReleased", map[string]any{"button": button, "clickCount": max(1, in.Clicks)})
	case "wheel":
		return mouse("mouseWheel", map[string]any{"deltaX": in.DX, "deltaY": in.DY})
	case "text":
		return conn.Call(ctx, "Input.insertText", map[string]any{"text": in.Text}, nil)
	case "key":
		code := keyCodes[in.Key]
		if code == 0 && len(in.Key) == 1 {
			code = int(strings.ToUpper(in.Key)[0])
		}
		base := map[string]any{"key": in.Key, "code": in.Code, "windowsVirtualKeyCode": code, "nativeVirtualKeyCode": code, "modifiers": in.Modifiers}
		down := map[string]any{"type": "rawKeyDown"}
		if in.Key == "Enter" {
			down = map[string]any{"type": "keyDown", "text": "\r"}
		}
		for k, v := range base {
			down[k] = v
		}
		if err := conn.Call(ctx, "Input.dispatchKeyEvent", down, nil); err != nil {
			return err
		}
		up := map[string]any{"type": "keyUp"}
		for k, v := range base {
			up[k] = v
		}
		return conn.Call(ctx, "Input.dispatchKeyEvent", up, nil)
	case "navigate":
		u := withScheme(in.URL)
		return conn.Call(ctx, "Page.navigate", map[string]any{"url": u}, nil)
	case "back", "forward":
		return conn.Eval(ctx, "history."+in.Kind+"()", nil)
	case "reload":
		return conn.Call(ctx, "Page.reload", nil, nil)
	}
	return fmt.Errorf("unknown input %q", in.Kind)
}

// handle serves /api/browser/...
func (b *Browsers) handle(w http.ResponseWriter, r *http.Request, p func(int) string, cors map[string]string, send func(int, any)) error {
	ctx := r.Context()
	fail := func(err error) error {
		send(502, map[string]string{"error": err.Error()})
		return nil
	}
	id := p(3)
	switch {
	case p(2) == "tabs" && id == "" && r.Method == http.MethodGet:
		tabs, err := b.tabs(ctx)
		if err != nil {
			return fail(err)
		}
		send(200, tabs)
	case p(2) == "tabs" && id == "" && r.Method == http.MethodPost:
		var body struct{ URL string }
		json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&body)
		u := withScheme(body.URL)
		t, err := b.Chrome.Open(ctx, u)
		if err != nil {
			return fail(err)
		}
		b.Hold(t.ID, "hanz", "")
		b.mu.Lock()
		b.opened[t.ID] = true
		b.saveOpened()
		b.mu.Unlock()
		t.WS = ""
		send(200, browserTab{Tab: t, Yours: true})
	case p(2) == "neko" && r.Method == http.MethodGet:
		// Neko is published on the same tailnet host at :8443; the board logs in with this.
		pw := ""
		if raw, err := os.ReadFile(os.Getenv("NEOPOKE_NEKO_ENV")); err == nil {
			for _, line := range strings.Split(string(raw), "\n") {
				if v, ok := strings.CutPrefix(line, "NEKO_USER_PASSWORD="); ok {
					pw = strings.TrimSpace(v)
				}
			}
		}
		if pw == "" {
			send(404, map[string]string{"error": "Neko isn't set up"})
			return nil
		}
		send(200, map[string]any{"port": 8443, "user": "hanz", "password": pw})
	case p(2) == "tabs" && p(4) == "activate" && r.Method == http.MethodPost:
		if err := b.Chrome.Activate(ctx, id); err != nil {
			return fail(err)
		}
		b.Hold(id, "hanz", "")
		send(200, map[string]bool{"ok": true})
	case p(2) == "tabs" && p(4) == "close" && r.Method == http.MethodPost:
		if err := b.Chrome.Close(ctx, id); err != nil {
			return fail(err)
		}
		send(200, map[string]bool{"ok": true})
	case p(2) == "tabs" && p(4) == "release" && r.Method == http.MethodPost:
		b.Release(id, "hanz")
		send(200, map[string]bool{"ok": true})
	case p(2) == "tabs" && p(4) == "input" && r.Method == http.MethodPost:
		var in Input
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&in); err != nil {
			send(400, map[string]string{"error": "bad input"})
			return nil
		}
		if err := b.input(ctx, id, in); err != nil {
			return fail(err)
		}
		send(200, map[string]bool{"ok": true})
	case p(2) == "tabs" && p(4) == "ws" && r.Method == http.MethodGet:
		return b.serveLive(w, r, id)
	case p(2) == "tabs" && p(4) == "live" && r.Method == http.MethodGet:
		ch, leave, err := b.watch(ctx, id)
		if err != nil {
			return fail(err)
		}
		defer leave()
		fl, ok := w.(http.Flusher)
		if !ok {
			return fmt.Errorf("streaming unsupported")
		}
		for k, v := range cors {
			w.Header().Set(k, v)
		}
		w.Header().Set("content-type", "text/event-stream")
		w.Header().Set("cache-control", "no-cache")
		w.Header().Set("x-accel-buffering", "no")
		w.WriteHeader(200)
		fl.Flush()
		ping := time.NewTicker(15 * time.Second)
		defer ping.Stop()
		for {
			select {
			case <-ctx.Done():
				return nil
			case msg := <-ch:
				if _, err := fmt.Fprintf(w, "data: %s\n\n", msg); err != nil {
					return nil
				}
				fl.Flush()
				if strings.Contains(string(msg[:min(len(msg), 20)]), `"gone"`) {
					return nil
				}
			case <-ping.C:
				fmt.Fprint(w, ": ping\n\n")
				fl.Flush()
			}
		}
	default:
		send(404, map[string]string{"error": "not found"})
	}
	return nil
}

var schemeRe = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9+.-]*:[^0-9]`)

// withScheme makes "example.com" a URL; blank is about:blank.
func withScheme(u string) string {
	u = strings.TrimSpace(u)
	switch {
	case u == "":
		return "about:blank"
	case schemeRe.MatchString(u) && !strings.Contains(strings.SplitN(u, "/", 2)[0], "."):
		return u
	}
	return "https://" + u
}

// still is a screenshot of the tab's viewport as a frame.
func still(ctx context.Context, conn *cdp.Conn) (frameMsg, error) {
	var m struct {
		CSS struct {
			W float64 `json:"clientWidth"`
			H float64 `json:"clientHeight"`
		} `json:"cssVisualViewport"`
	}
	if err := conn.Call(ctx, "Page.getLayoutMetrics", nil, &m); err != nil {
		return frameMsg{}, err
	}
	var shot struct {
		Data string `json:"data"`
	}
	if err := conn.Call(ctx, "Page.captureScreenshot", map[string]any{"format": "jpeg", "quality": 70}, &shot); err != nil {
		return frameMsg{}, err
	}
	return frameMsg{Type: "frame", Data: shot.Data, W: m.CSS.W, H: m.CSS.H}, nil
}
