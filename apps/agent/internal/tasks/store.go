// Package tasks holds the task queue (one row per background job), the ephemeral
// worker runner and the durable Claude Code controller.
package tasks

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/hanzpo/neopoke/apps/agent/internal/db"
)

// Statuses. awaiting: a durable task whose Claude finished its turn; the window
// waits for more instructions until Hanz marks it done.
const (
	Queued   = "queued"
	Running  = "running"
	Blocked  = "blocked"
	Awaiting = "awaiting"
	Done     = "done"
	Failed   = "failed"
	Stopped  = "stopped"
)

// Kinds. ephemeral: a headless pi worker on a cheap model. durable: a coding agent in tmux.
const (
	Ephemeral = "ephemeral"
	Durable   = "durable"
)

// Task is one row of the tasks table. JSON field names are the column names; the
// board and the apps read them as is, nulls included.
type Task struct {
	ID         int64   `json:"id"`
	RoomID     string  `json:"room_id"`
	Goal       string  `json:"goal"`
	Context    *string `json:"context"`
	Status     string  `json:"status"`
	CreatedAt  *string `json:"created_at"`
	StartedAt  *string `json:"started_at"`
	FinishedAt *string `json:"finished_at"`
	Result     *string `json:"result"`
	Error      *string `json:"error"`
	// Progress is the last progress line, for status queries.
	Progress *string `json:"progress"`
	Kind     string  `json:"kind"`
	// Host is where a durable task's tmux window lives ("ec2" or "mac").
	Host *string `json:"host"`
	// Tmux is the tmux target of a durable task's window, e.g. "neo:task-42".
	Tmux *string `json:"tmux"`
	// Cwd is the working directory the agent runs in.
	Cwd *string `json:"cwd"`
	// AgentSession and Transcript come from the agent's SessionStart hook.
	AgentSession *string `json:"agent_session"`
	Transcript   *string `json:"transcript"`
	// HookToken is the per-task secret the task's hooks present to the API.
	HookToken *string `json:"hook_token"`
	// LastHookAt is when a hook last reported in.
	LastHookAt *string `json:"last_hook_at"`
	// Hidden is 1 when Hanz hid it from the board (finished tasks only).
	Hidden int `json:"hidden"`
	// Title is short, for cards: the agent's own for durable tasks, else from the cheap model.
	Title *string `json:"title"`
	// Summary is one short line under the title, for a prompt too long to show as it is.
	Summary *string `json:"summary"`
	// Terminal is "rex" for a Mac durable task Hanz chose to run in Rex (rex.go); null is tmux.
	Terminal *string `json:"terminal"`
	// PR is the pull request Claude opened for the task (pulls.go), stored as JSON.
	PR    *PR     `json:"pr"`
	Agent *string `json:"agent"`
}

// Str dereferences a nullable column ("" for null).
func Str(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// LogEntry is one line of a worker's transcript.
type LogEntry struct {
	TS   string `json:"ts"`
	Role string `json:"role"` // user | assistant
	Kind string `json:"kind"` // text | tool | result | thinking
	Text string `json:"text"`
}

// Event is one row of task_events.
type Event struct {
	ID     int64  `json:"id"`
	TaskID int64  `json:"task_id"`
	TS     string `json:"ts"`
	Kind   string `json:"kind"` // progress | tool | steer | status | message
	Text   string `json:"text"`
}

// CreateOptions are a task's kind, host, working directory, terminal and agent.
type CreateOptions struct {
	Kind string
	Host string
	Cwd  string
	// Terminal "rex" runs a Mac durable task in Rex; anything else is tmux.
	Terminal string
	Agent    string
}

const columns = "id, room_id, goal, context, status, created_at, started_at, finished_at, result, error, progress, kind, host, tmux, cwd, agent_session, transcript, hook_token, last_hook_at, hidden, title, summary, terminal, agent, pr"

var laterColumns = []struct{ name, def string }{
	{"kind", "text not null default 'ephemeral'"},
	{"host", "text"},
	{"tmux", "text"},
	{"cwd", "text"},
	{"agent_session", "text"},
	{"transcript", "text"},
	{"hook_token", "text"},
	{"last_hook_at", "text"},
	{"hidden", "integer not null default 0"},
	{"title", "text"},
	{"summary", "text"},
	{"terminal", "text"},
	{"pr", "text"},
	{"agent", "text"},
}

var active = []string{Queued, Running, Blocked, Awaiting}

// IsActive reports whether a task is still live.
func IsActive(t *Task) bool {
	for _, s := range active {
		if t.Status == s {
			return true
		}
	}
	return false
}

// Store is the tasks, task_events and task_log tables.
type Store struct{ db *sql.DB }

// NewStore creates the tables and adds any later columns in place.
func NewStore(d *sql.DB) (*Store, error) {
	err := db.RetryBusy(func() error {
		_, err := d.Exec(`
		create table if not exists tasks (
			id integer primary key autoincrement,
			room_id text not null,
			goal text not null,
			context text,
			status text not null default 'queued',
			created_at text not null default (strftime('%Y-%m-%dT%H:%M:%fZ','now')),
			started_at text,
			finished_at text,
			result text,
			error text,
			progress text
		);
		create table if not exists task_events (
			id integer primary key autoincrement,
			task_id integer not null references tasks(id),
			ts text not null default (strftime('%Y-%m-%dT%H:%M:%fZ','now')),
			kind text not null,
			text text not null
		);
		create index if not exists tasks_room_status on tasks(room_id, status);
		create table if not exists task_log (
			id integer primary key autoincrement,
			task_id integer not null references tasks(id),
			ts text not null default (strftime('%Y-%m-%dT%H:%M:%fZ','now')),
			role text not null,
			kind text not null,
			text text not null
		);
		create index if not exists task_log_task on task_log(task_id, id);`)
		return err
	})
	if err != nil {
		return nil, err
	}
	have := map[string]bool{}
	rows, err := d.Query("pragma table_info(tasks)")
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var cid, notnull, pk int
		var name, typ string
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &typ, &notnull, &dflt, &pk); err != nil {
			rows.Close()
			return nil, err
		}
		have[name] = true
	}
	rows.Close()
	if have["claude_session"] {
		if _, err := d.Exec("alter table tasks rename column claude_session to agent_session"); err != nil {
			return nil, err
		}
		have["agent_session"] = true
	}
	for _, c := range laterColumns {
		if !have[c.name] {
			if _, err := d.Exec(fmt.Sprintf("alter table tasks add column %s %s", c.name, c.def)); err != nil {
				return nil, err
			}
		}
	}
	return &Store{db: d}, nil
}

type scanner interface{ Scan(dest ...any) error }

func scanTask(r scanner) (*Task, error) {
	var t Task
	var pr sql.NullString
	err := r.Scan(&t.ID, &t.RoomID, &t.Goal, &t.Context, &t.Status, &t.CreatedAt, &t.StartedAt, &t.FinishedAt, &t.Result, &t.Error,
		&t.Progress, &t.Kind, &t.Host, &t.Tmux, &t.Cwd, &t.AgentSession, &t.Transcript, &t.HookToken, &t.LastHookAt, &t.Hidden, &t.Title, &t.Summary, &t.Terminal, &t.Agent, &pr)
	if err != nil {
		return nil, err
	}
	if pr.Valid && json.Unmarshal([]byte(pr.String), &t.PR) != nil {
		t.PR = nil
	}
	return &t, nil
}

func (s *Store) one(query string, args ...any) *Task {
	t, err := scanTask(s.db.QueryRow(query, args...))
	if err != nil {
		return nil
	}
	return t
}

func (s *Store) many(query string, args ...any) []*Task {
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return []*Task{}
	}
	defer rows.Close()
	out := []*Task{}
	for rows.Next() {
		if t, err := scanTask(rows); err == nil {
			out = append(out, t)
		}
	}
	return out
}

// Create queues a task. A durable task defaults to the ec2 host and DefaultAgent.
func (s *Store) Create(roomID, goal, context string, o CreateOptions) (*Task, error) {
	kind := o.Kind
	if kind == "" {
		kind = Ephemeral
	}
	var host, terminal, agent any
	if kind == Durable {
		if err := CheckAgent(o.Agent); err != nil {
			return nil, err
		}
		agent = o.Agent
		if o.Agent == "" {
			agent = DefaultAgent
		}
		host = o.Host
		if o.Host == "" {
			host = "ec2"
		}
		// Rex runs on the Mac only.
		if host == HostMac && o.Terminal == BackendRex {
			terminal = BackendRex
		}
	}
	t, err := scanTask(s.db.QueryRow("insert into tasks (room_id, goal, context, kind, host, cwd, terminal, agent) values (?, ?, ?, ?, ?, ?, ?, ?) returning "+columns,
		roomID, goal, db.NullString(context), kind, host, db.NullString(o.Cwd), terminal, agent))
	if err != nil {
		return nil, err
	}
	msg := "queued"
	if kind == Durable {
		msg = fmt.Sprintf("queued (durable, %s, %s)", Str(t.Host), Str(t.Agent))
		if Str(t.Terminal) == BackendRex {
			msg = fmt.Sprintf("queued (durable, %s, %s, rex)", Str(t.Host), Str(t.Agent))
		}
	}
	s.Event(t.ID, "status", msg)
	return t, nil
}

// DurableFields are the durable bookkeeping columns SetDurable may write. A nil
// field is left alone; a pointer to "" writes NULL.
type DurableFields struct {
	Tmux, AgentSession, Transcript, HookToken, LastHookAt, Cwd *string
}

// SetDurable writes tmux target, agent session, hook token, last hook time.
func (s *Store) SetDurable(id int64, f DurableFields) {
	var sets []string
	var args []any
	for _, c := range []struct {
		col string
		v   *string
	}{{"tmux", f.Tmux}, {"agent_session", f.AgentSession}, {"transcript", f.Transcript}, {"hook_token", f.HookToken}, {"last_hook_at", f.LastHookAt}, {"cwd", f.Cwd}} {
		if c.v != nil {
			sets = append(sets, c.col+" = ?")
			args = append(args, db.NullString(*c.v))
		}
	}
	if len(sets) == 0 {
		return
	}
	s.db.Exec("update tasks set "+strings.Join(sets, ", ")+" where id = ?", append(args, id)...)
}

// SetPR records a task's pull request.
func (s *Store) SetPR(id int64, pr PR) {
	b, _ := json.Marshal(pr)
	s.db.Exec("update tasks set pr = ? where id = ?", string(b), id)
}

// WithPRs are the newest tasks that have a pull request.
func (s *Store) WithPRs(limit int) []*Task {
	return s.many("select "+columns+" from tasks where pr is not null order by id desc limit ?", limit)
}

// Get returns a task, or nil.
func (s *Store) Get(id int64) *Task { return s.one("select "+columns+" from tasks where id = ?", id) }

// List is the newest 50 tasks, optionally of one room and only live ones.
func (s *Store) List(roomID string, activeOnly bool) []*Task {
	var where []string
	var args []any
	if roomID != "" {
		where = append(where, "room_id = ?")
		args = append(args, roomID)
	}
	if activeOnly {
		where = append(where, "status in ('queued','running','blocked','awaiting')")
	}
	q := "select " + columns + " from tasks "
	if len(where) > 0 {
		q += "where " + strings.Join(where, " and ")
	}
	return s.many(q+" order by id desc limit 50", args...)
}

// SetTitle sets a task's title (120 chars max). onlyIfEmpty keeps a title that
// arrived meanwhile (Claude's wins).
func (s *Store) SetTitle(id int64, title string, onlyIfEmpty bool) {
	q := "update tasks set title = ? where id = ?"
	if onlyIfEmpty {
		q += " and title is null"
	}
	s.db.Exec(q, SliceUTF16(title, 120), id)
}

// SetSummary sets a task's one-line summary (120 chars max).
func (s *Store) SetSummary(id int64, summary string) {
	s.db.Exec("update tasks set summary = ? where id = ? and summary is null", SliceUTF16(summary, 120), id)
}

// Unsummarized are recent tasks whose prompt is too long to show as a subtitle and
// that have no summary yet, newest first.
func (s *Store) Unsummarized(limit int) []*Task {
	return s.many("select "+columns+" from tasks where summary is null and length(goal) > ? order by id desc limit ?", SummaryOver, limit)
}

// Untitled are recent tasks still without a title, newest first.
func (s *Store) Untitled(limit int) []*Task {
	return s.many("select "+columns+" from tasks where title is null order by id desc limit ?", limit)
}

// SetHidden hides or shows a finished task on the board. Live tasks are never hidden.
func (s *Store) SetHidden(id int64, hidden bool) bool {
	h := 0
	if hidden {
		h = 1
	}
	r, err := s.db.Exec("update tasks set hidden = ? where id = ? and status in ('done','failed','stopped')", h, id)
	if err != nil {
		return false
	}
	n, _ := r.RowsAffected()
	return n > 0
}

// HideFinished hides every finished task (of one kind when kind != "").
func (s *Store) HideFinished(kind string) int {
	q := "update tasks set hidden = 1 where hidden = 0 and status in ('done','failed','stopped')"
	var args []any
	if kind != "" {
		q += " and kind = ?"
		args = append(args, kind)
	}
	r, err := s.db.Exec(q, args...)
	if err != nil {
		return 0
	}
	n, _ := r.RowsAffected()
	return int(n)
}

// Recent is newest first, every room and status: the board's view.
func (s *Store) Recent(limit int) []*Task {
	return s.many("select "+columns+" from tasks order by id desc limit ?", limit)
}

// NextQueued is the oldest queued task of a kind, or nil.
func (s *Store) NextQueued(kind string) *Task {
	if kind == "" {
		kind = Ephemeral
	}
	return s.one("select "+columns+" from tasks where status = 'queued' and kind = ? order by id asc limit 1", kind)
}

// Queued is every queued task of a kind, oldest first.
func (s *Store) Queued(kind string) []*Task {
	return s.many("select "+columns+" from tasks where status = 'queued' and kind = ? order by id asc", kind)
}

// LiveDurable are durable tasks with a live window (running, blocked, awaiting, or done but not closed).
func (s *Store) LiveDurable() []*Task {
	return s.many("select " + columns + " from tasks where kind = 'durable' and tmux is not null and status in ('running','blocked','awaiting','done') order by id")
}

// CountRunning counts running tasks of a kind.
func (s *Store) CountRunning(kind string) int {
	if kind == "" {
		kind = Ephemeral
	}
	var n int
	s.db.QueryRow("select count(*) from tasks where status = 'running' and kind = ?", kind).Scan(&n)
	return n
}

// StatusFields are optional columns written with a status change ("" keeps the old value).
type StatusFields struct{ Result, Error, Progress string }

// SetStatus moves a task and stamps started_at/finished_at.
func (s *Store) SetStatus(id int64, status string, f StatusFields) {
	stamp := ""
	switch status {
	case Running:
		stamp = ", started_at = coalesce(started_at, strftime('%Y-%m-%dT%H:%M:%fZ','now'))"
	case Done, Failed, Stopped:
		stamp = ", finished_at = strftime('%Y-%m-%dT%H:%M:%fZ','now')"
	}
	s.db.Exec("update tasks set status = ?, result = coalesce(?, result), error = coalesce(?, error), progress = coalesce(?, progress)"+stamp+" where id = ?",
		status, db.NullString(f.Result), db.NullString(f.Error), db.NullString(f.Progress), id)
	msg := status
	if f.Error != "" {
		msg += ": " + f.Error
	}
	s.Event(id, "status", msg)
}

// Progress records the last progress line.
func (s *Store) Progress(id int64, text string) {
	s.db.Exec("update tasks set progress = ? where id = ?", text, id)
	s.Event(id, "progress", text)
}

// Event appends to task_events (2000 chars max).
func (s *Store) Event(taskID int64, kind, text string) {
	s.db.Exec("insert into task_events (task_id, kind, text) values (?, ?, ?)", taskID, kind, SliceUTF16(text, 2000))
}

// AppendLog adds one entry to a worker's conversation (durable tasks read Claude's transcript instead).
func (s *Store) AppendLog(taskID int64, role, kind, text string) {
	s.db.Exec("insert into task_log (task_id, role, kind, text) values (?, ?, ?, ?)", taskID, role, kind, SliceUTF16(text, 20_000))
}

// Log is the newest limit entries, oldest first.
func (s *Store) Log(taskID int64, limit int) []LogEntry {
	rows, err := s.db.Query("select ts, role, kind, text from task_log where task_id = ? order by id desc limit ?", taskID, limit)
	if err != nil {
		return []LogEntry{}
	}
	defer rows.Close()
	out := []LogEntry{}
	for rows.Next() {
		var e LogEntry
		if rows.Scan(&e.TS, &e.Role, &e.Kind, &e.Text) == nil {
			out = append(out, e)
		}
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out
}

// Events is the newest limit events, oldest first.
func (s *Store) Events(taskID int64, limit int) []Event {
	rows, err := s.db.Query("select id, task_id, ts, kind, text from task_events where task_id = ? order by id desc limit ?", taskID, limit)
	if err != nil {
		return []Event{}
	}
	defer rows.Close()
	out := []Event{}
	for rows.Next() {
		var e Event
		if rows.Scan(&e.ID, &e.TaskID, &e.TS, &e.Kind, &e.Text) == nil {
			out = append(out, e)
		}
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out
}

// FailOrphans marks running/blocked ephemeral tasks failed after a restart.
// Durable tasks live in tmux and are re-adopted instead.
func (s *Store) FailOrphans(reason string) int {
	r, err := s.db.Exec("update tasks set status = 'failed', error = ?, finished_at = strftime('%Y-%m-%dT%H:%M:%fZ','now') where status in ('running','blocked') and kind = 'ephemeral'", reason)
	if err != nil {
		return 0
	}
	n, _ := r.RowsAffected()
	return int(n)
}

// SliceUTF16 is JavaScript's s.slice(0, n): at most n UTF-16 code units, never
// splitting a rune.
func SliceUTF16(s string, n int) string {
	if len(s) <= n {
		return s
	}
	units := 0
	for i, r := range s {
		w := 1
		if r >= 0x10000 {
			w = 2
		}
		if units+w > n {
			return s[:i]
		}
		units += w
	}
	return s
}
