package daemon

// /api/stream: one long response that pushes what changed, so the board and the app
// stop polling every card. A single poller reads tasks, the last output line of each
// running agent and the vault's newest change once a second while anyone is
// listening, and sends only the differences. Events are server-sent-event frames;
// the apps read them with fetch, since EventSource can't send the bearer token.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/hanzpo/neopoke/apps/agent/internal/tasks"
)

type streamHub struct {
	bd       *Board
	ctx      context.Context
	mu       sync.Mutex
	subs     map[chan []byte]struct{}
	live     bool
	poke     chan struct{}
	tasks    map[int64]string
	lines    map[int64]string
	vault    string
	todos    string
	projects string
}

func (bd *Board) hub() *streamHub {
	bd.hubOnce.Do(func() {
		ctx := bd.deps.Ctx
		if ctx == nil {
			ctx = context.Background()
		}
		bd.streams = &streamHub{bd: bd, ctx: ctx, subs: map[chan []byte]struct{}{}, poke: make(chan struct{}, 1)}
	})
	return bd.streams
}

// nudge asks the poller to look now instead of at its next tick.
func (h *streamHub) nudge() {
	select {
	case h.poke <- struct{}{}:
	default:
	}
}

func (h *streamHub) serve(w http.ResponseWriter, r *http.Request, cors map[string]string) {
	fl, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", 500)
		return
	}
	for k, v := range cors {
		w.Header().Set(k, v)
	}
	w.Header().Set("content-type", "text/event-stream")
	w.Header().Set("cache-control", "no-cache")
	w.Header().Set("x-accel-buffering", "no")
	w.WriteHeader(200)
	ch := make(chan []byte, 64)
	h.mu.Lock()
	h.subs[ch] = struct{}{}
	start := !h.live
	h.live = true
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		delete(h.subs, ch)
		h.mu.Unlock()
	}()
	if start {
		go h.run()
	}
	write := func(b []byte) bool {
		if _, err := fmt.Fprintf(w, "data: %s\n\n", b); err != nil {
			return false
		}
		fl.Flush()
		return true
	}
	write([]byte(`{"type":"hello"}`))
	ping := time.NewTicker(15 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-h.ctx.Done():
			return
		case <-r.Context().Done():
			return
		case b := <-ch:
			if !write(b) {
				return
			}
		case <-ping.C:
			if !write([]byte(`{"type":"ping"}`)) {
				return
			}
		}
	}
}

// keepGoing is false once nobody listens; the poller then stops and the next
// listener starts a new one.
func (h *streamHub) keepGoing() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.subs) == 0 {
		h.live = false
	}
	return h.live
}

func (h *streamHub) broadcast(v any) {
	b, err := json.Marshal(v)
	if err != nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for ch := range h.subs {
		select {
		case ch <- b:
		default:
		}
	}
}

// run polls while anyone listens. It starts from what it last saw, so a page that
// reconnects gets everything again from its own initial fetch, not from here.
func (h *streamHub) run() {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	defer func() {
		h.mu.Lock()
		h.live = false
		h.mu.Unlock()
	}()
	n := 0
	for h.keepGoing() {
		if h.ctx.Err() != nil {
			return
		}
		h.scan(n%5 == 0)
		n++
		select {
		case <-h.ctx.Done():
			return
		case <-tick.C:
		case <-h.poke:
		}
	}
}

func (h *streamHub) scan(withLines bool) {
	d := h.bd.deps
	if h.tasks == nil {
		h.tasks, h.lines = map[int64]string{}, map[int64]string{}
	}
	recent := d.Store.Recent(150)
	seen := make(map[int64]struct{}, len(recent))
	var changed []map[string]any
	var running []*tasks.Task
	for _, t := range recent {
		seen[t.ID] = struct{}{}
		m := boardTask(t, nil)
		b, _ := json.Marshal(m)
		if h.tasks[t.ID] != string(b) {
			h.tasks[t.ID] = string(b)
			changed = append(changed, m)
		}
		if t.Kind == tasks.Durable && (t.Status == tasks.Running || t.Status == tasks.Blocked) && t.Window != nil {
			running = append(running, t)
		}
	}
	for id := range h.tasks {
		if _, ok := seen[id]; !ok {
			delete(h.tasks, id)
		}
	}
	for id := range h.lines {
		if _, ok := seen[id]; !ok {
			delete(h.lines, id)
		}
	}
	if len(changed) > 0 {
		h.broadcast(map[string]any{"type": "tasks", "tasks": changed})
	}
	if withLines && d.Durable != nil {
		for _, t := range running {
			screen, err := d.Durable.Capture(t.ID, 0, 40)
			if err != nil {
				continue
			}
			line := lastLine(screen)
			if h.lines[t.ID] != line {
				h.lines[t.ID] = line
				h.broadcast(map[string]any{"type": "line", "id": t.ID, "line": line})
			}
		}
	}
	if d.Vault != nil {
		newest, count := d.Vault.Stamp()
		stamp := fmt.Sprint(newest, ":", count)
		if h.vault != "" && h.vault != stamp {
			h.broadcast(map[string]any{"type": "notes"})
		}
		h.vault = stamp
		if f, err := d.Vault.Read("to do.md"); err == nil {
			if h.todos != "" && h.todos != f.Version {
				h.broadcast(map[string]any{"type": "todos", "version": f.Version})
			}
			h.todos = f.Version
		}
	}
	if d.Projects != nil {
		stamp := d.Projects.Store.Stamp()
		if h.projects != "" && h.projects != stamp {
			h.broadcast(map[string]any{"type": "projects"})
		}
		h.projects = stamp
	}
}

// lastLine is the last line of a screen with words in it, without box-drawing chrome.
func lastLine(screen string) string {
	lines := strings.Split(screen, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		l := strings.TrimSpace(strings.Trim(lines[i], "│╭╮╰╯─━┃ \t"))
		if l == "" || strings.HasPrefix(l, ">") || strings.Contains(l, "? for shortcuts") || strings.Contains(l, "bypass permissions") {
			continue
		}
		if len([]rune(l)) > 160 {
			l = string([]rune(l)[:159]) + "…"
		}
		return l
	}
	return ""
}
