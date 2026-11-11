package tasks

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/hanzpo/neopoke/apps/agent/internal/db"
)

func newStore(t *testing.T) *Store {
	d, err := db.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	s, err := NewStore(d)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestCreateListTransitionsEvents(t *testing.T) {
	s := newStore(t)
	tk, _ := s.Create("!room", "do the thing", "some context", CreateOptions{})
	if tk.Status != Queued || len(s.List("!room", true)) != 1 || s.NextQueued("").ID != tk.ID {
		t.Fatal("queued")
	}
	s.SetStatus(tk.ID, Running, StatusFields{})
	if s.CountRunning("") != 1 || s.Get(tk.ID).StartedAt == nil {
		t.Fatal("running")
	}
	s.Progress(tk.ID, "using bash")
	if Str(s.Get(tk.ID).Progress) != "using bash" {
		t.Fatal("progress")
	}
	s.SetStatus(tk.ID, Done, StatusFields{Result: "did it"})
	done := s.Get(tk.ID)
	if Str(done.Result) != "did it" || done.FinishedAt == nil || IsActive(done) || len(s.List("!room", true)) != 0 {
		t.Fatal("done")
	}
	var kinds []string
	for _, e := range s.Events(tk.ID, 30) {
		kinds = append(kinds, e.Kind)
	}
	if !reflect.DeepEqual(kinds, []string{"status", "status", "progress", "status"}) {
		t.Fatal(kinds)
	}
}

func TestFailOrphans(t *testing.T) {
	s := newStore(t)
	a, _ := s.Create("!r", "a", "", CreateOptions{})
	b, _ := s.Create("!r", "b", "", CreateOptions{})
	c, _ := s.Create("!r", "c", "", CreateOptions{})
	s.SetStatus(a.ID, Running, StatusFields{})
	s.SetStatus(b.ID, Running, StatusFields{})
	s.SetStatus(b.ID, Blocked, StatusFields{})
	if s.FailOrphans("daemon restarted") != 2 || s.Get(a.ID).Status != Failed || Str(s.Get(b.ID).Error) != "daemon restarted" || s.Get(c.ID).Status != Queued {
		t.Fatal("orphans")
	}
}

func TestLogOrderAndLimit(t *testing.T) {
	s := newStore(t)
	tk, _ := s.Create("!room", "find the due date", "", CreateOptions{})
	s.AppendLog(tk.ID, "user", "text", "find the due date")
	s.AppendLog(tk.ID, "assistant", "tool", `fetch_as_hanz {"url":"x"}`)
	s.AppendLog(tk.ID, "assistant", "text", "Friday.")
	var got [][2]string
	for _, e := range s.Log(tk.ID, 400) {
		got = append(got, [2]string{e.Role, e.Kind})
	}
	if !reflect.DeepEqual(got, [][2]string{{"user", "text"}, {"assistant", "tool"}, {"assistant", "text"}}) {
		t.Fatal(got)
	}
	if s.Log(tk.ID, 1)[0].Text != "Friday." {
		t.Fatal("limit keeps the newest")
	}
}

func TestHiding(t *testing.T) {
	s := newStore(t)
	live, _ := s.Create("!r", "running", "", CreateOptions{})
	s.SetStatus(live.ID, Running, StatusFields{})
	done, _ := s.Create("!r", "done", "", CreateOptions{})
	s.SetStatus(done.ID, Running, StatusFields{})
	s.SetStatus(done.ID, Done, StatusFields{})
	failed, _ := s.Create("!r", "failed", "", CreateOptions{Kind: Durable})
	s.SetStatus(failed.ID, Failed, StatusFields{})
	if s.SetHidden(live.ID, true) || !s.SetHidden(done.ID, true) || s.Get(done.ID).Hidden != 1 || !s.SetHidden(done.ID, false) {
		t.Fatal("set hidden")
	}
	if s.HideFinished(Durable) != 1 || s.Get(failed.ID).Hidden != 1 || s.Get(done.ID).Hidden != 0 || s.HideFinished("") != 1 {
		t.Fatal("hide finished")
	}
}

func TestClaudeSessionColumnIsRenamed(t *testing.T) {
	d, err := db.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	if _, err := d.Exec(`create table tasks (id integer primary key autoincrement, room_id text not null, goal text not null, context text, status text not null default 'queued', created_at text, started_at text, finished_at text, result text, error text, progress text, kind text not null default 'durable', claude_session text);
		insert into tasks (room_id, goal, claude_session) values ('!r', 'old', 'sess-1')`); err != nil {
		t.Fatal(err)
	}
	s, err := NewStore(d)
	if err != nil {
		t.Fatal(err)
	}
	old := s.Get(1)
	if Str(old.AgentSession) != "sess-1" || old.Agent != nil || AgentOf(old).ID() != AgentClaude {
		t.Fatalf("%+v", old)
	}
}

func TestDurableDefaultsAndJSON(t *testing.T) {
	s := newStore(t)
	tk, _ := s.Create("!r", "build it", "", CreateOptions{Kind: Durable})
	if Str(tk.Host) != "ec2" || Str(tk.Agent) != AgentClaude || s.Events(tk.ID, 1)[0].Text != "queued (durable, ec2, claude)" {
		t.Fatal("durable host")
	}
	other := newStore(t)
	cx, _ := other.Create("!r", "g", "", CreateOptions{Kind: Durable, Agent: AgentCodex})
	if Str(cx.Agent) != AgentCodex || AgentName(cx) != "Codex" {
		t.Fatal("codex", Str(cx.Agent))
	}
	if _, err := other.Create("!r", "g", "", CreateOptions{Kind: Durable, Agent: "gemini"}); err == nil || !strings.Contains(err.Error(), "claude, codex, opencode") {
		t.Fatal(err)
	}
	if q, _ := other.Create("!r", "g", "", CreateOptions{Agent: AgentCodex}); q.Agent != nil || AgentName(q) != "" {
		t.Fatal("quick jobs have no agent")
	}
	window := "window:01a0001"
	s.SetDurable(tk.ID, DurableFields{Window: &window})
	if Str(s.Get(tk.ID).Window) != window || len(s.LiveDurable()) != 0 {
		t.Fatal("window")
	}
	b, _ := json.Marshal(s.Get(tk.ID))
	for _, want := range []string{`"room_id":"!r"`, `"context":null`, `"hidden":0`, `"kind":"durable"`, `"window":"window:01a0001"`} {
		if !strings.Contains(string(b), want) {
			t.Fatal(want, string(b))
		}
	}
	s.SetTitle(tk.ID, "first", true)
	s.SetTitle(tk.ID, "second", true)
	if Str(s.Get(tk.ID).Title) != "first" || len(s.Untitled(10)) != 0 {
		t.Fatal("title")
	}
}

func TestLifecycleKeepsFinalStatuses(t *testing.T) {
	if err := Lifecycles[Durable].Check(Done, Failed); err != nil {
		t.Fatal(err)
	}
	if err := Lifecycles[Ephemeral].Check(Done, Failed, Stopped); err != nil {
		t.Fatal(err)
	}
	s := newStore(t)
	task, _ := s.Create("!r", "g", "", CreateOptions{Kind: Durable})
	if !s.SetStatus(task.ID, Running, StatusFields{}) || !s.SetStatus(task.ID, Stopped, StatusFields{}) {
		t.Fatal("ordinary moves refused")
	}
	if !s.SetStatus(task.ID, Running, StatusFields{}) {
		t.Fatal("a message should restart a stopped task")
	}
	s.SetStatus(task.ID, Done, StatusFields{})
	if s.SetStatus(task.ID, Awaiting, StatusFields{Result: "late"}) {
		t.Fatal("a late hook revived a finished task")
	}
	if got := s.Get(task.ID); got.Status != Done || Str(got.Result) == "late" {
		t.Fatalf("status %s result %q", got.Status, Str(got.Result))
	}
}

func TestQuickJobStopIsFinal(t *testing.T) {
	s := newStore(t)
	task, _ := s.Create("!r", "g", "", CreateOptions{})
	if !s.SetStatus(task.ID, Stopped, StatusFields{}) {
		t.Fatal("a queued job should stop")
	}
	if s.Move(task.ID, Running, StatusFields{}, Queued) || s.SetStatus(task.ID, Running, StatusFields{}) || s.SetStatus(task.ID, Failed, StatusFields{}) {
		t.Fatal("a stopped quick job started or failed again")
	}
}

func TestMoveIsCompareAndSet(t *testing.T) {
	s := newStore(t)
	task, _ := s.Create("!r", "g", "", CreateOptions{})
	s.SetStatus(task.ID, Running, StatusFields{})
	s.SetStatus(task.ID, Blocked, StatusFields{})
	if !s.Move(task.ID, Running, StatusFields{}, Blocked) {
		t.Fatal("first resume refused")
	}
	if s.Move(task.ID, Running, StatusFields{}, Blocked) {
		t.Fatal("a second resume of the same answer went through")
	}
}
