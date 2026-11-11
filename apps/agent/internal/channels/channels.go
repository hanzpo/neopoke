// Package channels records the Matrix rooms the apps show as conversations. Each room
// is already its own neo session with its own history; this records which rooms those
// are, what to call them, and whether they notify. The main channel is neo itself; the
// others are where recipes post (swejobs, triage, D2L) and where errors and their fix
// tasks go, and neo answers in them with that room's context.
package channels

import (
	"database/sql"
	"errors"
	"strings"
)

// Channel is one row of the channels table.
type Channel struct {
	RoomID   string `json:"room_id"`
	Name     string `json:"name"`
	Kind     string `json:"kind"`
	Muted    int    `json:"muted"`
	Position int    `json:"position"`
}

// Spec is a specialised channel: the setting each recipe reads its room from, and how to show it.
type Spec struct {
	Kind, Name, Setting, Topic string
}

// Channels are the specialised channels, in display order.
var Channels = []Spec{
	{Kind: "inbox", Name: "Inbox", Setting: "inbox.room", Topic: "Email that needs you now"},
	{Kind: "school", Name: "School", Setting: "school.room", Topic: "D2L deadlines and coursework"},
	{Kind: "errors", Name: "Errors", Setting: "errors.room", Topic: "What broke, and the agents fixing it"},
}

// Store is the channels table.
type Store struct{ db *sql.DB }

// New creates the table if needed.
func New(d *sql.DB) (*Store, error) {
	_, err := d.Exec(`
      create table if not exists channels (
        room_id text primary key,
        name text not null,
        kind text not null unique,
        muted integer not null default 0,
        position integer not null default 0
      );
    `)
	if err != nil {
		return nil, err
	}
	return &Store{db: d}, nil
}

const cols = "room_id, name, kind, muted, position"

func scan(row interface{ Scan(...any) error }) (*Channel, error) {
	var c Channel
	if err := row.Scan(&c.RoomID, &c.Name, &c.Kind, &c.Muted, &c.Position); err != nil {
		return nil, err
	}
	return &c, nil
}

// List is every channel in display order.
func (s *Store) List() ([]Channel, error) {
	rows, err := s.db.Query("select " + cols + " from channels order by position, rowid")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Channel{}
	for rows.Next() {
		c, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *c)
	}
	return out, rows.Err()
}

func (s *Store) one(where string, arg string) (*Channel, error) {
	c, err := scan(s.db.QueryRow("select "+cols+" from channels where "+where+" = ?", arg))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return c, err
}

// Get is the channel for a room, or nil.
func (s *Store) Get(roomID string) (*Channel, error) { return s.one("room_id", roomID) }

// ByKind is the channel of a kind, or nil.
func (s *Store) ByKind(kind string) (*Channel, error) { return s.one("kind", kind) }

// Add registers a channel; an existing kind is pointed at the new room.
func (s *Store) Add(kind, roomID, name string, position int) error {
	_, err := s.db.Exec("insert into channels (room_id, name, kind, position) values (?, ?, ?, ?) on conflict(kind) do update set room_id = excluded.room_id",
		roomID, name, kind, position)
	return err
}

// SetMuted mutes or unmutes a room; false when no channel has that room.
func (s *Store) SetMuted(roomID string, muted bool) (bool, error) {
	m := 0
	if muted {
		m = 1
	}
	r, err := s.db.Exec("update channels set muted = ? where room_id = ?", m, roomID)
	if err != nil {
		return false, err
	}
	n, err := r.RowsAffected()
	return n > 0, err
}

// Settings is the slice of the settings store EnsureChannels needs.
type Settings interface {
	String(key string) string
	Set(key string, raw any) (any, error)
}

// Ensure gives every channel a room: registers the main one and any a recipe already
// posts to, creates the rest (createRoom should invite Hanz), and points the recipes'
// settings at them. Idempotent.
func Ensure(store *Store, settings Settings, mainRoom string, createRoom func(name, topic string) (string, error)) error {
	if mainRoom != "" {
		main, err := store.ByKind("main")
		if err != nil {
			return err
		}
		if main == nil {
			if err := store.Add("main", mainRoom, "neo", 0); err != nil {
				return err
			}
		}
	}
	// Channels no longer in the list (cycle and swejobs moved to their own pages) are
	// dropped, so the chat stops showing them.
	keep := []any{"main"}
	for _, c := range Channels {
		keep = append(keep, c.Kind)
	}
	if _, err := store.db.Exec("delete from channels where kind not in (?"+strings.Repeat(", ?", len(keep)-1)+")", keep...); err != nil {
		return err
	}
	for i, c := range Channels {
		have, err := store.ByKind(c.Kind)
		if err != nil {
			return err
		}
		if have != nil {
			continue
		}
		room := settings.String(c.Setting)
		// A recipe still posting into another channel's room (usually main) gets a room of its own.
		taken := false
		if room != "" {
			ch, err := store.Get(room)
			if err != nil {
				return err
			}
			taken = ch != nil
		}
		if room == "" || taken {
			if room, err = createRoom(c.Name, c.Topic); err != nil {
				return err
			}
			if _, err := settings.Set(c.Setting, room); err != nil {
				return err
			}
		}
		if err := store.Add(c.Kind, room, c.Name, i+1); err != nil {
			return err
		}
	}
	return nil
}
