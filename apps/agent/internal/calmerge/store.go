package calmerge

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/hanzpo/neopoke/apps/agent/internal/db"
	"github.com/hanzpo/neopoke/apps/agent/internal/google"
)

// DDL is shared by the daemon (which applies merges) and the dedupe recipe (which
// proposes them and caches the model's verdicts).
const DDL = `
  create table if not exists calendar_merges (
    id integer primary key autoincrement,
    ids text not null,
    plan text not null,
    status text not null,
    snapshot text,
    note text,
    created_at text not null default (strftime('%Y-%m-%dT%H:%M:%fZ','now')),
    decided_at text
  );
  create index if not exists calendar_merges_ids on calendar_merges(ids);
  create table if not exists calendar_merged_away (
    fingerprint text not null,
    event_id text not null,
    merge_id integer not null,
    reported_at text,
    primary key (fingerprint, event_id)
  );
  create table if not exists calendar_dedupe_verdicts (
    sig text primary key,
    answer text not null,
    judged_at text not null default (strftime('%Y-%m-%dT%H:%M:%fZ','now'))
  );`

// Statuses.
const (
	Pending  = "pending"
	Applied  = "applied"
	Rejected = "rejected"
	Undone   = "undone"
	Stale    = "stale"
)

// Merge is one stored plan.
type Merge struct {
	ID     int64  `json:"id"`
	Status string `json:"status"`
	Plan   Plan   `json:"plan"`
	Note   string `json:"note,omitempty"`
}

// Calendar is what applying and undoing need from Google.
type Calendar interface {
	GetRaw(ctx context.Context, id string) (json.RawMessage, error)
	Update(ctx context.Context, id string, patch google.EventPatch) (google.EventOut, error)
	Remove(ctx context.Context, id string) error
	Restore(ctx context.Context, id string, snapshot json.RawMessage) error
}

// Store keeps merges in SQLite.
type Store struct{ db *sql.DB }

// NewStore creates the tables.
func NewStore(d *sql.DB) (*Store, error) {
	if err := db.RetryBusy(func() error { _, err := d.Exec(DDL); return err }); err != nil {
		return nil, err
	}
	return &Store{d}, nil
}

// ErrNotFound is a merge id that does not exist.
var ErrNotFound = errors.New("no such merge")

// Get is one merge.
func (s *Store) Get(id int64) (Merge, error) {
	var m Merge
	var plan string
	var note sql.NullString
	err := s.db.QueryRow("select id, status, plan, note from calendar_merges where id = ?", id).Scan(&m.ID, &m.Status, &plan, &note)
	if errors.Is(err, sql.ErrNoRows) {
		return m, ErrNotFound
	}
	if err != nil {
		return m, err
	}
	m.Note = note.String
	return m, json.Unmarshal([]byte(plan), &m.Plan)
}

// List is merges with a status, oldest first.
func (s *Store) List(status string) ([]Merge, error) {
	rows, err := s.db.Query("select id from calendar_merges where status = ? order by id", status)
	if err != nil {
		return nil, err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	out := []Merge{}
	for _, id := range ids {
		m, err := s.Get(id)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, nil
}

// Decided is the latest merge for exactly these entries that is pending or turned down,
// so the same question is not asked twice.
func (s *Store) Decided(ids string) (bool, error) {
	var n int
	err := s.db.QueryRow("select count(*) from calendar_merges where ids = ? and status in (?, ?)", ids, Pending, Rejected).Scan(&n)
	return n > 0, err
}

// Busy is the entry ids in pending merges.
func (s *Store) Busy() (map[string]bool, error) {
	ms, err := s.List(Pending)
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, m := range ms {
		for _, e := range m.Plan.Events {
			out[e.ID] = true
		}
	}
	return out, nil
}

func (s *Store) setStatus(id int64, status, note string) error {
	return db.RetryBusy(func() error {
		_, err := s.db.Exec("update calendar_merges set status = ?, note = ?, decided_at = strftime('%Y-%m-%dT%H:%M:%fZ','now') where id = ?", status, note, id)
		return err
	})
}

// Reject turns a pending merge down for good.
func (s *Store) Reject(id int64) error {
	m, err := s.Get(id)
	if err != nil {
		return err
	}
	if m.Status != Pending {
		return fmt.Errorf("merge %d is %s", id, m.Status)
	}
	return s.setStatus(id, Rejected, "")
}

// Propose stores a plan after checking it against the live calendar, and applies it
// right away when every entry is neo's own.
func (s *Store) Propose(ctx context.Context, cal Calendar, p Plan) (Merge, error) {
	if _, err := s.live(ctx, cal, p); err != nil {
		return Merge{}, err
	}
	if seen, err := s.Decided(p.IDs()); err != nil {
		return Merge{}, err
	} else if seen {
		return Merge{}, errors.New("already asked about these entries")
	}
	plan, _ := json.Marshal(p)
	var id int64
	if err := db.RetryBusy(func() error {
		res, err := s.db.Exec("insert into calendar_merges (ids, plan, status) values (?, ?, ?)", p.IDs(), string(plan), Pending)
		if err != nil {
			return err
		}
		id, err = res.LastInsertId()
		return err
	}); err != nil {
		return Merge{}, err
	}
	if p.Auto() {
		return s.Apply(ctx, cal, id)
	}
	return Merge{ID: id, Status: Pending, Plan: p}, nil
}

// live fetches every entry and fails when one changed since the plan was made, so a
// merge never acts on something Hanz or another tool has since edited.
func (s *Store) live(ctx context.Context, cal Calendar, p Plan) (map[string]json.RawMessage, error) {
	snap := map[string]json.RawMessage{}
	var events []google.EventOut
	for _, e := range p.Events {
		raw, err := cal.GetRaw(ctx, e.ID)
		if google.IsGone(err) {
			return nil, fmt.Errorf("%q is gone", e.Summary)
		}
		if err != nil {
			return nil, err
		}
		var ev google.Event
		if err := json.Unmarshal(raw, &ev); err != nil {
			return nil, err
		}
		var status struct {
			Status string `json:"status"`
		}
		_ = json.Unmarshal(raw, &status)
		now := google.ToOut(&ev)
		if status.Status == "cancelled" {
			return nil, fmt.Errorf("%q is gone", e.Summary)
		}
		if now.Updated != e.Updated {
			return nil, fmt.Errorf("%q changed since", e.Summary)
		}
		if now.Neo != e.Neo || now.Recurring != e.Recurring || now.Invited != e.Invited {
			return nil, fmt.Errorf("%q is not what the plan says", e.Summary)
		}
		snap[e.ID] = raw
		events = append(events, now)
	}
	if err := Veto(events); err != nil {
		return nil, err
	}
	return snap, nil
}

// Apply carries out a pending merge: snapshot every entry, patch the kept one, delete
// the rest.
func (s *Store) Apply(ctx context.Context, cal Calendar, id int64) (Merge, error) {
	m, err := s.Get(id)
	if err != nil {
		return m, err
	}
	if m.Status != Pending {
		return m, fmt.Errorf("merge %d is %s", id, m.Status)
	}
	p := m.Plan
	snap, err := s.live(ctx, cal, p)
	if err != nil {
		m.Status, m.Note = Stale, err.Error()
		return m, s.setStatus(id, Stale, err.Error())
	}
	raw, _ := json.Marshal(snap)
	if err := db.RetryBusy(func() error {
		_, err := s.db.Exec("update calendar_merges set snapshot = ? where id = ?", string(raw), id)
		return err
	}); err != nil {
		return m, err
	}
	desc, loc := p.Description, p.Location
	if _, err := cal.Update(ctx, p.Keep, google.EventPatch{Summary: &p.Summary, Start: &p.Start, End: &p.End,
		Description: &desc, Location: &loc, ReminderMinutes: p.Reminders, Aliases: append([]string{}, p.Keys()...)}); err != nil {
		return m, err
	}
	for _, e := range p.Removed() {
		if err := cal.Remove(ctx, e.ID); err != nil {
			return m, fmt.Errorf("merge %d half done, %q not deleted: %w", id, e.Summary, err)
		}
		if err := db.RetryBusy(func() error {
			_, err := s.db.Exec("insert or ignore into calendar_merged_away (fingerprint, event_id, merge_id) values (?, ?, ?)", Fingerprint(e), e.ID, id)
			return err
		}); err != nil {
			return m, err
		}
	}
	m.Status = Applied
	return m, s.setStatus(id, Applied, "")
}

// Undo puts every entry back as it was before the merge.
func (s *Store) Undo(ctx context.Context, cal Calendar, id int64) (Merge, error) {
	m, err := s.Get(id)
	if err != nil {
		return m, err
	}
	if m.Status != Applied {
		return m, fmt.Errorf("merge %d is %s", id, m.Status)
	}
	var raw sql.NullString
	if err := s.db.QueryRow("select snapshot from calendar_merges where id = ?", id).Scan(&raw); err != nil {
		return m, err
	}
	snap := map[string]json.RawMessage{}
	if err := json.Unmarshal([]byte(raw.String), &snap); err != nil {
		return m, err
	}
	for _, e := range m.Plan.Events {
		if err := cal.Restore(ctx, e.ID, snap[e.ID]); err != nil {
			return m, fmt.Errorf("could not restore %q: %w", e.Summary, err)
		}
	}
	if err := db.RetryBusy(func() error {
		_, err := s.db.Exec("delete from calendar_merged_away where merge_id = ?", id)
		return err
	}); err != nil {
		return m, err
	}
	m.Status = Undone
	return m, s.setStatus(id, Undone, "")
}

// Reappeared is entries that match one merged away under a new id and were not
// reported yet; marking them reported is the caller's job (MarkReported).
func (s *Store) Reappeared(events []google.EventOut) ([]google.EventOut, error) {
	var out []google.EventOut
	for _, e := range events {
		var n int
		if err := s.db.QueryRow("select count(*) from calendar_merged_away where fingerprint = ? and event_id != ? and reported_at is null", Fingerprint(e), e.ID).Scan(&n); err != nil {
			return nil, err
		}
		if n > 0 {
			out = append(out, e)
		}
	}
	return out, nil
}

// Returned is whether an entry matches one merged away, reported or not.
func (s *Store) Returned(e google.EventOut) (bool, error) {
	var n int
	err := s.db.QueryRow("select count(*) from calendar_merged_away where fingerprint = ? and event_id != ?", Fingerprint(e), e.ID).Scan(&n)
	return n > 0, err
}

// MarkReported stops an entry that came back from being reported again.
func (s *Store) MarkReported(e google.EventOut) error {
	return db.RetryBusy(func() error {
		_, err := s.db.Exec("update calendar_merged_away set reported_at = strftime('%Y-%m-%dT%H:%M:%fZ','now') where fingerprint = ?", Fingerprint(e))
		return err
	})
}

// Verdict is a cached model answer for a group of entries.
func (s *Store) Verdict(sig string) (string, bool, error) {
	var a string
	err := s.db.QueryRow("select answer from calendar_dedupe_verdicts where sig = ?", sig).Scan(&a)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	return a, err == nil, err
}

// SaveVerdict caches a model answer.
func (s *Store) SaveVerdict(sig, answer string) error {
	return db.RetryBusy(func() error {
		_, err := s.db.Exec("insert or replace into calendar_dedupe_verdicts (sig, answer) values (?, ?)", sig, answer)
		return err
	})
}
