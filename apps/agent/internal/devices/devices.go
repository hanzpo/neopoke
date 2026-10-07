// Package devices holds long-lived tokens for Hanz's own devices (the iOS app). A
// device is paired from the board while signed in with Google; afterwards it presents
// its token instead of a Google ID token. Only a hash is stored, and any device can be
// revoked.
package devices

import (
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"strings"

	"github.com/hanzpo/neopoke/apps/agent/internal/tasks"
)

// Device is a paired device as the board lists it.
type Device struct {
	ID        int64   `json:"id"`
	Name      string  `json:"name"`
	CreatedAt string  `json:"created_at"`
	LastSeen  *string `json:"last_seen"`
	Revoked   int     `json:"revoked"`
}

// Paired is a new device and its token (shown once).
type Paired struct {
	ID    int64  `json:"id"`
	Token string `json:"token"`
}

// PushTarget is where to reach a device with APNs.
type PushTarget struct {
	ID    int64  `json:"id"`
	Token string `json:"token"`
	// Sandbox is true for development (Xcode) builds, whose tokens only the sandbox host accepts.
	Sandbox bool `json:"sandbox"`
}

// Prefix starts every device token.
const Prefix = "dev_"

func hash(token string) string {
	h := sha256.Sum256([]byte(token))
	return hex.EncodeToString(h[:])
}

// Store is the board_devices table.
type Store struct{ db *sql.DB }

// New creates the table and adds the push columns to older databases.
func New(d *sql.DB) (*Store, error) {
	if _, err := d.Exec(`
      create table if not exists board_devices (
        id integer primary key autoincrement,
        name text not null,
        token_hash text not null unique,
        created_at text not null default (strftime('%Y-%m-%dT%H:%M:%fZ','now')),
        last_seen text,
        revoked integer not null default 0
      );
    `); err != nil {
		return nil, err
	}
	// Added for push notifications; older databases get the columns on start.
	rows, err := d.Query("pragma table_info(board_devices)")
	if err != nil {
		return nil, err
	}
	have := map[string]bool{}
	for rows.Next() {
		var (
			cid     int
			name    string
			typ     string
			notnull int
			dflt    sql.NullString
			pk      int
		)
		if err := rows.Scan(&cid, &name, &typ, &notnull, &dflt, &pk); err != nil {
			rows.Close()
			return nil, err
		}
		have[name] = true
	}
	rows.Close()
	if !have["push_token"] {
		if _, err := d.Exec("alter table board_devices add column push_token text"); err != nil {
			return nil, err
		}
	}
	if !have["push_env"] {
		if _, err := d.Exec("alter table board_devices add column push_env text"); err != nil {
			return nil, err
		}
	}
	return &Store{db: d}, nil
}

// Pair mints a new device token. It is returned once; only its hash is kept.
func (s *Store) Pair(name string) (*Paired, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return nil, err
	}
	token := Prefix + base64.RawURLEncoding.EncodeToString(b)
	if name = tasks.SliceUTF16(name, 80); name == "" {
		name = "device"
	}
	var id int64
	if err := s.db.QueryRow("insert into board_devices (name, token_hash) values (?, ?) returning id", name, hash(token)).Scan(&id); err != nil {
		return nil, err
	}
	return &Paired{ID: id, Token: token}, nil
}

// Verify is the device a token belongs to, if it is live (nil otherwise); it records
// when it was last used. The returned row is as it was before that update.
func (s *Store) Verify(token string) (*Device, error) {
	if !strings.HasPrefix(token, Prefix) {
		return nil, nil
	}
	var d Device
	err := s.db.QueryRow("select id, name, created_at, last_seen, revoked from board_devices where token_hash = ? and revoked = 0", hash(token)).
		Scan(&d.ID, &d.Name, &d.CreatedAt, &d.LastSeen, &d.Revoked)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if _, err := s.db.Exec("update board_devices set last_seen = strftime('%Y-%m-%dT%H:%M:%fZ','now') where id = ?", d.ID); err != nil {
		return nil, err
	}
	return &d, nil
}

// SetPush records where to reach a device with APNs; sandbox for development (Xcode) builds.
func (s *Store) SetPush(id int64, token string, sandbox bool) error {
	// A reinstall can hand the same APNs token to a newly paired device.
	if _, err := s.db.Exec("update board_devices set push_token = null where push_token = ? and id != ?", token, id); err != nil {
		return err
	}
	env := "production"
	if sandbox {
		env = "sandbox"
	}
	_, err := s.db.Exec("update board_devices set push_token = ?, push_env = ? where id = ?", token, env, id)
	return err
}

// ClearPush forgets a token APNs said is dead (app deleted, or a token from the wrong environment).
func (s *Store) ClearPush(token string) error {
	_, err := s.db.Exec("update board_devices set push_token = null where push_token = ?", token)
	return err
}

// PushTargets are the live devices that can receive pushes.
func (s *Store) PushTargets() ([]PushTarget, error) {
	rows, err := s.db.Query("select id, push_token, push_env from board_devices where revoked = 0 and push_token is not null")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PushTarget{}
	for rows.Next() {
		var t PushTarget
		var env sql.NullString
		if err := rows.Scan(&t.ID, &t.Token, &env); err != nil {
			return nil, err
		}
		t.Sandbox = env.Valid && env.String == "sandbox"
		out = append(out, t)
	}
	return out, rows.Err()
}

// List is every device, newest first.
func (s *Store) List() ([]Device, error) {
	rows, err := s.db.Query("select id, name, created_at, last_seen, revoked from board_devices order by id desc")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Device{}
	for rows.Next() {
		var d Device
		if err := rows.Scan(&d.ID, &d.Name, &d.CreatedAt, &d.LastSeen, &d.Revoked); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// Revoke kills a device's token; false when there is no such device.
func (s *Store) Revoke(id int64) (bool, error) {
	r, err := s.db.Exec("update board_devices set revoked = 1 where id = ?", id)
	if err != nil {
		return false, err
	}
	n, err := r.RowsAffected()
	return n > 0, err
}
