package daemon

import (
	"context"
	"log"
	"strconv"
	"strings"
	"time"

	"github.com/hanzpo/neopoke/apps/agent/internal/tasks"
	"github.com/hanzpo/neopoke/apps/agent/internal/vault"
)

// todaySources is the Today page's view of the deadline poller, the calendar and the
// inbox triage.
type todaySources struct{ d *Daemon }

func (s todaySources) Deadlines(ctx context.Context, until time.Time) []map[string]any {
	rows, err := s.d.sqlDB.QueryContext(ctx, `select course, kind, title, due, coalesce(url, '') from deadlines
		where retired_at is null and due >= ? and due <= ? order by due limit 40`,
		time.Now().Add(-6*time.Hour).UTC().Format(time.RFC3339), until.UTC().Format(time.RFC3339))
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []map[string]any
	for rows.Next() {
		var course, kind, title, due, url string
		if rows.Scan(&course, &kind, &title, &due, &url) == nil {
			out = append(out, map[string]any{"course": course, "kind": kind, "title": title, "due": due, "url": url})
		}
	}
	return out
}

func (s todaySources) Events(ctx context.Context, from, to time.Time) ([]map[string]any, error) {
	if s.d.calendar == nil {
		return nil, nil
	}
	list, err := s.d.calendar.List(ctx, from.UTC().Format(time.RFC3339), to.UTC().Format(time.RFC3339), "", 30)
	if err != nil {
		return nil, err
	}
	var out []map[string]any
	for _, e := range list {
		out = append(out, map[string]any{"id": e.ID, "summary": e.Summary, "start": e.StartAt, "end": e.EndAt, "allDay": e.AllDay, "location": e.Location, "link": e.Link})
	}
	return out, nil
}

// dismissible adds email_triage.dismissed_at, set when Hanz archives a mail from Today.
func (s todaySources) dismissible() {
	s.d.dismissOnce.Do(func() {
		if _, err := s.d.sqlDB.Exec("alter table email_triage add column dismissed_at text"); err != nil && !strings.Contains(err.Error(), "duplicate column") && !strings.Contains(err.Error(), "no such table") {
			log.Printf("[today] dismissed_at: %v", err)
		}
	})
}

// Archive takes a mail off Today and, when Hanz granted it, out of his Gmail inbox.
func (s todaySources) CanArchive() bool { return s.d.gmail != nil && s.d.gmail.CanArchive() }

func (s todaySources) Archive(ctx context.Context, id string) (bool, error) {
	s.dismissible()
	var thread string
	err := s.d.sqlDB.QueryRowContext(ctx, "select coalesce(thread_id, '') from email_triage where message_id = ?", id).Scan(&thread)
	if err != nil {
		return false, err
	}
	if _, err := s.d.sqlDB.ExecContext(ctx, "update email_triage set dismissed_at = strftime('%Y-%m-%dT%H:%M:%fZ','now') where message_id = ?", id); err != nil {
		return false, err
	}
	if s.d.gmail == nil || !s.d.gmail.CanArchive() {
		return false, nil
	}
	if err := s.d.gmail.Archive(ctx, id, thread); err != nil {
		return false, err
	}
	return true, nil
}

func (s todaySources) Inbox(ctx context.Context, since time.Time) []map[string]any {
	s.dismissible()
	rows, err := s.d.sqlDB.QueryContext(ctx, `select message_id, coalesce(from_addr, ''), coalesce(subject, ''), coalesce(snippet, ''), coalesce(received, '')
		from email_triage where coalesce(needs_action, 0) >= 0.5 and dismissed_at is null and seen_at >= ? order by received desc limit 10`,
		since.UTC().Format("2006-01-02T15:04:05"))
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []map[string]any
	for rows.Next() {
		var id, from, subject, snippet, received string
		if rows.Scan(&id, &from, &subject, &snippet, &received) == nil {
			out = append(out, map[string]any{"id": id, "from": from, "subject": subject, "snippet": snippet, "received": received})
		}
	}
	return out
}

// tickFinishedTodos ticks a todo once the agent started from it is done, every
// interval until ctx ends.
func tickFinishedTodos(ctx context.Context, v *vault.Vault, store *tasks.Store, interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		list, _, err := v.Todos(ctx)
		if err != nil {
			continue
		}
		for _, td := range list {
			id := strings.TrimPrefix(td.Fields["agent"], "#")
			if td.Done || id == "" {
				continue
			}
			n, err := strconv.ParseInt(id, 10, 64)
			if err != nil {
				continue
			}
			if task := store.Get(n); task != nil && task.Status == tasks.Done {
				if _, err := v.EditTodo(ctx, td.Target(), vault.Edit{Tick: true}); err != nil {
					log.Printf("[todos] tick %s: %v", td.Target(), err)
				}
			}
		}
	}
}
