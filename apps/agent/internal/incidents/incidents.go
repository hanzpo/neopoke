// Package incidents makes sure no error is left unhandled, without letting fix tasks
// pile up. Every error site reports here under a stable key; once an error is real
// (it crossed its threshold), a durable task is opened to find the cause and fix it.
// What keeps the tasks from piling up on a persistent error:
//   - one task per error: while it is open, a recurrence is passed to it (at most
//     hourly) instead of opening another;
//   - one task per cause: errors that share a Cause (one revoked Google grant failing
//     two jobs) join the task already open for it;
//   - MaxOpen fix tasks at a time: the rest queue, and Pump opens them as slots free;
//   - after a fix task ends, the same error or cause waits Cooldown before another is
//     opened, and an error gets MaxAttempts tasks a week;
//   - DailyCap tasks a day.
//
// What is held back is told to Hanz instead, at most once a day per error, so it
// still reaches someone.
package incidents

import (
	"database/sql"
	"fmt"
	"log"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/hanzpo/neopoke/apps/agent/internal/db"
	"github.com/hanzpo/neopoke/apps/agent/internal/owner"
	"github.com/hanzpo/neopoke/apps/agent/internal/tasks"
)

// attemptWindow is how far back MaxAttempts counts.
const attemptWindow = 7 * 24 * time.Hour

// Report is one occurrence of an error.
type Report struct {
	// Key identifies the error across occurrences, e.g. "schedule:swejobs".
	Key string
	// Summary is one line: what is broken.
	Summary string
	// Detail is the evidence: error text, log or output tail.
	Detail string
	// Cause groups errors with one root cause, such as the error message without its
	// URLs and numbers (see Signature). Empty means the key alone.
	Cause string
	// Threshold is how many occurrences within Window make it real (default 1).
	Threshold int
	// Window is how long occurrences are counted together (default 24h).
	Window time.Duration
}

// Options wire the service to the daemon.
type Options struct {
	Store *tasks.Store
	// Open starts a fix task (a durable task) and returns it.
	Open func(goal, title string) (*tasks.Task, error)
	// Message passes a recurrence to an open fix task.
	Message func(taskID int64, text string) error
	// Notify tells Hanz something (a notice in the errors channel).
	Notify func(text string)
	// Paused reports a deploy in progress; errors then are expected and not counted.
	Paused func() bool
	// DailyCap is how many fix tasks may be opened per day (default 6).
	DailyCap int
	// MaxOpen is how many fix tasks may run at once (default 2).
	MaxOpen int
	// Cooldown is how long after a fix task ends before the same error or cause may
	// open another (default 24h).
	Cooldown time.Duration
	// MaxAttempts is how many fix tasks one error gets in a week (default 2).
	MaxAttempts int
	// RepeatEvery is how often a recurrence is passed to an open task (default 1h).
	RepeatEvery time.Duration
	Now         func() time.Time
}

// Service is the incident tracker.
type Service struct {
	db *sql.DB
	o  Options
	mu sync.Mutex
}

// laterColumns were added after the table first shipped.
var laterColumns = []struct{ name, def string }{
	{"cause", "text"},
	{"queued_at", "text"},
	{"attempts", "integer not null default 0"},
	{"attempts_since", "text"},
}

// New creates the table if needed.
func New(d *sql.DB, o Options) (*Service, error) {
	err := db.RetryBusy(func() error {
		if _, err := d.Exec(`create table if not exists incidents (
			key text primary key,
			summary text not null,
			detail text not null,
			hits integer not null default 0,
			window_start text not null,
			last_at text not null,
			task_id integer,
			opened_at text,
			nudged_at text,
			escalated_at text
		)`); err != nil {
			return err
		}
		// One row per fix task opened. opened_at on an incident is only its latest, so a
		// count of incidents undercounts an error that was fixed and came back.
		if _, err := d.Exec(`create table if not exists incident_fixes (
			task_id integer primary key,
			key text not null,
			opened_at text not null
		)`); err != nil {
			return err
		}
		have := map[string]bool{}
		rows, err := d.Query("select name from pragma_table_info('incidents')")
		if err != nil {
			return err
		}
		for rows.Next() {
			var name string
			if err := rows.Scan(&name); err != nil {
				rows.Close()
				return err
			}
			have[name] = true
		}
		rows.Close()
		for _, c := range laterColumns {
			if !have[c.name] {
				if _, err := d.Exec("alter table incidents add column " + c.name + " " + c.def); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if o.DailyCap == 0 {
		o.DailyCap = 6
	}
	if o.MaxOpen == 0 {
		o.MaxOpen = 2
	}
	if o.Cooldown == 0 {
		o.Cooldown = 24 * time.Hour
	}
	if o.MaxAttempts == 0 {
		o.MaxAttempts = 2
	}
	if o.RepeatEvery == 0 {
		o.RepeatEvery = time.Hour
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	return &Service{db: d, o: o}, nil
}

type row struct {
	summary, detail, cause string
	hits                   int
	windowStart            time.Time
	taskID                 sql.NullInt64
	nudgedAt, escalatedAt  sql.NullString
	queuedAt               sql.NullString
	attempts               int
	attemptsSince          sql.NullString
}

// load reads an incident; ok is false when there is none.
func (s *Service) load(key string) (cur row, ok bool, err error) {
	var ws string
	var cause sql.NullString
	err = s.db.QueryRow(`select summary, detail, cause, hits, window_start, task_id, nudged_at, escalated_at, queued_at, attempts, attempts_since
		from incidents where key = ?`, key).
		Scan(&cur.summary, &cur.detail, &cause, &cur.hits, &ws, &cur.taskID, &cur.nudgedAt, &cur.escalatedAt, &cur.queuedAt, &cur.attempts, &cur.attemptsSince)
	if err == sql.ErrNoRows {
		return row{}, false, nil
	}
	if err != nil {
		return row{}, false, err
	}
	cur.cause = cause.String
	if cur.cause == "" {
		cur.cause = key
	}
	cur.windowStart, _ = time.Parse(time.RFC3339Nano, ws)
	return cur, true, nil
}

// IsFixTask reports whether a task was opened by this service (its failures must not
// open fix tasks of their own).
func (s *Service) IsFixTask(id int64) bool {
	var n int
	s.db.QueryRow("select count(*) from incident_fixes where task_id = ?", id).Scan(&n)
	return n > 0
}

// Report records an occurrence and handles the error once it is real. Never blocks
// on the fix task itself; safe from any goroutine.
func (s *Service) Report(r Report) {
	if r.Threshold < 1 {
		r.Threshold = 1
	}
	if r.Window == 0 {
		r.Window = 24 * time.Hour
	}
	if s.o.Paused != nil && s.o.Paused() {
		log.Printf("[incidents] %s during a deploy; not counted: %s", r.Key, r.Summary)
		return
	}
	detail := tasks.SliceUTF16(r.Detail, 6000)
	cause := Signature(r.Cause)
	if cause == "" {
		cause = r.Key
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.o.Now()
	cur, _, err := s.load(r.Key)
	if err != nil {
		log.Printf("[incidents] %s: %v", r.Key, err)
		return
	}
	if cur.hits == 0 || now.Sub(cur.windowStart) > r.Window {
		cur.hits, cur.windowStart = 0, now
	}
	cur.hits++
	cur.summary, cur.detail, cur.cause = r.Summary, detail, cause
	_, err = s.db.Exec(`insert into incidents (key, summary, detail, cause, hits, window_start, last_at) values (?, ?, ?, ?, ?, ?, ?)
		on conflict(key) do update set summary = excluded.summary, detail = excluded.detail, cause = excluded.cause,
		hits = excluded.hits, window_start = excluded.window_start, last_at = excluded.last_at`,
		r.Key, r.Summary, detail, cause, cur.hits, db.ISO(cur.windowStart), db.ISO(now))
	if err != nil {
		log.Printf("[incidents] %s: %v", r.Key, err)
		return
	}
	if cur.hits < r.Threshold {
		return
	}
	s.handle(r.Key, cur, now)
}

// Pump opens fix tasks for queued errors while slots are free, oldest first. A
// queued error that has not recurred for a day (or past its cooldown grace) has gone
// away and leaves the queue. Called when a task finishes and every minute.
func (s *Service) Pump() {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.o.Now()
	rows, err := s.db.Query("select key, last_at from incidents where queued_at is not null order by queued_at")
	if err != nil {
		log.Printf("[incidents] pump: %v", err)
		return
	}
	type queuedItem struct {
		key    string
		lastAt time.Time
	}
	var items []queuedItem
	for rows.Next() {
		var k, la string
		if rows.Scan(&k, &la) == nil {
			items = append(items, queuedItem{key: k, lastAt: parse(la)})
		}
	}
	rows.Close()
	for _, item := range items {
		cur, ok, err := s.load(item.key)
		if err != nil || !ok {
			continue
		}
		if now.Sub(item.lastAt) > 24*time.Hour {
			keepForCooldown := false
			if t := s.lastFix(item.key, cur.cause); t != nil {
				readyAt := parse(tasks.Str(t.FinishedAt)).Add(s.o.Cooldown)
				if item.lastAt.Before(readyAt) && now.Sub(readyAt) <= time.Hour {
					keepForCooldown = true
				}
			}
			if !keepForCooldown {
				s.db.Exec("update incidents set queued_at = null where key = ?", item.key)
				continue
			}
		}
		if len(s.openFixTasks()) >= s.o.MaxOpen {
			return
		}
		s.handle(item.key, cur, now)
	}
}

// handle decides what a real error gets: its open task, a task open for its cause, a
// place in the queue, a new task, or (when it is held back) a word to Hanz.
func (s *Service) handle(key string, cur row, now time.Time) {
	// Its own task is open: pass the recurrence on, at most once per RepeatEvery.
	if t := s.activeTask(cur.taskID); t != nil {
		s.db.Exec("update incidents set queued_at = null where key = ?", key)
		if !cur.nudgedAt.Valid || now.Sub(parse(cur.nudgedAt.String)) >= s.o.RepeatEvery {
			s.db.Exec("update incidents set nudged_at = ? where key = ?", db.ISO(now), key)
			s.message(t.ID, fmt.Sprintf("It happened again (%d time(s) since %s):\n\n%s", cur.hits, cur.windowStart.UTC().Format(time.RFC3339), cur.detail))
		}
		return
	}

	// Another error with the same cause has a task open: this one joins it.
	if t := s.openTaskForCause(cur.cause, key); t != nil {
		s.db.Exec("update incidents set task_id = ?, nudged_at = ?, queued_at = null where key = ?", t.ID, db.ISO(now), key)
		log.Printf("[incidents] %s: joined fix task #%d (same cause)", key, t.ID)
		s.message(t.ID, fmt.Sprintf("The same cause looks to have broken something else too: %s. Check it is fixed along with the rest.\n\n%s", cur.summary, tasks.SliceUTF16(cur.detail, 2000)))
		return
	}

	// A fix for this error or its cause ended recently: don't start straight back in.
	if t := s.lastFix(key, cur.cause); t != nil {
		if ended := parse(tasks.Str(t.FinishedAt)); now.Sub(ended) < s.o.Cooldown {
			// It stays queued, so the next Pump after the cooldown opens the task it says.
			if !cur.queuedAt.Valid {
				s.db.Exec("update incidents set queued_at = ? where key = ?", db.ISO(now), key)
			}
			s.warn(key, cur, now, fmt.Sprintf("⚠️ %s again, %s after fix task #%d ended, so I'm not opening another before %s. If it needs you, say so here.\n\n%s",
				cur.summary, roundDur(now.Sub(ended)), t.ID, ended.Add(s.o.Cooldown).UTC().Format("Jan 2 15:04 UTC"), tasks.SliceUTF16(cur.detail, 800)))
			return
		}
	}

	// It has had its tries this week.
	attempts, since := cur.attempts, parse(cur.attemptsSince.String)
	if !cur.attemptsSince.Valid || now.Sub(since) > attemptWindow {
		attempts, since = 0, now
	}
	if attempts >= s.o.MaxAttempts {
		s.tell(key, cur, now, fmt.Sprintf("⚠️ %s, and %d fix tasks this week haven't stopped it, so it needs you.\n\n%s", cur.summary, attempts, tasks.SliceUTF16(cur.detail, 800)))
		return
	}

	// MaxOpen fix tasks are already running: wait for a slot.
	if open := s.openFixTasks(); len(open) >= s.o.MaxOpen {
		if !cur.queuedAt.Valid {
			s.db.Exec("update incidents set queued_at = ? where key = ?", db.ISO(now), key)
			ids := make([]string, len(open))
			for i, id := range open {
				ids[i] = fmt.Sprintf("#%d", id)
			}
			log.Printf("[incidents] %s: queued behind %s", key, strings.Join(ids, ", "))
			go s.o.Notify(fmt.Sprintf("⏳ %s. Fix tasks %s are still running, so this one waits for a free slot.", cur.summary, strings.Join(ids, " and ")))
		}
		return
	}

	// The day's budget is spent.
	var opened int
	s.db.QueryRow("select count(*) from incident_fixes where opened_at > ?", db.ISO(now.Add(-24*time.Hour))).Scan(&opened)
	if opened >= s.o.DailyCap {
		log.Printf("[incidents] %s: daily fix budget spent; escalating", key)
		s.tell(key, cur, now, fmt.Sprintf("⚠️ %s, and I've already opened %d fix tasks today, so this one needs you.\n\n%s", cur.summary, opened, tasks.SliceUTF16(cur.detail, 800)))
		return
	}

	t, err := s.o.Open(goal(cur.summary, cur.detail, cur.hits, cur.windowStart, now), "Auto-fix: "+cur.summary)
	if err != nil {
		log.Printf("[incidents] opening a fix task for %s: %v", key, err)
		go s.o.Notify(fmt.Sprintf("⚠️ %s, and I couldn't open a task to fix it (%v).\n\n%s", cur.summary, err, tasks.SliceUTF16(cur.detail, 800)))
		return
	}
	s.db.Exec("update incidents set task_id = ?, opened_at = ?, nudged_at = ?, queued_at = null, attempts = ?, attempts_since = ? where key = ?",
		t.ID, db.ISO(now), db.ISO(now), attempts+1, db.ISO(since), key)
	s.db.Exec("insert or ignore into incident_fixes (task_id, key, opened_at) values (?, ?, ?)", t.ID, key, db.ISO(now))
	log.Printf("[incidents] %s: opened fix task #%d", key, t.ID)
	go s.o.Notify(fmt.Sprintf("🔧 %s. I opened task #%d to find the cause and fix it.", cur.summary, t.ID))
}

// tell gives Hanz an error that won't get a task, at most once a day per error, and
// takes it out of the queue.
func (s *Service) tell(key string, cur row, now time.Time, text string) {
	s.db.Exec("update incidents set queued_at = null where key = ?", key)
	s.warn(key, cur, now, text)
}

// warn tells Hanz about an error at most once a day.
func (s *Service) warn(key string, cur row, now time.Time, text string) {
	if cur.escalatedAt.Valid && now.Sub(parse(cur.escalatedAt.String)) < 24*time.Hour {
		return
	}
	s.db.Exec("update incidents set escalated_at = ? where key = ?", db.ISO(now), key)
	go s.o.Notify(text)
}

func (s *Service) message(id int64, text string) {
	go func() {
		if err := s.o.Message(id, text); err != nil {
			log.Printf("[incidents] passing to task #%d: %v", id, err)
		}
	}()
}

func (s *Service) activeTask(id sql.NullInt64) *tasks.Task {
	if !id.Valid {
		return nil
	}
	if t := s.o.Store.Get(id.Int64); t != nil && tasks.IsActive(t) {
		return t
	}
	return nil
}

// taskIDs is the distinct fix tasks of the incidents matching where.
func (s *Service) taskIDs(where string, args ...any) []int64 {
	rows, err := s.db.Query("select distinct task_id from incidents where task_id is not null and "+where, args...)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	return ids
}

// openFixTasks is the fix tasks still running, in id order.
func (s *Service) openFixTasks() []int64 {
	rows, err := s.db.Query(`select f.task_id from incident_fixes f
		join tasks t on t.id = f.task_id
		where t.status in ('queued','running','blocked','awaiting')
		order by f.task_id`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var open []int64
	for rows.Next() {
		var id int64
		if rows.Scan(&id) == nil {
			open = append(open, id)
		}
	}
	return open
}

func (s *Service) openTaskForCause(cause, key string) *tasks.Task {
	for _, id := range s.taskIDs("cause = ? and key != ?", cause, key) {
		if t := s.activeTask(sql.NullInt64{Int64: id, Valid: true}); t != nil {
			return t
		}
	}
	return nil
}

// lastFix is the most recently ended fix task for this error or its cause.
func (s *Service) lastFix(key, cause string) *tasks.Task {
	var last *tasks.Task
	for _, id := range s.taskIDs("(key = ? or cause = ?)", key, cause) {
		t := s.o.Store.Get(id)
		if t == nil || tasks.IsActive(t) || t.FinishedAt == nil {
			continue
		}
		if last == nil || *t.FinishedAt > *last.FinishedAt {
			last = t
		}
	}
	return last
}

var (
	urlish = regexp.MustCompile(`\S*(://|\?)\S*`)
	pathy  = regexp.MustCompile(`(/[\w.@%+~-]+){2,}`)
	hexy   = regexp.MustCompile(`\b[0-9a-f]{7,}\b`)
	digits = regexp.MustCompile(`\d+`)
	blanks = regexp.MustCompile(`\s+`)
)

// Signature is an error message reduced to what stays the same between occurrences
// and call sites: no URLs or request paths, ids, numbers or case. Two jobs failing
// on "/email/search?…: google token refresh failed (400)" and "/calendar/events?…:
// google token refresh failed (400)" get the same signature.
func Signature(s string) string {
	s = strings.ToLower(s)
	s = urlish.ReplaceAllString(s, " ")
	s = pathy.ReplaceAllString(s, " ")
	s = hexy.ReplaceAllString(s, "#")
	s = digits.ReplaceAllString(s, "N")
	s = strings.Trim(blanks.ReplaceAllString(s, " "), " :;,.-")
	return tasks.SliceUTF16(s, 160)
}

func roundDur(d time.Duration) string {
	if d < time.Hour {
		return fmt.Sprintf("%d min", int(d.Minutes()))
	}
	return fmt.Sprintf("%dh", int(d.Hours()))
}

// Escalate tells Hanz directly, for what a fix task cannot handle (a fix task that
// failed itself).
func (s *Service) Escalate(text string) { go s.o.Notify(text) }

func parse(s string) time.Time {
	t, _ := time.Parse(time.RFC3339Nano, s)
	return t
}

// goal is the fix task's brief.
func goal(summary, detail string, hits int, since, now time.Time) string {
	return strings.Join([]string{
		"Auto-fix: " + summary,
		"",
		fmt.Sprintf("neopoke hit an error that nobody has handled yet (%d time(s) since %s, last at %s). Find the root cause and fix it.",
			hits, since.UTC().Format(time.RFC3339), now.UTC().Format(time.RFC3339)),
		"",
		"What happened:",
		detail,
		"",
		"How to work:",
		"- The repo is /home/ubuntu/projects/neopoke. Start from a clean main: `git fetch origin && git checkout main && git reset --hard origin/main` (stash anything uncommitted first). Never edit /opt/neopoke, the deployed checkout.",
		"- Read docs/OPERATIONS.md first. The daemon, recipes and text shim are Go (apps/agent/cmd/neopoke, apps/agent/internal); what pi loads is TypeScript (packages/router, apps/agent/src).",
		"- Evidence on the box: `sudo tail -n 300 /home/neo/.neopoke/daemon.log`; the daemon's API is http://127.0.0.1:7331 with `Authorization: Bearer $(sudo cat /home/neo/.neopoke/.api-token)` (e.g. /schedules, /schedules/<id>/runs, /tasks).",
		"- Fix the cause, not the symptom, and add a test that would have caught it. In apps/agent run `gofmt -l .`, `go vet ./...` and `go test -race ./...` (and `pnpm typecheck && pnpm test` if you touch TypeScript). Commit with a conventional message and push to main; CI deploys. Then check on the box that the error has stopped.",
		"- If it is not a code problem (an outside service down, a credential only " + owner.Name() + " can renew, a rate limit to wait out), don't change code to hide it: say plainly what it is and what " + owner.Name() + " has to do.",
	}, "\n")
}
