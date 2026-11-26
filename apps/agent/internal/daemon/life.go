package daemon

// The board's life-manager API: notes and the to-do list in Hanz's nsync vault,
// starting an agent from a todo, the agents canvas layout, and the Today page.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/hanzpo/neopoke/apps/agent/internal/owner"
	"github.com/hanzpo/neopoke/apps/agent/internal/tasks"
	"github.com/hanzpo/neopoke/apps/agent/internal/vault"
)

// Canvas keeps where Hanz put each card on the agents canvas, and his groups.
type Canvas struct{ db *sql.DB }

// NewCanvas makes the canvas table if needed.
func NewCanvas(db *sql.DB) (*Canvas, error) {
	_, err := db.Exec(`create table if not exists canvas (id integer primary key check (id = 1), data text not null)`)
	if err != nil {
		return nil, err
	}
	return &Canvas{db: db}, nil
}

// Layout is the canvas: card positions by task id, and named group frames.
type Layout struct {
	Cards  map[string]Point `json:"cards"`
	Groups []Group          `json:"groups"`
}

// Point is a card's top-left corner.
type Point struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}

// Group is a named frame on the canvas.
type Group struct {
	ID   string  `json:"id"`
	Name string  `json:"name"`
	X    float64 `json:"x"`
	Y    float64 `json:"y"`
	W    float64 `json:"w"`
	H    float64 `json:"h"`
}

// Get is the saved layout, empty when none.
func (c *Canvas) Get() Layout {
	l := Layout{Cards: map[string]Point{}, Groups: []Group{}}
	var raw string
	if c.db.QueryRow("select data from canvas where id = 1").Scan(&raw) == nil {
		json.Unmarshal([]byte(raw), &l)
	}
	if l.Cards == nil {
		l.Cards = map[string]Point{}
	}
	if l.Groups == nil {
		l.Groups = []Group{}
	}
	return l
}

// Set replaces the layout.
func (c *Canvas) Set(l Layout) error {
	if len(l.Cards) > 2000 || len(l.Groups) > 200 {
		return errors.New("layout too large")
	}
	b, err := json.Marshal(l)
	if err != nil {
		return err
	}
	_, err = c.db.Exec("insert into canvas (id, data) values (1, ?) on conflict(id) do update set data = excluded.data", string(b))
	return err
}

// handleLife serves /api/notes, /api/todos, /api/canvas, /api/today and /api/stream;
// false when the path is none of those.
func (bd *Board) handleLife(w http.ResponseWriter, r *http.Request, p func(int) string, cors map[string]string, send func(int, any)) (bool, error) {
	d := bd.deps
	ctx := r.Context()
	switch p(1) {
	case "stream":
		bd.hub().serve(w, r, cors)
		return true, nil
	case "canvas":
		if d.Canvas == nil {
			send(404, map[string]string{"error": "no canvas"})
			return true, nil
		}
		if r.Method == http.MethodPost {
			var l Layout
			if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&l); err != nil {
				send(400, map[string]string{"error": "layout must be JSON"})
				return true, nil
			}
			if err := d.Canvas.Set(l); err != nil {
				send(400, map[string]string{"error": err.Error()})
				return true, nil
			}
		}
		send(200, d.Canvas.Get())
		return true, nil
	case "today":
		send(200, bd.today(ctx))
		return true, nil
	case "inbox":
		if r.Method != http.MethodPost || p(2) != "archive" || d.Today == nil {
			send(404, map[string]string{"error": "not found"})
			return true, nil
		}
		b, err := bd.body(r)
		if err != nil {
			return true, err
		}
		inGmail, err := d.Today.Archive(ctx, str(b["id"]))
		if errors.Is(err, sql.ErrNoRows) {
			send(404, map[string]string{"error": "no such mail"})
			return true, nil
		}
		if err != nil {
			send(502, map[string]any{"error": err.Error(), "dismissed": true})
			return true, nil
		}
		send(200, map[string]bool{"dismissed": true, "archived": inGmail})
		return true, nil
	case "notes", "todos":
	default:
		return false, nil
	}
	va := vaultAPI{vault: d.Vault, store: d.Store, create: bd.createTask, changed: bd.hub().nudge}
	return true, va.serve(r, p(1), p(2), send)
}

// vaultAPI is the notes and to-do routes, shared by the board and neo's loopback API.
// create starts a task from a request body; changed tells listeners the vault moved.
type vaultAPI struct {
	vault   *vault.Vault
	store   *tasks.Store
	create  func(ctx context.Context, b map[string]any) (int, map[string]any, error)
	changed func()
}

// serve answers /notes/<action> and /todos/<action>.
func (va vaultAPI) serve(r *http.Request, kind, action string, send func(int, any)) error {
	ctx := r.Context()
	if va.vault == nil {
		send(503, map[string]string{"error": "the notes vault isn't set up on the box"})
		return nil
	}
	v := va.vault
	q := r.URL.Query()
	body := func() (map[string]any, error) { return readBody(r, 8<<20) }
	fail := func(err error) error {
		switch {
		case errors.Is(err, vault.ErrBadPath):
			send(400, map[string]string{"error": err.Error()})
		case errors.Is(err, vault.ErrNotFound):
			send(404, map[string]string{"error": err.Error()})
		default:
			send(500, map[string]string{"error": err.Error()})
		}
		return nil
	}
	if kind == "notes" {
		switch {
		case r.Method == http.MethodGet && action == "":
			list, err := v.List()
			if err != nil {
				return fail(err)
			}
			send(200, list)
		case r.Method == http.MethodGet && action == "file":
			f, err := v.Read(q.Get("path"))
			if err != nil {
				return fail(err)
			}
			send(200, f)
		case r.Method == http.MethodGet && action == "search":
			send(200, nonNilHits(v.Search(q.Get("q"), intParam(r, "limit", 50))))
		case r.Method == http.MethodGet && action == "backlinks":
			send(200, nonNilHits(v.Backlinks(q.Get("path"))))
		case r.Method == http.MethodPost && action == "file":
			b, err := body()
			if err != nil {
				return err
			}
			saved, err := v.Save(ctx, str(b["path"]), optStr(b, "base"), optStr(b, "version"), str(b["text"]))
			if err != nil {
				if strings.Contains(err.Error(), "already exists") {
					send(409, map[string]string{"error": err.Error()})
					return nil
				}
				return fail(err)
			}
			va.changed()
			send(200, saved)
		case r.Method == http.MethodPost && action == "move":
			b, err := body()
			if err != nil {
				return err
			}
			if err := v.Move(ctx, str(b["from"]), str(b["to"])); err != nil {
				return fail(err)
			}
			va.changed()
			send(200, map[string]string{"path": str(b["to"])})
		case r.Method == http.MethodPost && action == "delete":
			b, err := body()
			if err != nil {
				return err
			}
			if err := v.Delete(str(b["path"])); err != nil {
				return fail(err)
			}
			va.changed()
			send(200, map[string]bool{"ok": true})
		default:
			send(404, map[string]string{"error": "not found"})
		}
		return nil
	}

	switch {
	case r.Method == http.MethodGet && action == "":
		list, version, err := v.Todos(ctx)
		if err != nil {
			return fail(err)
		}
		send(200, map[string]any{"path": vault.TodoFile, "version": version, "items": va.withTasks(list), "headings": v.Headings()})
	case r.Method == http.MethodPost && action == "":
		b, err := body()
		if err != nil {
			return err
		}
		t, err := v.AddTodo(ctx, str(b["text"]), optStr(b, "under"), strMap(b["fields"]), false)
		if err != nil {
			send(400, map[string]string{"error": err.Error()})
			return nil
		}
		va.changed()
		send(201, va.withTask(*t))
	case r.Method == http.MethodPost && action == "edit":
		b, err := body()
		if err != nil {
			return err
		}
		var e vault.Edit
		raw, _ := json.Marshal(b)
		json.Unmarshal(raw, &e)
		t, err := v.EditTodo(ctx, str(b["target"]), e)
		if err != nil {
			send(400, map[string]string{"error": err.Error()})
			return nil
		}
		va.changed()
		if t == nil {
			send(200, map[string]bool{"ok": true})
			return nil
		}
		send(200, va.withTask(*t))
	case r.Method == http.MethodPost && action == "move":
		b, err := body()
		if err != nil {
			return err
		}
		if err := v.MoveTodo(ctx, str(b["target"]), optStr(b, "list"), optStr(b, "before"), optStr(b, "version")); err != nil {
			return listFail(err, send)
		}
		va.changed()
		send(200, map[string]bool{"ok": true})
	case r.Method == http.MethodPost && action == "lists":
		b, err := body()
		if err != nil {
			return err
		}
		name := str(b["name"])
		switch str(b["op"]) {
		case "add":
			err = v.AddList(ctx, name, optStr(b, "before"))
		case "rename":
			err = v.RenameList(ctx, name, str(b["to"]))
		case "delete":
			err = v.DeleteList(ctx, name)
		case "move":
			err = v.MoveList(ctx, name, optStr(b, "before"))
		default:
			send(400, map[string]string{"error": "op must be add, rename, delete or move"})
			return nil
		}
		if err != nil {
			return listFail(err, send)
		}
		va.changed()
		send(200, map[string]any{"headings": v.Headings()})
	case r.Method == http.MethodPost && action == "run":
		b, err := body()
		if err != nil {
			return err
		}
		status, out, err := va.runTodo(ctx, str(b["target"]), b)
		if err != nil {
			return err
		}
		send(status, out)
	default:
		send(404, map[string]string{"error": "not found"})
	}
	return nil
}

// runTodo starts an agent on a todo: the line is the goal, the lines around it the
// context, and the todo gets a block id and an agent:: field pointing at the task.
func (va vaultAPI) runTodo(ctx context.Context, target string, b map[string]any) (int, map[string]any, error) {
	v := va.vault
	list, _, err := v.Todos(ctx)
	if err != nil {
		return 0, nil, err
	}
	t := vault.Find(list, target)
	if t == nil {
		return 404, map[string]any{"error": "that todo is gone"}, nil
	}
	if id := t.Fields["agent"]; id != "" {
		if n, err := strconv.ParseInt(strings.TrimPrefix(id, "#"), 10, 64); err == nil {
			if old := va.store.Get(n); old != nil && !finished(old.Status) {
				return 409, map[string]any{"error": fmt.Sprintf("task #%d is already working on it", n)}, nil
			}
		}
	}
	linked, err := v.EditTodo(ctx, t.Target(), vault.Edit{EnsureID: true})
	if err != nil {
		return 0, nil, err
	}
	req := map[string]any{}
	for _, k := range []string{"kind", "host", "cwd", "agent"} {
		if b[k] != nil {
			req[k] = b[k]
		}
	}
	req["goal"] = linked.Text
	extra := strings.TrimSpace(optStr(b, "note"))
	req["context"] = strings.TrimSpace(v.Context(*linked) + "\n" + extra)
	status, out, err := va.create(ctx, req)
	if err != nil || status != 201 {
		return status, out, err
	}
	id := fmt.Sprint(out["id"])
	done, err := v.EditTodo(ctx, linked.Target(), vault.Edit{Fields: map[string]string{"agent": id}})
	if err != nil {
		return 0, nil, err
	}
	va.changed()
	return 201, map[string]any{"task": out, "todo": va.withTask(*done)}, nil
}

func listFail(err error, send func(int, any)) error {
	switch {
	case errors.Is(err, vault.ErrStale):
		send(409, map[string]string{"error": err.Error()})
	case errors.Is(err, vault.ErrNoList), errors.Is(err, vault.ErrNotFound):
		send(404, map[string]string{"error": err.Error()})
	default:
		send(400, map[string]string{"error": err.Error()})
	}
	return nil
}

func finished(status string) bool {
	return status == tasks.Done || status == tasks.Failed || status == tasks.Stopped
}

// withTask is a todo with the task its agent:: field points at, when there is one.
func (va vaultAPI) withTask(t vault.Todo) map[string]any {
	raw, _ := json.Marshal(t)
	m := map[string]any{}
	json.Unmarshal(raw, &m)
	if id := t.Fields["agent"]; id != "" {
		if n, err := strconv.ParseInt(strings.TrimPrefix(id, "#"), 10, 64); err == nil {
			if task := va.store.Get(n); task != nil {
				m["task"] = map[string]any{"id": task.ID, "status": task.Status, "kind": task.Kind, "title": task.Title, "progress": task.Progress}
			}
		}
	}
	return m
}

func (va vaultAPI) withTasks(list []vault.Todo) []map[string]any {
	out := make([]map[string]any, 0, len(list))
	for _, t := range list {
		out = append(out, va.withTask(t))
	}
	return out
}

func nonNilHits(h []vault.Hit) []vault.Hit {
	if h == nil {
		return []vault.Hit{}
	}
	return h
}

func strMap(v any) map[string]string {
	m, ok := v.(map[string]any)
	if !ok {
		return nil
	}
	out := map[string]string{}
	for k, x := range m {
		out[k] = fmt.Sprint(x)
	}
	return out
}

// TodayDeps are what the Today page reads besides tasks and todos.
type TodayDeps interface {
	Deadlines(ctx context.Context, until time.Time) []map[string]any
	Events(ctx context.Context, from, to time.Time) ([]map[string]any, error)
	Inbox(ctx context.Context, since time.Time) []map[string]any
	// Archive takes a mail off Today; true when it also left the Gmail inbox.
	Archive(ctx context.Context, id string) (bool, error)
	// CanArchive is whether Gmail lets neo archive yet.
	CanArchive() bool
}

// today is the Today page: what's due, what's on the calendar, what's waiting on Hanz.
func (bd *Board) today(ctx context.Context) map[string]any {
	d := bd.deps
	now := time.Now()
	out := map[string]any{"deadlines": []any{}, "events": []any{}, "inbox": []any{}, "todos": []any{}, "waiting": []any{}}
	if d.Today != nil {
		out["deadlines"] = nonNilMaps(d.Today.Deadlines(ctx, now.Add(14*24*time.Hour)))
		if ev, err := d.Today.Events(ctx, now.Add(-2*time.Hour), now.Add(48*time.Hour)); err == nil {
			out["events"] = nonNilMaps(ev)
		} else {
			out["events_error"] = err.Error()
		}
		out["inbox"] = nonNilMaps(d.Today.Inbox(ctx, now.Add(-36*time.Hour)))
		out["can_archive"] = d.Today.CanArchive()
	}
	if d.Settings != nil {
		out["name"] = d.Settings.String("profile.name")
	}
	if out["name"] == nil || out["name"] == "" {
		out["name"] = owner.Name()
	}
	if d.Vault != nil {
		if list, _, err := d.Vault.Todos(ctx); err == nil {
			soon := now.Add(72 * time.Hour).Format("2006-01-02")
			var picked []vault.Todo
			for _, t := range list {
				if t.Done {
					continue
				}
				due := t.Fields["due"]
				first := len(t.Heading) > 0 && strings.EqualFold(t.Heading[len(t.Heading)-1], firstHeading(d.Vault))
				if (due != "" && due <= soon) || first {
					picked = append(picked, t)
				}
			}
			out["todos"] = vaultAPI{vault: d.Vault, store: d.Store}.withTasks(picked)
		}
	}
	var waiting []map[string]any
	for _, t := range d.Store.Recent(150) {
		if t.Status == tasks.Blocked || t.Status == tasks.Awaiting {
			waiting = append(waiting, boardTask(t, nil))
		}
	}
	out["waiting"] = nonNilMaps(waiting)
	return out
}

func firstHeading(v *vault.Vault) string {
	h := v.Headings()
	if len(h) == 0 {
		return ""
	}
	return h[0]
}

func nonNilMaps(m []map[string]any) []map[string]any {
	if m == nil {
		return []map[string]any{}
	}
	return m
}
