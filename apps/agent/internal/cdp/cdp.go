// Package cdp is a small Chrome DevTools Protocol client: the tab list over HTTP, and
// one WebSocket per tab for commands and events. It drives the box's headless Chrome
// (the one the browser sidecar uses) so Hanz can watch and take over a tab.
package cdp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
)

// Browser is Chrome's debugging endpoint, e.g. http://127.0.0.1:9222.
type Browser struct {
	Base string
	HTTP *http.Client
}

func New(base string) *Browser {
	return &Browser{Base: strings.TrimRight(base, "/"), HTTP: &http.Client{Timeout: 10 * time.Second}}
}

// Tab is one page target.
type Tab struct {
	ID    string `json:"id"`
	URL   string `json:"url"`
	Title string `json:"title"`
	WS    string `json:"webSocketDebuggerUrl,omitempty"`
	Type  string `json:"type"`
}

func (b *Browser) get(ctx context.Context, method, path string, out any) error {
	req, err := http.NewRequestWithContext(ctx, method, b.Base+path, nil)
	if err != nil {
		return err
	}
	res, err := b.HTTP.Do(req)
	if err != nil {
		return fmt.Errorf("chrome isn't reachable: %w", err)
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	if res.StatusCode >= 300 {
		return fmt.Errorf("chrome %s %s: %d %s", method, path, res.StatusCode, strings.TrimSpace(string(body)))
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(body, out)
}

// Tabs are the open pages, without Chrome's own UI targets.
func (b *Browser) Tabs(ctx context.Context) ([]Tab, error) {
	var all []Tab
	if err := b.get(ctx, http.MethodGet, "/json/list", &all); err != nil {
		return nil, err
	}
	out := []Tab{}
	for _, t := range all {
		if t.Type == "page" && !strings.HasPrefix(t.URL, "chrome://") && !strings.HasPrefix(t.URL, "chrome-untrusted://") {
			out = append(out, t)
		}
	}
	return out, nil
}

// Tab is one tab by ID.
func (b *Browser) Tab(ctx context.Context, id string) (Tab, error) {
	tabs, err := b.Tabs(ctx)
	if err != nil {
		return Tab{}, err
	}
	for _, t := range tabs {
		if t.ID == id {
			return t, nil
		}
	}
	return Tab{}, ErrNoTab
}

var ErrNoTab = errors.New("no such tab")

// Open opens a tab and starts loading u in it.
func (b *Browser) Open(ctx context.Context, u string) (Tab, error) {
	var t Tab
	if err := b.get(ctx, http.MethodPut, "/json/new?about:blank", &t); err != nil {
		return t, err
	}
	if u == "" || u == "about:blank" {
		return t, nil
	}
	c, err := b.Attach(ctx, t.ID)
	if err != nil {
		return t, err
	}
	defer c.Close()
	if err := c.Call(ctx, "Page.navigate", map[string]any{"url": u}, nil); err != nil {
		return t, err
	}
	t.URL = u
	return t, nil
}

// OpenBehind opens a tab loading u without bringing it to the front, so the tab
// someone is watching stays in view.
func (b *Browser) OpenBehind(ctx context.Context, u string) (Tab, error) {
	var v struct {
		WS string `json:"webSocketDebuggerUrl"`
	}
	if err := b.get(ctx, http.MethodGet, "/json/version", &v); err != nil {
		return Tab{}, err
	}
	c, err := dial(ctx, v.WS)
	if err != nil {
		return Tab{}, err
	}
	defer c.Close()
	var res struct {
		TargetID string `json:"targetId"`
	}
	if err := c.Call(ctx, "Target.createTarget", map[string]any{"url": u, "background": true}, &res); err != nil {
		return Tab{}, err
	}
	return Tab{ID: res.TargetID, URL: u}, nil
}

// Activate brings a tab to the front of its window.
func (b *Browser) Activate(ctx context.Context, id string) error {
	return b.get(ctx, http.MethodGet, "/json/activate/"+url.PathEscape(id), nil)
}

// Close closes a tab.
func (b *Browser) Close(ctx context.Context, id string) error {
	return b.get(ctx, http.MethodGet, "/json/close/"+url.PathEscape(id), nil)
}

// Conn is a WebSocket session with one tab.
type Conn struct {
	ws     *websocket.Conn
	next   atomic.Int64
	mu     sync.Mutex
	wait   map[int64]chan reply
	events chan Event
	done   chan struct{}
	err    error
}

type reply struct {
	Result json.RawMessage
	Err    error
}

// Event is a CDP event.
type Event struct {
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}

// Attach opens a session with a tab.
func (b *Browser) Attach(ctx context.Context, id string) (*Conn, error) {
	t, err := b.Tab(ctx, id)
	if err != nil {
		return nil, err
	}
	if t.WS == "" {
		return nil, fmt.Errorf("tab %s has another debugger attached", id)
	}
	return dial(ctx, t.WS)
}

func dial(ctx context.Context, u string) (*Conn, error) {
	ws, _, err := websocket.Dial(ctx, u, nil)
	if err != nil {
		return nil, err
	}
	ws.SetReadLimit(32 << 20)
	c := &Conn{ws: ws, wait: map[int64]chan reply{}, events: make(chan Event, 64), done: make(chan struct{})}
	go c.read()
	return c, nil
}

func (c *Conn) read() {
	defer close(c.done)
	defer close(c.events)
	for {
		_, data, err := c.ws.Read(context.Background())
		if err != nil {
			c.mu.Lock()
			c.err = err
			for id, ch := range c.wait {
				ch <- reply{Err: err}
				delete(c.wait, id)
			}
			c.mu.Unlock()
			return
		}
		var m struct {
			ID     int64           `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
			Result json.RawMessage `json:"result"`
			Error  *struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal(data, &m) != nil {
			continue
		}
		if m.ID != 0 {
			c.mu.Lock()
			ch := c.wait[m.ID]
			delete(c.wait, m.ID)
			c.mu.Unlock()
			if ch != nil {
				r := reply{Result: m.Result}
				if m.Error != nil {
					r.Err = errors.New(m.Error.Message)
				}
				ch <- r
			}
			continue
		}
		select {
		case c.events <- Event{Method: m.Method, Params: m.Params}:
		default:
			// A slow reader loses old events (screencast frames) rather than stalling commands.
		}
	}
}

// Events are the tab's events until the connection closes.
func (c *Conn) Events() <-chan Event { return c.events }

// Done closes when the connection ends.
func (c *Conn) Done() <-chan struct{} { return c.done }

// Call sends a command and waits for its result.
func (c *Conn) Call(ctx context.Context, method string, params any, out any) error {
	id := c.next.Add(1)
	ch := make(chan reply, 1)
	c.mu.Lock()
	if c.err != nil {
		c.mu.Unlock()
		return c.err
	}
	c.wait[id] = ch
	c.mu.Unlock()
	msg, _ := json.Marshal(map[string]any{"id": id, "method": method, "params": params})
	if err := c.ws.Write(ctx, websocket.MessageText, msg); err != nil {
		c.mu.Lock()
		delete(c.wait, id)
		c.mu.Unlock()
		return err
	}
	select {
	case r := <-ch:
		if r.Err != nil {
			return fmt.Errorf("%s: %w", method, r.Err)
		}
		if out != nil && len(r.Result) > 0 {
			return json.Unmarshal(r.Result, out)
		}
		return nil
	case <-ctx.Done():
		c.mu.Lock()
		delete(c.wait, id)
		c.mu.Unlock()
		return ctx.Err()
	}
}

// Eval runs JavaScript in the page and decodes its (awaited) value into out.
func (c *Conn) Eval(ctx context.Context, js string, out any) error {
	var r struct {
		Result struct {
			Value json.RawMessage `json:"value"`
		} `json:"result"`
		Exception *struct {
			Text      string `json:"text"`
			Exception struct {
				Description string `json:"description"`
			} `json:"exception"`
		} `json:"exceptionDetails"`
	}
	if err := c.Call(ctx, "Runtime.evaluate", map[string]any{"expression": js, "awaitPromise": true, "returnByValue": true}, &r); err != nil {
		return err
	}
	if r.Exception != nil {
		msg := r.Exception.Exception.Description
		if msg == "" {
			msg = r.Exception.Text
		}
		return fmt.Errorf("page script: %s", msg)
	}
	if out != nil && len(r.Result.Value) > 0 {
		return json.Unmarshal(r.Result.Value, out)
	}
	return nil
}

func (c *Conn) Close() error { return c.ws.Close(websocket.StatusNormalClosure, "") }
