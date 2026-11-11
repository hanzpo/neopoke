package fsm

import (
	"database/sql"
	"errors"
	"testing"

	"github.com/hanzpo/neopoke/apps/agent/internal/db"
)

var lamp = Machine{
	Table: "lamps", Column: "state", Stamp: "state_at", Log: "lamp_moves",
	Moves: map[string][]string{"off": {"on", "broken"}, "on": {"off", "broken"}},
}

func open(t *testing.T) *sql.DB {
	d, err := db.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	if _, err := d.Exec("create table lamps (id integer primary key, state text not null, state_at text, watts integer)"); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(lamp.Schema()); err != nil {
		t.Fatal(err)
	}
	d.Exec("insert into lamps (id, state) values (1, 'off')")
	return d
}

func TestMoveFollowsTheMachineAndLogs(t *testing.T) {
	d := open(t)
	if _, err := lamp.Move(d, 1, "on", "switched", map[string]any{"watts": 60}); err != nil {
		t.Fatal(err)
	}
	var state string
	var watts int
	var at sql.NullString
	d.QueryRow("select state, watts, state_at from lamps where id = 1").Scan(&state, &watts, &at)
	if state != "on" || watts != 60 || !at.Valid {
		t.Fatalf("%s %d %v", state, watts, at)
	}
	if _, err := lamp.Move(d, 1, "broken", "", nil); err != nil {
		t.Fatal(err)
	}
	var e ErrMove
	if _, err := lamp.Move(d, 1, "on", "", nil); !errors.As(err, &e) || e.From != "broken" {
		t.Fatalf("moved out of a terminal state: %v", err)
	}
	if _, err := lamp.Move(d, 9, "on", "", nil); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("missing row: %v", err)
	}
	var n int
	d.QueryRow("select count(*) from lamp_moves where subject = 1").Scan(&n)
	if n != 2 {
		t.Fatalf("logged %d moves", n)
	}
}

func TestCheckFindsStrandedStates(t *testing.T) {
	if err := lamp.Check("broken"); err != nil {
		t.Fatal(err)
	}
	if err := lamp.Check(); err == nil {
		t.Fatal("broken has no moves and wasn't listed as terminal")
	}
	if got := lamp.From("broken"); len(got) != 2 {
		t.Fatalf("From = %v", got)
	}
}

func TestPath(t *testing.T) {
	m := Machine{Moves: map[string][]string{"a": {"b", "x"}, "b": {"c"}, "x": {"c"}, "c": {}}}
	if got := m.Path("a", "c", "x"); len(got) != 2 || got[0] != "b" || got[1] != "c" {
		t.Fatalf("%v", got)
	}
	if m.Path("c", "a") != nil {
		t.Fatal("backwards path")
	}
	if got := m.Path("a", "a"); got == nil || len(got) != 0 {
		t.Fatal("same state")
	}
}
