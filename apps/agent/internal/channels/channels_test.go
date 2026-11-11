package channels

import (
	"fmt"
	"reflect"
	"testing"

	"github.com/hanzpo/neopoke/apps/agent/internal/db"
)

type fakeSettings map[string]string

func (f fakeSettings) String(k string) string { return f[k] }
func (f fakeSettings) Set(k string, v any) (any, error) {
	f[k] = fmt.Sprint(v)
	return v, nil
}

func TestEnsureChannels(t *testing.T) {
	d, err := db.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	store, err := New(d)
	if err != nil {
		t.Fatal(err)
	}
	settings := fakeSettings{"swejobs.room": "!jobs", "school.room": "!main"}
	var made []string
	create := func(name, _ string) (string, error) {
		made = append(made, name)
		return fmt.Sprintf("!new-%d", len(made)), nil
	}
	if err := Ensure(store, settings, "!main", create); err != nil {
		t.Fatal(err)
	}
	list, _ := store.List()
	var got [][3]string
	for _, c := range list {
		got = append(got, [3]string{c.Kind, c.RoomID, c.Name})
	}
	want := [][3]string{{"main", "!main", "neo"}, {"inbox", "!new-1", "Inbox"}, {"school", "!new-2", "School"}, {"errors", "!new-3", "Errors"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatal(got)
	}
	// School was posting into main, so it got a room of its own; the recipes now point at them.
	if !reflect.DeepEqual(made, []string{"Inbox", "School", "Errors"}) || settings["inbox.room"] != "!new-1" || settings["school.room"] != "!new-2" || settings["errors.room"] != "!new-3" {
		t.Fatal(made, settings)
	}
	store.Add("cycle", "!old-cycle", "Cycle", 9)
	if err := Ensure(store, settings, "!main", create); err != nil || len(made) != 3 {
		t.Fatal("a second boot creates nothing")
	}
	if c, _ := store.ByKind("cycle"); c != nil {
		t.Fatal("a retired channel stayed")
	}
	if ok, _ := store.SetMuted("!new-1", true); !ok {
		t.Fatal("mute")
	}
	if c, _ := store.Get("!new-1"); c == nil || c.Muted != 1 {
		t.Fatal(c)
	}
	if ok, _ := store.SetMuted("!elsewhere", true); ok {
		t.Fatal("unknown room")
	}
	if c, _ := store.ByKind("nope"); c != nil {
		t.Fatal("missing kind")
	}
}

func TestAddRepointsKind(t *testing.T) {
	d, _ := db.Open(":memory:")
	defer d.Close()
	store, _ := New(d)
	store.Add("main", "!a", "neo", 0)
	store.Add("main", "!b", "ignored", 5)
	c, _ := store.ByKind("main")
	if c.RoomID != "!b" || c.Name != "neo" || c.Position != 0 {
		t.Fatal(c)
	}
	// no main room: nothing registered for main
	d2, _ := db.Open(":memory:")
	defer d2.Close()
	s2, _ := New(d2)
	n := 0
	Ensure(s2, fakeSettings{}, "", func(string, string) (string, error) { n++; return fmt.Sprint("!", n), nil })
	if c, _ := s2.ByKind("main"); c != nil || n != 3 {
		t.Fatal(c, n)
	}
}
