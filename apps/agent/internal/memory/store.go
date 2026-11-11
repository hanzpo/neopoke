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
	// BlockID and Note place the fact in Hanz's vault: the line ending ^BlockID in agents/neo/<Note>.md.
	BlockID *string `json:"block_id,omitempty"`
	Note    *string `json:"note,omitempty"`
}

const factColumns = "id, text, kind, source, created_at, superseded_by, retired_at, expires_at, block_id, note"

// currentWhere is "not superseded, not retired": what a line in the notes stands for, expired or not.
const currentWhere = "superseded_by is null and retired_at is null"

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
	cols := map[string]bool{}
	rows, err := d.Query("pragma table_info(facts)")
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var (
			cid, notnull, pk int
			name, typ        string
			dflt             any
		)
		if rows.Scan(&cid, &name, &typ, &notnull, &dflt, &pk) == nil {
			cols[name] = true
		}
	}
	rows.Close()
	for _, c := range []string{"block_id", "note"} {
		if cols[c] {
			continue
		}
		if err := db.RetryBusy(func() error { _, err := d.Exec("alter table facts add column " + c + " text"); return err }); err != nil {
			return nil, err
		}
	}
	if err := db.RetryBusy(func() error {
		_, err := d.Exec("create index if not exists facts_block on facts(block_id)")
		return err
	}); err != nil {
		return nil, err
	}
	return &Store{db: d}, nil
}

type scanner interface{ Scan(dest ...any) error }

func scanFact(r scanner) (*Fact, error) {
	var f Fact
	if err := r.Scan(&f.ID, &f.Text, &f.Kind, &f.Source, &f.CreatedAt, &f.SupersededBy, &f.RetiredAt, &f.ExpiresAt, &f.BlockID, &f.Note); err != nil {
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

// Supersede points oldID at newID, unless it was already superseded or retired: a fact
// ends one way.
func (s *Store) Supersede(oldID, newID int64) error {
	_, err := s.db.Exec("update facts set superseded_by = ? where id = ? and superseded_by is null and retired_at is null", newID, oldID)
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
	return s.many(`select f.id, f.text, f.kind, f.source, f.created_at, f.superseded_by, f.retired_at, f.expires_at, f.block_id, f.note
         from facts_fts s join facts f on f.id = s.rowid
         where facts_fts match ? and f.superseded_by is null and f.retired_at is null
           and (f.expires_at is null or f.expires_at > strftime('%Y-%m-%dT%H:%M:%fZ','now'))
         order by bm25(facts_fts) limit ?`, match, limit)
}

// InsertNoted stores a fact that lives on a line of the notes. expires is an ISO time or nil.
func (s *Store) InsertNoted(text, kind, source string, expires *string, blockID, note string) (*Fact, error) {
	if source == "" {
		source = "auto"
	}
	return scanFact(s.db.QueryRow("insert into facts (text, kind, source, expires_at, block_id, note) values (?, ?, ?, ?, ?, ?) returning "+factColumns,
		jsTrim(text), kind, source, expires, blockID, note))
}

// Place points a fact at its line in the notes.
func (s *Store) Place(id int64, blockID, note, kind string) error {
	_, err := s.db.Exec("update facts set block_id = ?, note = ?, kind = ? where id = ?", blockID, note, kind, id)
	return err
}

// SetExpires changes when a fact expires (nil for never).
func (s *Store) SetExpires(id int64, expires *string) error {
	_, err := s.db.Exec("update facts set expires_at = ? where id = ?", expires, id)
	return err
}

// Noted is every current fact that has a line in the notes, expired ones included.
func (s *Store) Noted() []*Fact {
	return s.many("select " + factColumns + " from facts where block_id is not null and " + currentWhere + " order by id")
}

// ByBlock is the current fact on the line ^blockID, nil if none.
func (s *Store) ByBlock(blockID string) *Fact {
	f, err := scanFact(s.db.QueryRow("select "+factColumns+" from facts where block_id = ? and "+currentWhere+" order by id desc limit 1", blockID))
	if err != nil {
		return nil
	}
	return f
}

// Unnoted is every live fact with no line in the notes yet, newest first.
func (s *Store) Unnoted() []*Fact {
	return s.many("select " + factColumns + " from facts where block_id is null and " + liveWhere + " order by id desc")
}

// Unplace drops every current fact's place in the notes, so they are exported again.
func (s *Store) Unplace() error {
	_, err := s.db.Exec("update facts set block_id = null, note = null where " + currentWhere)
	return err
}
