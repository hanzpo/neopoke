package devices

import (
	"database/sql"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/hanzpo/neopoke/apps/agent/internal/db"
)

func open(t *testing.T) (*sql.DB, *Store) {
	d, err := db.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	s, err := New(d)
	if err != nil {
		t.Fatal(err)
	}
	return d, s
}

func TestPairVerifyRevoke(t *testing.T) {
	d, s := open(t)
	p, err := s.Pair("iPhone")
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`^dev_[A-Za-z0-9_-]{43}$`).MatchString(p.Token) {
		t.Fatal(p.Token)
	}
	var stored string
	d.QueryRow("select token_hash from board_devices where id = ?", p.ID).Scan(&stored)
	if stored == p.Token || len(stored) != 64 {
		t.Fatal("only a hash is kept")
	}
	dev, err := s.Verify(p.Token)
	if err != nil || dev == nil || dev.Name != "iPhone" || dev.LastSeen != nil {
		t.Fatal(dev, err)
	}
	list, _ := s.List()
	if len(list) != 1 || list[0].LastSeen == nil || !strings.HasSuffix(*list[0].LastSeen, "Z") {
		t.Fatal("last_seen recorded", list)
	}
	if dev, _ := s.Verify("dev_made_up"); dev != nil {
		t.Fatal("made up")
	}
	if dev, _ := s.Verify("not-a-device"); dev != nil {
		t.Fatal("prefix")
	}
	if ok, _ := s.Revoke(p.ID); !ok {
		t.Fatal("revoke")
	}
	if dev, _ := s.Verify(p.Token); dev != nil {
		t.Fatal("revoked")
	}
	if ok, _ := s.Revoke(999); ok {
		t.Fatal("no such device")
	}
}

func TestPairNames(t *testing.T) {
	_, s := open(t)
	s.Pair("")
	s.Pair(strings.Repeat("n", 100))
	list, _ := s.List()
	if list[0].Name != strings.Repeat("n", 80) || list[1].Name != "device" {
		t.Fatal(list)
	}
}

func TestPushTokens(t *testing.T) {
	_, s := open(t)
	phone, _ := s.Pair("iPhone")
	old, _ := s.Pair("old iPhone")
	tok := strings.Repeat("ab", 32)
	s.SetPush(old.ID, tok, true)
	s.SetPush(phone.ID, tok, true)
	got, _ := s.PushTargets()
	if !reflect.DeepEqual(got, []PushTarget{{ID: phone.ID, Token: tok, Sandbox: true}}) {
		t.Fatal("a reused token moves to the new device", got)
	}
	s.SetPush(old.ID, "cd", false)
	got, _ = s.PushTargets()
	if len(got) != 2 || got[1].Sandbox {
		t.Fatal(got)
	}
	s.ClearPush(tok)
	s.Revoke(old.ID)
	got, _ = s.PushTargets()
	if len(got) != 0 {
		t.Fatal(got)
	}
}

func TestMigratesOldTable(t *testing.T) {
	d, err := db.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	d.Exec(`create table board_devices (id integer primary key autoincrement, name text not null, token_hash text not null unique,
		created_at text not null default (strftime('%Y-%m-%dT%H:%M:%fZ','now')), last_seen text, revoked integer not null default 0)`)
	if _, err := New(d); err != nil {
		t.Fatal(err)
	}
	if _, err := New(d); err != nil {
		t.Fatal("second open", err)
	}
	var n int
	d.QueryRow("select count(*) from pragma_table_info('board_devices') where name in ('push_token','push_env')").Scan(&n)
	if n != 2 {
		t.Fatal(n)
	}
}
