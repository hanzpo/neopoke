package scheduler

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"strconv"
	"strings"

	"github.com/hanzpo/neopoke/apps/agent/internal/db"
	"github.com/hanzpo/neopoke/apps/agent/internal/fsm"
)

// Run statuses.
const (
	RunQueued    = "queued"
	RunRunning   = "running"
	RunSucceeded = "succeeded"
	RunFailed    = "failed"
)

// Runs is every move a run may make. A script run starts running; an agent run waits
// queued until its task starts. Both end succeeded or failed, once.
var Runs = fsm.Machine{
	Table: "schedule_runs", Column: "status",
	Moves: map[string][]string{
		RunQueued:  {RunRunning, RunSucceeded, RunFailed},
		RunRunning: {RunSucceeded, RunFailed},
	},
}

// Job kinds.
const (
	Script = "script"
	Agent  = "agent"
)

// Job is one row of schedule_jobs. JSON field names are the column names.
type Job struct {
	ID         int64  `json:"id"`
	Name       string `json:"name"`
	Expression string `json:"expression"`
	Timezone   string `json:"timezone"`
	Kind       string `json:"kind"`
	// Payload is JSON: {"goal","context"} for agent jobs, {"path","args"} for scripts.
	Payload        string `json:"payload"`
	RoomID         string `json:"room_id"`
	Enabled        int    `json:"enabled"`
	AllowOverlap   int    `json:"allow_overlap"`
	TimeoutSeconds int    `json:"timeout_seconds"`
	CreatedAt      string `json:"created_at"`
	UpdatedAt      string `json:"updated_at"`
}

// Run is one row of schedule_runs.
type Run struct {
	ID           int64   `json:"id"`
	JobID        int64   `json:"job_id"`
	ScheduledFor string  `json:"scheduled_for"`
	StartedAt    string  `json:"started_at"`
	FinishedAt   *string `json:"finished_at"`
	Status       string  `json:"status"`
	TaskID       *int64  `json:"task_id"`
	ExitCode     *int    `json:"exit_code"`
	Output       *string `json:"output"`
	Error        *string `json:"error"`
}

// NewJob is a job to add.
type NewJob struct {
	Name       string
	Expression string
	Timezone   string
	Kind       string
	Payload    string
	RoomID     string
	// Enabled: only an explicit false disables (nil = enabled).
	Enabled *bool
	// AllowOverlap lets a run start while the previous one is still active.
	AllowOverlap bool
	// TimeoutSeconds is nil (1800) or a number; anything else, or a number that is
	// not an integer in 1..86400, is rejected as the TS did.
	TimeoutSeconds any
}

// RunHistoryKept is the runs kept per job; older ones are pruned as each run finishes.
const RunHistoryKept = 50

const (
	jobColumns = "id, name, expression, timezone, kind, payload, room_id, enabled, allow_overlap, timeout_seconds, created_at, updated_at"
	runColumns = "id, job_id, scheduled_for, started_at, finished_at, status, task_id, exit_code, output, error"
)

// Store is the schedule_jobs and schedule_runs tables.
type Store struct{ db *sql.DB }

// NewStore creates the tables.
func NewStore(d *sql.DB) (*Store, error) {
	err := db.RetryBusy(func() error {
		_, err := d.Exec(`
    create table if not exists schedule_jobs (id integer primary key autoincrement, name text not null unique, expression text not null, timezone text not null, kind text not null check(kind in ('script','agent')), payload text not null, room_id text not null, enabled integer not null default 1, allow_overlap integer not null default 0, timeout_seconds integer not null default 1800, created_at text not null default (strftime('%Y-%m-%dT%H:%M:%fZ','now')), updated_at text not null default (strftime('%Y-%m-%dT%H:%M:%fZ','now')));
    create table if not exists schedule_runs (id integer primary key autoincrement, job_id integer not null references schedule_jobs(id) on delete cascade, scheduled_for text not null, started_at text not null default (strftime('%Y-%m-%dT%H:%M:%fZ','now')), finished_at text, status text not null, task_id integer, exit_code integer, output text, error text, unique(job_id, scheduled_for));
    create index if not exists schedule_runs_job on schedule_runs(job_id,id desc);
  `)
		return err
	})
	if err != nil {
		return nil, err
	}
	return &Store{db: d}, nil
}

type scanner interface{ Scan(dest ...any) error }

func scanJob(r scanner) (*Job, error) {
	var j Job
	if err := r.Scan(&j.ID, &j.Name, &j.Expression, &j.Timezone, &j.Kind, &j.Payload, &j.RoomID, &j.Enabled, &j.AllowOverlap, &j.TimeoutSeconds, &j.CreatedAt, &j.UpdatedAt); err != nil {
		return nil, err
	}
	return &j, nil
}

func scanRun(r scanner) (*Run, error) {
	var x Run
	if err := r.Scan(&x.ID, &x.JobID, &x.ScheduledFor, &x.StartedAt, &x.FinishedAt, &x.Status, &x.TaskID, &x.ExitCode, &x.Output, &x.Error); err != nil {
		return nil, err
	}
	return &x, nil
}

func (s *Store) runs(query string, args ...any) []*Run {
	out := []*Run{}
	rows, err := s.db.Query(query, args...)
	if err != nil {
		log.Printf("[scheduler] query error: %v", err)
		return out
	}
	defer rows.Close()
	for rows.Next() {
		if r, err := scanRun(rows); err == nil {
			out = append(out, r)
		}
	}
	return out
}

func timeoutOf(v any) (int, error) {
	bad := errors.New("timeoutSeconds must be 1..86400")
	var f float64
	switch t := v.(type) {
	case nil:
		return 1800, nil
	case int:
		f = float64(t)
	case int64:
		f = float64(t)
	case float64:
		f = t
	case json.Number:
		n, err := t.Float64()
		if err != nil {
			return 0, bad
		}
		f = n
	default:
		return 0, bad
	}
	if !isInt(f) || f < 1 || f > 86400 {
		return 0, bad
	}
	return int(f), nil
}

// Add validates and inserts a job.
func (s *Store) Add(j NewJob) (*Job, error) {
	if _, err := ParseCron(j.Expression); err != nil {
		return nil, err
	}
	if err := ValidateTimezone(j.Timezone); err != nil {
		return nil, err
	}
	if jsTrim(j.Name) == "" || jsTrim(j.Payload) == "" || jsTrim(j.RoomID) == "" {
		return nil, errors.New("name, payload and roomId required")
	}
	timeout, err := timeoutOf(j.TimeoutSeconds)
	if err != nil {
		return nil, err
	}
	enabled, overlap := 1, 0
	if j.Enabled != nil && !*j.Enabled {
		enabled = 0
	}
	if j.AllowOverlap {
		overlap = 1
	}
	return scanJob(s.db.QueryRow("insert into schedule_jobs(name,expression,timezone,kind,payload,room_id,enabled,allow_overlap,timeout_seconds) values(?,?,?,?,?,?,?,?,?) returning "+jobColumns,
		jsTrim(j.Name), jsTrim(j.Expression), j.Timezone, j.Kind, j.Payload, j.RoomID, enabled, overlap, timeout))
}

// List returns every job by id.
func (s *Store) List() []*Job {
	out := []*Job{}
	rows, err := s.db.Query("select " + jobColumns + " from schedule_jobs order by id")
	if err != nil {
		log.Printf("[scheduler] query error: %v", err)
		return out
	}
	defer rows.Close()
	for rows.Next() {
		if j, err := scanJob(rows); err == nil {
			out = append(out, j)
		}
	}
	return out
}

// Get returns a job, nil if none.
func (s *Store) Get(id int64) *Job {
	j, err := scanJob(s.db.QueryRow("select "+jobColumns+" from schedule_jobs where id=?", id))
	if err != nil {
		return nil
	}
	return j
}

func changed(r sql.Result, err error) bool {
	if err != nil {
		return false
	}
	n, _ := r.RowsAffected()
	return n > 0
}

// Enable turns a job on or off; false when there is no such job.
func (s *Store) Enable(id int64, enabled bool) bool {
	v := 0
	if enabled {
		v = 1
	}
	return changed(s.db.Exec("update schedule_jobs set enabled=?,updated_at=strftime('%Y-%m-%dT%H:%M:%fZ','now') where id=?", v, id))
}

// Remove deletes a job; false when there is no such job.
func (s *Store) Remove(id int64) bool {
	return changed(s.db.Exec("delete from schedule_jobs where id=?", id))
}

// ActiveRun reports whether the job has a running or queued run.
func (s *Store) ActiveRun(id int64) bool {
	var one int
	return s.db.QueryRow("select 1 from schedule_runs where job_id=? and status in ('running','queued') limit 1", id).Scan(&one) == nil
}

// Start records a run; nil (and no error) when the job already has a run for scheduledFor.
func (s *Store) Start(jobID int64, scheduledFor, status string) (*Run, error) {
	if status == "" {
		status = "running"
	}
	r, err := scanRun(s.db.QueryRow("insert or ignore into schedule_runs(job_id,scheduled_for,status) values(?,?,?) returning "+runColumns, jobID, scheduledFor, status))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return r, err
}

// AttachTask links an agent run to its task.
func (s *Store) AttachTask(id, taskID int64) {
	if _, err := s.db.Exec("update schedule_runs set task_id=? where id=?", taskID, id); err != nil {
		log.Printf("[scheduler] attach task error: %v", err)
	}
}

// FinishFields are a finished run's exit code, output and error (nil = NULL).
type FinishFields struct {
	ExitCode *int
	Output   *string
	Error    *string
}

// Begin marks a queued agent run running, once its task has started.
func (s *Store) Begin(id int64) bool {
	r, err := s.db.Exec("update schedule_runs set status=? where id=? and status=?", RunRunning, id, RunQueued)
	if err != nil {
		return false
	}
	n, _ := r.RowsAffected()
	return n == 1
}

// Finish closes a run that is still open and prunes the job's old runs; false when the
// run had already ended. Output keeps its last 50000 characters, the error its last 4000.
func (s *Store) Finish(id int64, status string, f FinishFields) bool {
	var out, msg any
	if f.Output != nil {
		out = tailUTF16(*f.Output, 50000)
	}
	if f.Error != nil {
		msg = tailUTF16(*f.Error, 4000)
	}
	var code any
	if f.ExitCode != nil {
		code = *f.ExitCode
	}
	from := Runs.From(status)
	if len(from) == 0 {
		log.Printf("[scheduler] finish: %q isn't a status a run can end in", status)
		return false
	}
	args := []any{status, code, out, msg, id}
	for _, st := range from {
		args = append(args, st)
	}
	r, err := s.db.Exec("update schedule_runs set status=?,finished_at=strftime('%Y-%m-%dT%H:%M:%fZ','now'),exit_code=?,output=?,error=? where id=? and status in (?"+strings.Repeat(",?", len(from)-1)+")", args...)
	if err != nil {
		log.Printf("[scheduler] finish error: %v", err)
		return false
	}
	if n, _ := r.RowsAffected(); n == 0 {
		return false
	}
	var jobID int64
	if s.db.QueryRow("select job_id from schedule_runs where id=?", id).Scan(&jobID) == nil {
		s.Prune(jobID, RunHistoryKept)
	}
	return true
}

// Prune keeps the recent history of a job and drops the rest. Jobs run every few
// minutes and each row carries its full output, so without this the table grows
// without end.
func (s *Store) Prune(jobID int64, keep int) int {
	r, err := s.db.Exec("delete from schedule_runs where job_id=? and id not in (select id from schedule_runs where job_id=? order by id desc limit ?)", jobID, jobID, keep)
	if err != nil {
		return 0
	}
	n, _ := r.RowsAffected()
	return int(n)
}

// PreviousStatus is the status of the job's last finished run before runID ("" if none).
func (s *Store) PreviousStatus(jobID, runID int64) string {
	var st string
	_ = s.db.QueryRow("select status from schedule_runs where job_id=? and id<? and status not in ('running','queued') order by id desc limit 1", jobID, runID).Scan(&st)
	return st
}

// Running lists running and queued runs.
func (s *Store) Running() []*Run {
	return s.runs("select " + runColumns + " from schedule_runs where status in ('running','queued')")
}

// FailOrphans, after a restart, fails every open run with no task: script runs died with
// the daemon. An agent run is left to follow its task, which may still run.
func (s *Store) FailOrphans(reason string) int {
	r, err := s.db.Exec("update schedule_runs set status='failed',error=?,finished_at=strftime('%Y-%m-%dT%H:%M:%fZ','now') where status in ('running','queued') and task_id is null", reason)
	if err != nil {
		return 0
	}
	n, _ := r.RowsAffected()
	return int(n)
}

// History lists a job's runs (all jobs when jobID is 0), newest first.
func (s *Store) History(jobID int64, limit int) []*Run {
	if jobID != 0 {
		return s.runs("select "+runColumns+" from schedule_runs where job_id=? order by id desc limit ?", jobID, limit)
	}
	return s.runs("select "+runColumns+" from schedule_runs order by id desc limit ?", limit)
}

// ---- the POST /schedules body ----

// JobFromBody converts a POST /schedules JSON body to a NewJob the way api.ts
// did: String() coercions, timezone defaulting to UTC, payload re-serialized
// (JSON.stringify(payload ?? {})), enabled off only for an explicit false,
// allowOverlap by truthiness.
func JobFromBody(body []byte) (NewJob, error) {
	var b map[string]json.RawMessage
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	if err := dec.Decode(&b); err != nil {
		return NewJob{}, err
	}
	val := func(k string) any {
		raw, ok := b[k]
		if !ok {
			return nil
		}
		var v any
		d := json.NewDecoder(bytes.NewReader(raw))
		d.UseNumber()
		if d.Decode(&v) != nil {
			return nil
		}
		return v
	}
	str := func(k, def string) string {
		v := val(k)
		if v == nil {
			return def
		}
		return jsString(v)
	}
	payload := "{}"
	if raw, ok := b["payload"]; ok && string(bytes.TrimSpace(raw)) != "null" {
		var c bytes.Buffer
		if err := json.Compact(&c, raw); err == nil {
			payload = c.String()
		}
	}
	j := NewJob{
		Name:           str("name", ""),
		Expression:     str("expression", ""),
		Timezone:       str("timezone", "UTC"),
		Payload:        payload,
		RoomID:         str("roomId", ""),
		AllowOverlap:   truthy(val("allowOverlap")),
		TimeoutSeconds: val("timeoutSeconds"),
	}
	if k, ok := val("kind").(string); ok {
		j.Kind = k
	}
	if e, ok := val("enabled").(bool); ok && !e {
		j.Enabled = &e
	}
	return j, nil
}

// jsString is String(v) for decoded JSON values.
func jsString(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case bool:
		return strconv.FormatBool(t)
	case json.Number:
		f, err := t.Float64()
		if err != nil {
			return t.String()
		}
		return jsNumberString(f)
	case float64:
		return jsNumberString(t)
	case []any:
		parts := make([]string, len(t))
		for i, e := range t {
			if e != nil {
				parts[i] = jsString(e)
			}
		}
		return strings.Join(parts, ",")
	case nil:
		return "null"
	default:
		return "[object Object]"
	}
}

func jsNumberString(f float64) string {
	if isInt(f) && math.Abs(f) < 1e21 {
		return strconv.FormatFloat(f, 'f', -1, 64)
	}
	return fmt.Sprint(f)
}

// truthy is JavaScript truthiness for decoded JSON values.
func truthy(v any) bool {
	switch t := v.(type) {
	case nil:
		return false
	case bool:
		return t
	case string:
		return t != ""
	case json.Number:
		f, err := t.Float64()
		return err == nil && f != 0 && !math.IsNaN(f)
	case float64:
		return t != 0 && !math.IsNaN(t)
	default:
		return true
	}
}
