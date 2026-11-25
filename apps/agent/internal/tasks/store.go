// Package tasks holds the task queue (one row per background job), the ephemeral
// worker runner and the durable Claude Code controller.
package tasks

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/hanzpo/neopoke/apps/agent/internal/db"
	"github.com/hanzpo/neopoke/apps/agent/internal/fsm"
)

// Statuses. backlog: a durable task saved for later, not queued to run yet. awaiting: a
// durable task whose agent finished its turn; the window waits for more instructions until
// Hanz marks it done.
const (
	Backlog  = "backlog"
	Queued   = "queued"
	Running  = "running"
	Blocked  = "blocked"
	Awaiting = "awaiting"
	Done     = "done"
	Failed   = "failed"
	Stopped  = "stopped"
)

// Kinds. ephemeral: a headless pi worker on a cheap model. durable: a coding agent in Rex.
const (
	Ephemeral = "ephemeral"
	Durable   = "durable"
)

// Durable running substates, replacing magic progress-string checks.
const (
	SubstateNone       = ""
	SubstateWrappingUp = "wrapping_up"
	SubstateContinuing = "continuing"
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
	// Host is where a durable task's Rex window lives ("ec2" or "mac").
	Host *string `json:"host"`
	// Window is the Rex ID of a durable task's window, e.g. "window:01a…".
	Window *string `json:"window"`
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
	// PR is the pull request Claude opened for the task (pulls.go), stored as JSON.
	PR    *PR     `json:"pr"`
	Agent *string `json:"agent"`
	// Repo is the GitHub repository ("owner/name") a durable task is attached to.
	Repo *string `json:"repo"`
	// Worktree is the isolated git worktree directory created for this task.
	Worktree *string `json:"worktree"`
	// Branch is the git branch created for the task's worktree.
	Branch *string `json:"branch"`
	// WorktreeState is "", "active", "removed" or "kept" (dirty/unpushed changes left intact).
	WorktreeState *string `json:"worktree_state"`
	// MainCheckout is 1 when Hanz opted out of automatic worktree isolation.
	MainCheckout int `json:"main_checkout"`
	// Substate is "", "wrapping_up", or "continuing" while status is running.
	Substate *string `json:"substate,omitempty"`
	// StaleNotifiedAt is set once when an awaiting task has been flagged stale.
	StaleNotifiedAt *string `json:"stale_notified_at,omitempty"`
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

// CreateOptions are a task's kind, host, working directory, agent, repository and backlog flag.
type CreateOptions struct {
	Kind         string
	Host         string
	Cwd          string
	Agent        string
	Repo         string
	Backlog      bool
	MainCheckout bool
}

const columns = "id, room_id, goal, context, status, created_at, started_at, finished_at, result, error, progress, kind, host, window, cwd, agent_session, transcript, hook_token, last_hook_at, hidden, title, summary, agent, pr, repo, worktree, branch, worktree_state, main_checkout, substate, stale_notified_at"

var laterColumns = []struct{ name, def string }{
	{"kind", "text not null default 'ephemeral'"},
	{"host", "text"},
	{"window", "text"},
	{"cwd", "text"},
	{"agent_session", "text"},
	{"transcript", "text"},
	{"hook_token", "text"},
	{"last_hook_at", "text"},
	{"hidden", "integer not null default 0"},
	{"title", "text"},
	{"summary", "text"},
	{"pr", "text"},
	{"agent", "text"},
	{"repo", "text"},
	{"worktree", "text"},
	{"branch", "text"},
	{"worktree_state", "text"},
	{"main_checkout", "integer not null default 0"},
	{"substate", "text"},
	{"stale_notified_at", "text"},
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
	if have["tmux"] {
		if _, err := d.Exec("alter table tasks rename column tmux to window"); err != nil {
			return nil, err
		}
		have["window"] = true
	}
	if have["terminal"] {
		if _, err := d.Exec("alter table tasks drop column terminal"); err != nil {
			return nil, err
		}
	}
	for _, c := range laterColumns {
		if !have[c.name] {
			if _, err := d.Exec(fmt.Sprintf("alter table tasks add column %s %s", c.name, c.def)); err != nil {
				return nil, err
			}
		}
	}
	if !have["substate"] {
		_, _ = d.Exec(`update tasks set substate = 'wrapping_up' where status = 'running' and progress = 'Wrapping up' and substate is null`)
		_, _ = d.Exec(`update tasks set substate = 'continuing' where status = 'running' and progress = 'Continuing in the background' and substate is null`)
	}
	if !have["stale_notified_at"] {
		_, _ = d.Exec(`update tasks set stale_notified_at = coalesce(last_hook_at, started_at, created_at) where status = 'awaiting' and progress like 'Waiting a day for instructions%' and stale_notified_at is null`)
	}
	if _, err := d.Exec(`update tasks set title = null where title like '%<tool_call>%' or title like '%<function=%' or title like '<%'`); err != nil {
		return nil, err
	}
	return &Store{db: d}, nil
}

type scanner interface{ Scan(dest ...any) error }

func scanTask(r scanner) (*Task, error) {
	var t Task
	var pr sql.NullString
	err := r.Scan(&t.ID, &t.RoomID, &t.Goal, &t.Context, &t.Status, &t.CreatedAt, &t.StartedAt, &t.FinishedAt, &t.Result, &t.Error,
		&t.Progress, &t.Kind, &t.Host, &t.Window, &t.Cwd, &t.AgentSession, &t.Transcript, &t.HookToken, &t.LastHookAt, &t.Hidden, &t.Title, &t.Summary, &t.Agent, &pr,
		&t.Repo, &t.Worktree, &t.Branch, &t.WorktreeState, &t.MainCheckout, &t.Substate, &t.StaleNotifiedAt)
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

// Create queues a task (or saves it in backlog when o.Backlog is true). A durable task
// defaults to the ec2 host and DefaultAgent.
func (s *Store) Create(roomID, goal, context string, o CreateOptions) (*Task, error) {
	kind := o.Kind
	if o.Backlog || o.Repo != "" {
		if kind == "" {
			kind = Durable
		}
	}
	if kind == "" {
		kind = Ephemeral
	}
	status := Queued
	if o.Backlog {
		kind = Durable
		status = Backlog
	}
	var host, agent any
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
			host = HostEC2
		}
	}
	mainCheckout := 0
	if o.MainCheckout {
		mainCheckout = 1
	}
	t, err := scanTask(s.db.QueryRow("insert into tasks (room_id, goal, context, status, kind, host, cwd, agent, repo, main_checkout) values (?, ?, ?, ?, ?, ?, ?, ?, ?, ?) returning "+columns,
		roomID, goal, db.NullString(context), status, kind, host, db.NullString(o.Cwd), agent, db.NullString(o.Repo), mainCheckout))
	if err != nil {
		return nil, err
	}
	msg := status
	if kind == Durable {
		msg = fmt.Sprintf("%s (durable, %s, %s)", status, Str(t.Host), Str(t.Agent))
	}
	s.Event(t.ID, "status", msg)
	return t, nil
}

// DurableFields are the durable bookkeeping columns SetDurable may write. A nil
// field is left alone; a pointer to "" writes NULL.
type DurableFields struct {
	Window, AgentSession, Transcript, HookToken, LastHookAt, Cwd, Worktree, Branch, WorktreeState, Substate, StaleNotifiedAt *string
}

// SetDurable writes window, agent session, hook token, last hook time, worktree and substate fields.
func (s *Store) SetDurable(id int64, f DurableFields) {
	var sets []string
	var args []any
	for _, c := range []struct {
		col string
		v   *string
	}{
		{"window", f.Window},
		{"agent_session", f.AgentSession},
		{"transcript", f.Transcript},
		{"hook_token", f.HookToken},
		{"last_hook_at", f.LastHookAt},
		{"cwd", f.Cwd},
		{"worktree", f.Worktree},
		{"branch", f.Branch},
		{"worktree_state", f.WorktreeState},
		{"substate", f.Substate},
		{"stale_notified_at", f.StaleNotifiedAt},
	} {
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

// MoveWorktree transitions a task's worktree_state according to WorktreeLifecycle.
func (s *Store) MoveWorktree(id int64, to, note string) bool {
	for range 3 {
		var cur sql.NullString
		if err := s.db.QueryRow("select worktree_state from tasks where id = ?", id).Scan(&cur); err != nil {
			return false
		}
		from := cur.String
		if !WorktreeLifecycle.Can(from, to) {
			if from != to {
				s.Event(id, "status", fmt.Sprintf("worktree kept %s; %s isn't allowed from it", from, to))
			}
			return false
		}
		var (
			r   sql.Result
			err error
		)
		if cur.Valid {
			r, err = s.db.Exec("update tasks set worktree_state = ? where id = ? and worktree_state = ?", to, id, cur.String)
		} else {
			r, err = s.db.Exec("update tasks set worktree_state = ? where id = ? and worktree_state is null", to, id)
		}
		if err != nil {
			return false
		}
		if n, _ := r.RowsAffected(); n == 0 {
			continue
		}
		if note != "" {
			s.Event(id, "status", note)
		}
		return true
	}
	return false
}

// BacklogUpdate holds optional edits to a backlog task before it starts.
type BacklogUpdate struct {
	Goal         *string
	Host         *string
	Agent        *string
	Repo         *string
	Cwd          *string
	MainCheckout *bool
}

// UpdateBacklog edits a task while it is still in backlog.
func (s *Store) UpdateBacklog(id int64, u BacklogUpdate) (*Task, error) {
	t := s.Get(id)
	if t == nil {
		return nil, fmt.Errorf("task #%d not found", id)
	}
	if t.Status != Backlog {
		return nil, fmt.Errorf("only backlog tasks can be edited")
	}
	var sets []string
	var args []any
	if u.Goal != nil {
		g := strings.TrimSpace(*u.Goal)
		if g == "" {
			return nil, fmt.Errorf("goal required")
		}
		sets = append(sets, "goal = ?", "title = null", "summary = null")
		args = append(args, g)
	}
	if u.Host != nil {
		if *u.Host != "" && !IsHost(*u.Host) {
			return nil, fmt.Errorf("unknown host %q", *u.Host)
		}
		h := *u.Host
		if h == "" {
			h = HostEC2
		}
		sets = append(sets, "host = ?")
		args = append(args, h)
	}
	if u.Agent != nil {
		if err := CheckAgent(*u.Agent); err != nil {
			return nil, err
		}
		a := *u.Agent
		if a == "" {
			a = DefaultAgent
		}
		sets = append(sets, "agent = ?")
		args = append(args, a)
	}
	if u.Repo != nil {
		sets = append(sets, "repo = ?")
		args = append(args, db.NullString(*u.Repo))
	}
	if u.Cwd != nil {
		sets = append(sets, "cwd = ?")
		args = append(args, db.NullString(*u.Cwd))
	}
	if u.MainCheckout != nil {
		v := 0
		if *u.MainCheckout {
			v = 1
		}
		sets = append(sets, "main_checkout = ?")
		args = append(args, v)
	}
	if len(sets) > 0 {
		args = append(args, id, Backlog)
		if _, err := s.db.Exec("update tasks set "+strings.Join(sets, ", ")+" where id = ? and status = ?", args...); err != nil {
			return nil, err
		}
	}
	return s.Get(id), nil
}

// DeleteBacklog removes a backlog task that has never run.
func (s *Store) DeleteBacklog(id int64) bool {
	t := s.Get(id)
	if t == nil || t.Status != Backlog {
		return false
	}
	_, _ = s.db.Exec("delete from task_events where task_id = ?", id)
	_, _ = s.db.Exec("delete from task_log where task_id = ?", id)
	r, err := s.db.Exec("delete from tasks where id = ? and status = ?", id, Backlog)
	if err != nil {
		return false
	}
	n, _ := r.RowsAffected()
	return n > 0
}

// StartBacklog moves a backlog task to queued so the durable runner picks it up.
func (s *Store) StartBacklog(id int64) bool {
	return s.Move(id, Queued, StatusFields{}, Backlog)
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

// Recent is newest first, every room and status: the board's view. Always includes every
// backlog task so queued-for-later items never drop off the board.
func (s *Store) Recent(limit int) []*Task {
	return s.many("select "+columns+" from tasks where status = 'backlog' or id in (select id from tasks order by id desc limit ?) order by id desc", limit)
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

// LiveDurable are durable tasks with a live window (running, blocked, awaiting, stopped,
// or done but not closed).
func (s *Store) LiveDurable() []*Task {
	return s.many("select " + columns + " from tasks where kind = 'durable' and window is not null and status in ('running','blocked','awaiting','stopped','done') order by id")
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

// Lifecycles are every status move a task may make, per kind. done and failed are final
// for both. A quick job runs once, so stopped ends it too. A durable task that is stopped
// was interrupted with its window open (or cancelled before it got one): a message picks
// it up again, and closing it finishes it. Only a durable task falls back to queued, when
// its host drops partway through starting.
var Lifecycles = map[string]fsm.Machine{
	Ephemeral: {
		Table: "tasks", Column: "status",
		Moves: map[string][]string{
			Queued:  {Running, Failed, Stopped},
			Running: {Blocked, Done, Failed, Stopped},
			Blocked: {Running, Done, Failed, Stopped},
		},
	},
	Durable: {
		Table: "tasks", Column: "status",
		Moves: map[string][]string{
			Backlog:  {Queued, Done, Stopped},
			Queued:   {Running, Done, Failed, Stopped},
			Running:  {Queued, Blocked, Awaiting, Done, Failed, Stopped},
			Blocked:  {Running, Awaiting, Done, Failed, Stopped},
			Awaiting: {Running, Blocked, Done, Failed, Stopped},
			Stopped:  {Running, Done, Failed},
		},
	},
}

// SetStatus moves the task to status if its lifecycle allows the move from where it is
// now. False (and an event saying so) when it doesn't, so a late update can't undo a stop
// or revive a finished task.
func (s *Store) SetStatus(id int64, status string, f StatusFields) bool {
	return s.Move(id, status, f)
}

// Move is SetStatus that also requires the task to be in one of from (any state when from
// is empty). It is one compare-and-set on the status the task was read in, so of two
// callers racing for the same move only one wins.
func (s *Store) Move(id int64, to string, f StatusFields, from ...string) bool {
	for range 3 {
		var cur, kind string
		if err := s.db.QueryRow("select status, kind from tasks where id = ?", id).Scan(&cur, &kind); err != nil {
			return false
		}
		if (len(from) > 0 && !slices.Contains(from, cur)) || !Lifecycles[kind].Can(cur, to) {
			if cur != to {
				s.Event(id, "status", fmt.Sprintf("kept %s; %s isn't allowed from it", cur, to))
			}
			return false
		}
		stamp := ""
		switch to {
		case Running:
			stamp = ", started_at = coalesce(started_at, strftime('%Y-%m-%dT%H:%M:%fZ','now')), substate = null, stale_notified_at = null"
		case Done, Failed, Stopped:
			stamp = ", finished_at = strftime('%Y-%m-%dT%H:%M:%fZ','now'), substate = null"
		default:
			stamp = ", substate = null"
		}
		r, err := s.db.Exec("update tasks set status = ?, result = coalesce(?, result), error = coalesce(?, error), progress = coalesce(?, progress)"+stamp+
			" where id = ? and status = ?", to, db.NullString(f.Result), db.NullString(f.Error), db.NullString(f.Progress), id, cur)
		if err != nil {
			return false
		}
		if n, _ := r.RowsAffected(); n == 0 {
			continue // moved by someone else between the read and the write; look again
		}
		msg := to
		if f.Error != "" {
			msg += ": " + f.Error
		}
		s.Event(id, "status", msg)
		return true
	}
	return false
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
// Durable tasks live in Rex and are re-adopted instead.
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
