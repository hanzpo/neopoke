// Package history is episodic memory: every conversation turn, durable and
// searchable. It complements facts (lossy, semantic) with the raw record (exact, dated).
package history

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"log"
	"math"
	"regexp"

	"github.com/hanzpo/neopoke/apps/agent/internal/db"
	"github.com/hanzpo/neopoke/apps/agent/internal/fts"
)

// Turn roles.
const (
	User      = "user"
	Assistant = "assistant"
	System    = "system"
	Worker    = "worker"
)

// Turn is one row of the turns table. JSON field names are the column names.
type Turn struct {
	ID     int64  `json:"id"`
	RoomID string `json:"room_id"`
	// Thread is per pi session; it resets with the thread.
	Thread string `json:"thread"`
	Role   string `json:"role"`
	Text   string `json:"text"`
	TaskID *int64 `json:"task_id"`
	// Media is a JSON array of chat-media ids for pictures sent with the turn.
	Media *string `json:"media"`
	TS    string  `json:"ts"`
}

// Hit is a search hit with neighbouring turns from the same thread for context.
type Hit struct {
	Turn
	Before []*Turn `json:"before"`
	After  []*Turn `json:"after"`
}

const columns = "id, room_id, thread, role, text, task_id, media, ts"

// Store is the turns table.
type Store struct{ db *sql.DB }

// NewStore creates the turns table, its FTS index, and adds the media column in place.
func NewStore(d *sql.DB) (*Store, error) {
	err := db.RetryBusy(func() error {
		_, err := d.Exec(`
      create table if not exists turns (
        id integer primary key autoincrement,
        room_id text not null,
        thread text not null,
        role text not null,
        text text not null,
        task_id integer,
        ts text not null default (strftime('%Y-%m-%dT%H:%M:%fZ','now'))
      );
      create index if not exists turns_thread on turns(thread, id);
      create virtual table if not exists turns_fts using fts5(text, content='turns', content_rowid='id');
      create trigger if not exists turns_ai after insert on turns begin
        insert into turns_fts(rowid, text) values (new.id, new.text);
      end;
    `)
		return err
	})
	if err != nil {
		return nil, err
	}
	hasMedia := false
	rows, err := d.Query("pragma table_info(turns)")
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var (
			cid     int
			name    string
			typ     string
			notnull int
			dflt    any
			pk      int
		)
		if err := rows.Scan(&cid, &name, &typ, &notnull, &dflt, &pk); err == nil && name == "media" {
			hasMedia = true
		}
	}
	rows.Close()
	if !hasMedia {
		if err := db.RetryBusy(func() error { _, err := d.Exec("alter table turns add column media text"); return err }); err != nil {
			return nil, err
		}
	}
	return &Store{db: d}, nil
}

type scanner interface{ Scan(dest ...any) error }

func scanTurn(r scanner) (*Turn, error) {
	var t Turn
	if err := r.Scan(&t.ID, &t.RoomID, &t.Thread, &t.Role, &t.Text, &t.TaskID, &t.Media, &t.TS); err != nil {
		return nil, err
	}
	return &t, nil
}

func (s *Store) many(query string, args ...any) []*Turn {
	out := []*Turn{}
	rows, err := s.db.Query(query, args...)
	if err != nil {
		log.Printf("[history] query error: %v", err)
		return out
	}
	defer rows.Close()
	for rows.Next() {
		if t, err := scanTurn(rows); err == nil {
			out = append(out, t)
		}
	}
	return out
}

func reverse(ts []*Turn) []*Turn {
	for i, j := 0, len(ts)-1; i < j; i, j = i+1, j-1 {
		ts[i], ts[j] = ts[j], ts[i]
	}
	return ts
}

// Add records a turn. Text is capped at 8000 characters; taskID 0 and empty
// media are stored as NULL.
func (s *Store) Add(roomID, thread, role, text string, taskID int64, media []string) (*Turn, error) {
	var task, m any
	if taskID != 0 {
		task = taskID
	}
	if len(media) > 0 {
		var b bytes.Buffer
		enc := json.NewEncoder(&b)
		enc.SetEscapeHTML(false)
		_ = enc.Encode(media)
		m = string(bytes.TrimRight(b.Bytes(), "\n"))
	}
	return scanTurn(s.db.QueryRow("insert into turns (room_id, thread, role, text, task_id, media) values (?, ?, ?, ?, ?, ?) returning "+columns,
		roomID, thread, role, sliceUTF16(text, 8000), task, m))
}

// RoomTurns is the conversation in a room as Hanz saw it (his messages and
// neo's), oldest first.
func (s *Store) RoomTurns(roomID string, limit int) []*Turn {
	return reverse(s.many("select "+columns+" from turns where room_id = ? and role in ('user','assistant') order by id desc limit ?", roomID, limit))
}

var tagRe = regexp.MustCompile(`^\[[^\]]+\] `)

// ChatTurns is what the apps show for a room: the conversation plus everything recipes
// and the daemon posted into it (stored as system turns tagged with their source,
// e.g. "[recipe:swejobs] ..." or "[recipe] ..."), tag stripped. The manager's own
// "[system]" prompts stay out: they were never posted. Oldest first.
func (s *Store) ChatTurns(roomID string, limit int) []*Turn {
	return s.ChatTurnsBefore(roomID, 0, limit)
}

// ChatTurnsBefore is ChatTurns ending just before turn id before (0 for the newest).
func (s *Store) ChatTurnsBefore(roomID string, before int64, limit int) []*Turn {
	if before <= 0 {
		before = math.MaxInt64
	}
	rows := reverse(s.many("select "+columns+" from turns where room_id = ? and id < ? and (role in ('user','assistant') or (role = 'system' and text like '[%] %' and text not like '[system]%')) order by id desc limit ?", roomID, before, limit))
	for _, t := range rows {
		if t.Role == System {
			t.Text = tagRe.ReplaceAllString(t.Text, "")
		}
	}
	return rows
}

// ChatSince is Hanz's and neo's messages in every room since ts (ISO), oldest first, capped.
func (s *Store) ChatSince(ts string, limit int) []*Turn {
	return reverse(s.many("select "+columns+" from turns where ts >= ? and role in ('user','assistant') order by id desc limit ?", ts, limit))
}

// LatestUserRoom is the room Hanz last wrote in, for things that need a room to
// report to ("" when none).
func (s *Store) LatestUserRoom() string {
	var room string
	_ = s.db.QueryRow("select room_id from turns where role = 'user' order by id desc limit 1").Scan(&room)
	return room
}

// Count is the number of stored turns.
func (s *Store) Count() int {
	var c int
	_ = s.db.QueryRow("select count(*) as c from turns").Scan(&c)
	return c
}

// Search returns FTS hits, best bm25 first, with up to context neighbour turns
// on each side from the same thread.
func (s *Store) Search(query string, limit, context int) []*Hit {
	out := []*Hit{}
	match := fts.Query(query, 12)
	if match == "" {
		return out
	}
	rows := s.many("select t.id, t.room_id, t.thread, t.role, t.text, t.task_id, t.media, t.ts from turns_fts s join turns t on t.id = s.rowid where turns_fts match ? order by bm25(turns_fts) limit ?", match, limit)
	for _, t := range rows {
		out = append(out, &Hit{
			Turn:   *t,
			Before: reverse(s.many("select "+columns+" from turns where thread = ? and id < ? order by id desc limit ?", t.Thread, t.ID, context)),
			After:  s.many("select "+columns+" from turns where thread = ? and id > ? order by id asc limit ?", t.Thread, t.ID, context),
		})
	}
	return out
}
