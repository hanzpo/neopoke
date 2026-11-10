package settings

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/hanzpo/neopoke/apps/agent/internal/db"
)

func open(t *testing.T) *Store {
	d, err := db.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	s, err := New(d)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestDefaultsSetResetList(t *testing.T) {
	s := open(t)
	if s.Number("d2l.remind_hours") != 36 {
		t.Fatal("default")
	}
	if v, err := s.Set("d2l.remind_hours", "48"); err != nil || v != 48.0 {
		t.Fatal(v, err)
	}
	if s.Number("d2l.remind_hours") != 48 {
		t.Fatal("stored")
	}
	if v, _ := s.Set("d2l.courses", "ECON 371, STAT 231,, CS 240"); !reflect.DeepEqual(v, []string{"ECON 371", "STAT 231", "CS 240"}) {
		t.Fatal(v)
	}
	if !reflect.DeepEqual(s.Strings("d2l.courses"), []string{"ECON 371", "STAT 231", "CS 240"}) {
		t.Fatal(s.Strings("d2l.courses"))
	}
	if _, err := s.Set("d2l.remind_hours", "lots"); err == nil || !strings.Contains(err.Error(), "number") {
		t.Fatal(err)
	}
	if _, err := s.Set("workers.max_concurrent", 99.0); err == nil || !strings.Contains(err.Error(), "<= 8") {
		t.Fatal(err)
	}
	s.Set("custom.flag", map[string]any{"any": "thing"})
	list, _ := s.List()
	find := func(k string) Entry {
		for _, e := range list {
			if e.Key == k {
				return e
			}
		}
		t.Fatal("missing", k)
		return Entry{}
	}
	if !find("d2l.remind_hours").Overridden || find("memory.recall_max").Overridden {
		t.Fatal("overridden flags")
	}
	if find("custom.flag").Description != "(not in the catalogue)" {
		t.Fatal("custom")
	}
	b, _ := json.Marshal(find("notify.room"))
	if string(b) != `{"key":"notify.room","value":"","default":"","description":"Matrix room id where recipes post (defaults to the owner DM)","overridden":false,"label":"Notification room","type":"string"}` {
		t.Fatal(string(b))
	}
	b, _ = json.Marshal(find("custom.flag"))
	if string(b) != `{"key":"custom.flag","value":{"any":"thing"},"description":"(not in the catalogue)","overridden":true}` {
		t.Fatal(string(b))
	}
	if ok, _ := s.Reset("d2l.remind_hours"); !ok || s.Number("d2l.remind_hours") != 36 {
		t.Fatal("reset")
	}
}

func TestBooleanCoercion(t *testing.T) {
	s := open(t)
	for in, want := range map[string]bool{"on": true, "No": false, "1": true} {
		v, err := s.Set("brief.enabled", in)
		if err != nil || v != want {
			t.Fatal(in, v, err)
		}
	}
	if _, err := s.Set("brief.enabled", "maybe"); err == nil {
		t.Fatal("accepted maybe")
	}
}

func TestOneOf(t *testing.T) {
	s := open(t)
	if s.String("durable.agent") != "claude" {
		t.Fatal("default")
	}
	if v, err := s.Set("durable.agent", " codex "); err != nil || v != "codex" {
		t.Fatal(v, err)
	}
	if _, err := s.Set("durable.agent", "gemini"); err == nil || !strings.Contains(err.Error(), "claude, codex, opencode") {
		t.Fatal(err)
	}
}

func TestAgentsOfferedIsAListOfKnownAgents(t *testing.T) {
	s := open(t)
	if got := s.Strings("durable.agents"); strings.Join(got, ",") != "claude,opencode" {
		t.Fatalf("default %v", got)
	}
	if v, err := s.Set("durable.agents", []any{"claude", " codex", "claude"}); err != nil || strings.Join(v.([]string), ",") != "claude,codex" {
		t.Fatalf("set = %v, %v", v, err)
	}
	if _, err := s.Set("durable.agents", "claude, gemini"); err == nil || !strings.Contains(err.Error(), "gemini") {
		t.Fatalf("unknown agent accepted: %v", err)
	}
	if _, err := s.Set("durable.agents", []any{}); err == nil {
		t.Fatal("empty list accepted")
	}
	list, _ := s.List()
	for _, e := range list {
		if e.Key == "durable.agents" {
			b, _ := json.Marshal(e)
			if !strings.Contains(string(b), `"label":"Agents offered","type":"string[]","choices":["claude","codex","opencode"]`) {
				t.Fatal(string(b))
			}
		}
	}
}
