// Package incidents makes sure no error is left unhandled. Every error site reports
// here under a stable key; once an error is real (it crossed its threshold), a Claude
// task is opened to find the cause and fix it. While that task is open, a recurrence
// is passed to it (at most hourly) instead of opening another. When the daily budget
// of fix tasks is spent, Hanz is told instead, so even then the error reaches someone.
package incidents

import (
	"database/sql"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/hanzpo/neopoke/apps/agent/internal/db"
	"github.com/hanzpo/neopoke/apps/agent/internal/tasks"
)

// Report is one occurrence of an error.
type Report struct {
	// Key identifies the error across occurrences, e.g. "schedule:swejobs".
	Key string
	// Summary is one line: what is broken.
	Summary string
	// Detail is the evidence: error text, log or output tail.
	Detail string
	// Threshold is how many occurrences within Window make it real (default 1).
	Threshold int
	// Window is how long occurrences are counted together (default 24h).
	Window time.Duration
}

// Options wire the service to the daemon.
type Options struct {
	Store *tasks.Store
	// Open starts a fix task (a durable Claude task) and returns it.
	Open func(goal, title string) (*tasks.Task, error)
	// Message passes a recurrence to an open fix task.
	Message func(taskID int64, text string) error
	// Notify tells Hanz something (a notice in his room).
	Notify func(text string)
	// Paused reports a deploy in progress; errors then are expected and not counted.
	Paused func() bool
	// DailyCap is how many fix tasks may be opened per day (default 6).
	DailyCap int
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

// New creates the table if needed.
func New(d *sql.DB, o Options) (*Service, error) {
	err := db.RetryBusy(func() error {
		_, err := d.Exec(`create table if not exists incidents (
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
		)`)
		return err
	})
	if err != nil {
		return nil, err
	}
	if o.DailyCap == 0 {
		o.DailyCap = 6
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
	hits                  int
	windowStart           time.Time
	taskID                sql.NullInt64
	nudgedAt, escalatedAt sql.NullString
}

// IsFixTask reports whether a task was opened by this service (its failures must not
// open fix tasks of their own).
func (s *Service) IsFixTask(id int64) bool {
	var n int
	s.db.QueryRow("select count(*) from incidents where task_id = ?", id).Scan(&n)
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
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.o.Now()
	var cur row
	var ws string
	err := s.db.QueryRow("select hits, window_start, task_id, nudged_at, escalated_at from incidents where key = ?", r.Key).
		Scan(&cur.hits, &ws, &cur.taskID, &cur.nudgedAt, &cur.escalatedAt)
	if err == sql.ErrNoRows {
		cur = row{}
	} else if err != nil {
		log.Printf("[incidents] %s: %v", r.Key, err)
		return
	} else {
		cur.windowStart, _ = time.Parse(time.RFC3339Nano, ws)
	}
	if cur.hits == 0 || now.Sub(cur.windowStart) > r.Window {
		cur.hits, cur.windowStart = 0, now
	}
	cur.hits++
	_, err = s.db.Exec(`insert into incidents (key, summary, detail, hits, window_start, last_at) values (?, ?, ?, ?, ?, ?)
		on conflict(key) do update set summary = excluded.summary, detail = excluded.detail, hits = excluded.hits,
		window_start = excluded.window_start, last_at = excluded.last_at`,
		r.Key, r.Summary, detail, cur.hits, db.ISO(cur.windowStart), db.ISO(now))
	if err != nil {
		log.Printf("[incidents] %s: %v", r.Key, err)
		return
	}
	if cur.hits < r.Threshold {
		return
	}

	// An open fix task gets the recurrence, at most once per RepeatEvery.
	if cur.taskID.Valid {
		if t := s.o.Store.Get(cur.taskID.Int64); t != nil && tasks.IsActive(t) {
			if !cur.nudgedAt.Valid || now.Sub(parse(cur.nudgedAt.String)) >= s.o.RepeatEvery {
				s.db.Exec("update incidents set nudged_at = ? where key = ?", db.ISO(now), r.Key)
				id := t.ID
				go func() {
					msg := fmt.Sprintf("It happened again (%d time(s) since %s):\n\n%s", cur.hits, cur.windowStart.UTC().Format(time.RFC3339), detail)
					if err := s.o.Message(id, msg); err != nil {
						log.Printf("[incidents] passing %s to task #%d: %v", r.Key, id, err)
					}
				}()
			}
			return
		}
	}

	// Otherwise open a fix task, within the day's budget.
	var opened int
	s.db.QueryRow("select count(*) from incidents where opened_at > ?", db.ISO(now.Add(-24*time.Hour))).Scan(&opened)
	if opened >= s.o.DailyCap {
		if !cur.escalatedAt.Valid || now.Sub(parse(cur.escalatedAt.String)) >= 24*time.Hour {
			s.db.Exec("update incidents set escalated_at = ? where key = ?", db.ISO(now), r.Key)
			log.Printf("[incidents] %s: daily fix budget spent; escalating", r.Key)
			go s.o.Notify(fmt.Sprintf("⚠️ %s, and I've already opened %d fix tasks today, so this one needs you.\n\n%s", r.Summary, opened, tasks.SliceUTF16(detail, 800)))
		}
		return
	}
	t, err := s.o.Open(goal(r.Summary, detail, cur.hits, cur.windowStart, now), "Auto-fix: "+r.Summary)
	if err != nil {
		log.Printf("[incidents] opening a fix task for %s: %v", r.Key, err)
		go s.o.Notify(fmt.Sprintf("⚠️ %s, and I couldn't open a task to fix it (%v).\n\n%s", r.Summary, err, tasks.SliceUTF16(detail, 800)))
		return
	}
	s.db.Exec("update incidents set task_id = ?, opened_at = ?, nudged_at = ? where key = ?", t.ID, db.ISO(now), db.ISO(now), r.Key)
	log.Printf("[incidents] %s: opened fix task #%d", r.Key, t.ID)
	go s.o.Notify(fmt.Sprintf("🔧 %s. I opened task #%d to find the cause and fix it.", r.Summary, t.ID))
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
		"- If it is not a code problem (an outside service down, a credential only Hanz can renew, a rate limit to wait out), don't change code to hide it: say plainly what it is and what Hanz has to do.",
	}, "\n")
}
