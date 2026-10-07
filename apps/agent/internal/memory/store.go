// Package memory holds facts about Hanz (SQLite + FTS5) and the Jev-driven
// policy that decides what to remember, what replaces what, and what to recall.
package memory

import (
	"database/sql"
	"log"
	"time"

	"github.com/hanzpo/neopoke/apps/agent/internal/db"
	"github.com/hanzpo/neopoke/apps/agent/internal/fts"
)

// Kinds of fact.
const (
	Preference = "preference"
	KindFact   = "fact"
	Goal       = "goal"
	Ephemeral  = "ephemeral"
)

// Fact is one row of the facts table. JSON field names are the column names.
type Fact struct {
	ID   int64  `json:"id"`
	Text string `json:"text"`
	Kind string `json:"kind"`
	// Source is "auto", "tool", a room id etc.
	Source       string  `json:"source"`
	CreatedAt    string  `json:"created_at"`
	SupersededBy *int64  `json:"superseded_by"`
	RetiredAt    *string `json:"retired_at"`
	ExpiresAt    *string `json:"expires_at"`
}

const factColumns = "id, text, kind, source, created_at, superseded_by, retired_at, expires_at"

// liveWhere is the "not superseded, not retired, not expired" filter.
const liveWhere = "superseded_by is null and retired_at is null and (expires_at is null or expires_at > strftime('%Y-%m-%dT%H:%M:%fZ','now'))"

// Store is the facts table. Superseding keeps history: an old fact is never
// deleted, it points at the fact that replaced it.
type Store struct{ db *sql.DB }

// NewStore creates the facts table, its FTS index and triggers.
func NewStore(d *sql.DB) (*Store, error) {
	err := db.RetryBusy(func() error {
		_, err := d.Exec(`
      create table if not exists facts (
        id integer primary key autoincrement,
        text text not null,
        kind text not null,
        source text not null default 'auto',
        created_at text not null default (strftime('%Y-%m-%dT%H:%M:%fZ','now')),
        superseded_by integer references facts(id),
        retired_at text,
        expires_at text
      );
      create virtual table if not exists facts_fts using fts5(text, content='facts', content_rowid='id');
      create trigger if not exists facts_ai after insert on facts begin
        insert into facts_fts(rowid, text) values (new.id, new.text);
      end;
      create trigger if not exists facts_ad after delete on facts begin
        insert into facts_fts(facts_fts, rowid, text) values ('delete', old.id, old.text);
      end;
    `)
		return err
	})
	if err != nil {
		return nil, err
	}
	return &Store{db: d}, nil
}

type scanner interface{ Scan(dest ...any) error }

func scanFact(r scanner) (*Fact, error) {
	var f Fact
	if err := r.Scan(&f.ID, &f.Text, &f.Kind, &f.Source, &f.CreatedAt, &f.SupersededBy, &f.RetiredAt, &f.ExpiresAt); err != nil {
		return nil, err
	}
	return &f, nil
}

func (s *Store) many(query string, args ...any) []*Fact {
	out := []*Fact{}
	rows, err := s.db.Query(query, args...)
	if err != nil {
		log.Printf("[memory] query error: %v", err)
		return out
	}
	defer rows.Close()
	for rows.Next() {
		if f, err := scanFact(rows); err == nil {
			out = append(out, f)
		}
	}
	return out
}

// Insert stores a fact. ttlDays > 0 sets an expiry that many days out.
func (s *Store) Insert(text, kind, source string, ttlDays float64) (*Fact, error) {
	if source == "" {
		source = "auto"
	}
	var expires any
	if ttlDays != 0 {
		expires = db.ISO(time.Now().Add(time.Duration(ttlDays * float64(24*time.Hour))))
	}
	return scanFact(s.db.QueryRow("insert into facts (text, kind, source, expires_at) values (?, ?, ?, ?) returning "+factColumns,
		jsTrim(text), kind, source, expires))
}

// Get returns a fact by id, nil if none.
func (s *Store) Get(id int64) *Fact {
	f, err := scanFact(s.db.QueryRow("select "+factColumns+" from facts where id = ?", id))
	if err != nil {
		return nil
	}
	return f
}

// Supersede points oldID at newID, unless it was already superseded.
func (s *Store) Supersede(oldID, newID int64) error {
	_, err := s.db.Exec("update facts set superseded_by = ? where id = ? and superseded_by is null", newID, oldID)
	return err
}

// Forget retires a fact without a replacement. History is kept.
func (s *Store) Forget(id int64) bool {
	r, err := s.db.Exec("update facts set retired_at = strftime('%Y-%m-%dT%H:%M:%fZ','now') where id = ? and superseded_by is null and retired_at is null", id)
	if err != nil {
		return false
	}
	n, _ := r.RowsAffected()
	return n > 0
}

// Live returns live facts only (not superseded, retired or expired), newest first.
func (s *Store) Live(limit int) []*Fact {
	return s.many("select "+factColumns+" from facts where "+liveWhere+" order by id desc limit ?", limit)
}

// Count is the number of live facts.
func (s *Store) Count() int {
	var c int
	_ = s.db.QueryRow("select count(*) as c from facts where " + liveWhere).Scan(&c)
	return c
}

// Search returns full-text candidates for a free-text query, best bm25 first.
// Tolerant: builds an OR query from the query's words.
func (s *Store) Search(query string, limit int) []*Fact {
	match := fts.Query(query, 12)
	if match == "" {
		return []*Fact{}
	}
	return s.many(`select f.id, f.text, f.kind, f.source, f.created_at, f.superseded_by, f.retired_at, f.expires_at
         from facts_fts s join facts f on f.id = s.rowid
         where facts_fts match ? and f.superseded_by is null and f.retired_at is null
           and (f.expires_at is null or f.expires_at > strftime('%Y-%m-%dT%H:%M:%fZ','now'))
         order by bm25(facts_fts) limit ?`, match, limit)
}
