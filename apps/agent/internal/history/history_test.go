package history

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/hanzpo/neopoke/apps/agent/internal/db"
	"github.com/hanzpo/neopoke/apps/agent/internal/fts"
	"github.com/hanzpo/neopoke/apps/agent/internal/jev"
)

func newStore(t *testing.T) *Store {
	t.Helper()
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

func add(t *testing.T, s *Store, room, thread, role, text string, task int64, media []string) *Turn {
	t.Helper()
	turn, err := s.Add(room, thread, role, text, task, media)
	if err != nil {
		t.Fatal(err)
	}
	return turn
}

func seed(t *testing.T) *Store {
	h := newStore(t)
	add(t, h, "!r", "t1", User, "should we use postgres or sqlite for neopoke?", 0, nil)
	add(t, h, "!r", "t1", Assistant, "sqlite until it hurts; one file, litestream to s3.", 0, nil)
	add(t, h, "!r", "t1", User, "ok sqlite it is", 0, nil)
	add(t, h, "!r", "t2", User, "what's for dinner", 0, nil)
	add(t, h, "!r", "t2", Worker, "Created hello.txt containing hi.", 4, nil)
	return h
}

func TestTurnsSearchWithNeighboursThreadIsolation(t *testing.T) {
	h := seed(t)
	if h.Count() != 5 {
		t.Fatal(h.Count())
	}
	hits := h.Search("did we decide on a database? postgres sqlite", 30, 1)
	if len(hits) < 2 {
		t.Fatal(len(hits))
	}
	var first *Hit
	for _, x := range hits {
		if strings.HasPrefix(x.Text, "sqlite until") {
			first = x
		}
		if x.Thread != "t1" {
			t.Fatalf("thread %s", x.Thread)
		}
	}
	if first.Before[0].Text != "should we use postgres or sqlite for neopoke?" || first.After[0].Text != "ok sqlite it is" {
		t.Fatalf("%+v", first)
	}
	w := h.Search("hello.txt", 30, 1)[0]
	if w.Role != Worker || w.TaskID == nil || *w.TaskID != 4 {
		t.Fatalf("%+v", w)
	}
	if len(w.Before) != 1 || len(w.After) != 0 { // only same-thread neighbours
		t.Fatalf("%+v", w)
	}
	if got := h.Search("the and for", 30, 1); got == nil || len(got) != 0 {
		t.Fatal(got)
	}
}

func TestTurnsKeepPictureIDs(t *testing.T) {
	h := newStore(t)
	add(t, h, "!r", "t1", User, "", 0, []string{"a.png", "b.jpg"})
	add(t, h, "!r", "t1", Assistant, "nice cat", 0, nil)
	turns := h.ChatTurns("!r", 50)
	var media []string
	if err := json.Unmarshal([]byte(*turns[0].Media), &media); err != nil || !reflect.DeepEqual(media, []string{"a.png", "b.jpg"}) {
		t.Fatal(media, err)
	}
	if *turns[0].Media != `["a.png","b.jpg"]` {
		t.Fatal(*turns[0].Media)
	}
	if turns[1].Media != nil {
		t.Fatal("reply media")
	}
}

func TestHistoryQueryDropsChatter(t *testing.T) {
	if got := fts.Query("what did we say about litestream last week", 12); got != `"litestream"` {
		t.Fatal(got)
	}
}

func TestRoomTurns(t *testing.T) {
	s := newStore(t)
	add(t, s, "!a", "t", User, "hi", 0, nil)
	add(t, s, "!a", "t", System, "[system] internal", 0, nil)
	add(t, s, "!b", "t", User, "other room", 0, nil)
	add(t, s, "!a", "t", Assistant, "hello", 0, nil)
	var got [][2]string
	for _, t := range s.RoomTurns("!a", 100) {
		got = append(got, [2]string{t.Role, t.Text})
	}
	if !reflect.DeepEqual(got, [][2]string{{"user", "hi"}, {"assistant", "hello"}}) {
		t.Fatal(got)
	}
	if s.LatestUserRoom() != "!b" {
		t.Fatal(s.LatestUserRoom())
	}
	if newStore(t).LatestUserRoom() != "" {
		t.Fatal("empty store")
	}
}

func TestChatTurnsShowsPostedSystemTurnsTagStripped(t *testing.T) {
	s := newStore(t)
	add(t, s, "!a", "t", User, "hi", 0, nil)
	add(t, s, "!a", "t", System, "[system] the manager's own prompt", 0, nil)
	add(t, s, "!a", "t", System, "[recipe:swejobs] 3 new jobs", 0, nil)
	add(t, s, "!a", "t", System, "[daemon] restarted", 0, nil)
	add(t, s, "!a", "t", System, "[notice] task done", 0, nil)
	add(t, s, "!a", "t", System, "[recipe] urgent mail", 0, nil)
	add(t, s, "!a", "t", System, "[durable host] task #3 is waiting", 0, nil)
	add(t, s, "!a", "t", Assistant, "[not a tag] kept", 0, nil)
	var got []string
	for _, t := range s.ChatTurns("!a", 50) {
		got = append(got, t.Text)
	}
	want := []string{"hi", "3 new jobs", "restarted", "task done", "urgent mail", "task #3 is waiting", "[not a tag] kept"}
	if !reflect.DeepEqual(got, want) {
		t.Fatal(got)
	}
	if last := s.ChatTurns("!a", 1); len(last) != 1 || last[0].Text != "[not a tag] kept" {
		t.Fatal(last)
	}
}

func TestAddCapsText(t *testing.T) {
	s := newStore(t)
	turn := add(t, s, "!a", "t", User, strings.Repeat("é", 9000), 0, nil)
	if len([]rune(turn.Text)) != 8000 || turn.TaskID != nil || turn.TS == "" {
		t.Fatal(len([]rune(turn.Text)))
	}
}

func TestMediaColumnMigration(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "x.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if _, err := d.Exec(`create table turns (id integer primary key autoincrement, room_id text not null, thread text not null, role text not null, text text not null, task_id integer, ts text not null default (strftime('%Y-%m-%dT%H:%M:%fZ','now')));
		insert into turns (room_id, thread, role, text) values ('!a','t','user','old turn')`); err != nil {
		t.Fatal(err)
	}
	s, err := NewStore(d)
	if err != nil {
		t.Fatal(err)
	}
	if got := s.RoomTurns("!a", 10); len(got) != 1 || got[0].Media != nil {
		t.Fatal(got)
	}
	// a second open finds the column and leaves it alone
	if _, err := NewStore(d); err != nil {
		t.Fatal(err)
	}
}

func TestWhenMatchesNode(t *testing.T) {
	// outputs of new Date(ts).toLocaleString("en-US", {timeZone: "America/Toronto", month: "short", day: "numeric", hour: "numeric", minute: "2-digit"}) on Node 26
	cases := [][2]string{
		{"2025-01-06T14:30:00.000Z", "Jan 6, 9:30 AM"},
		{"2025-07-06T04:05:00.000Z", "Jul 6, 12:05 AM"},
		{"2025-11-02T05:30:00.000Z", "Nov 2, 1:30 AM"},
		{"2025-11-02T06:30:00.000Z", "Nov 2, 1:30 AM"},
		{"2025-03-09T07:00:00.000Z", "Mar 9, 3:00 AM"},
		{"2025-12-31T23:59:59.999Z", "Dec 31, 6:59 PM"},
		{"2025-06-01T16:00:00.000Z", "Jun 1, 12:00 PM"},
		{"2026-09-24T01:00:00Z", "Sep 23, 9:00 PM"},
		{"garbage", "Invalid Date"},
	}
	for _, c := range cases {
		if got := When(c[0]); got != c[1] {
			t.Errorf("%s: got %q want %q", c[0], got, c[1])
		}
	}
}

type fakeJev struct {
	configured bool
	answers    jev.Answers
	err        error
	questions  jev.Questions
}

func (f *fakeJev) Configured() bool { return f.configured }
func (f *fakeJev) Evaluate(_ context.Context, _ any, q jev.Questions) (*jev.Result, error) {
	f.questions = q
	if f.err != nil {
		return nil, f.err
	}
	return &jev.Result{Answers: f.answers}, nil
}

func TestServiceSearchAndRender(t *testing.T) {
	h := seed(t)
	logPath := filepath.Join(t.TempDir(), "d.jsonl")
	j := &fakeJev{}
	s := NewService(h, j, jev.NewDecisionLog(logPath))
	ctx := context.Background()
	if got := s.Search(ctx, "zebra", 8); len(got) != 0 {
		t.Fatal(got)
	}
	// unconfigured: FTS order, score 1, capped
	if got := s.Search(ctx, "postgres sqlite", 1); len(got) != 1 || got[0].Score != 1 {
		t.Fatal(got)
	}
	j.configured = true
	j.answers = jev.Answers{
		"h1": {Type: "score", Score: 0.2, Probabilities: map[string]float64{"0": 0.8, "1": 0.2}},
		"h2": {Type: "score", Score: 1.9, Probabilities: map[string]float64{"2": 0.9, "1": 0.1}},
		"h3": {Type: "score", Score: 1.1}, // no probabilities: round(score)
	}
	got := s.Search(ctx, "postgres sqlite", 8)
	if len(got) != 2 || got[0].Hit.ID != 2 || got[1].Hit.ID != 3 {
		t.Fatal(got)
	}
	if len(j.questions) == 0 || !strings.Contains(j.questions["h2"].Instructions, "excerpt id 2") {
		t.Fatal(j.questions)
	}
	if b, _ := os.ReadFile(logPath); !strings.Contains(string(b), `"site":"history.search"`) || !strings.Contains(string(b), `"picked":[2,3]`) {
		t.Fatal(string(b))
	}
	// a Jev error falls back to the FTS hits
	j.err = errors.New("down")
	if got := s.Search(ctx, "postgres sqlite", 8); len(got) < 2 || got[0].Score != 1 {
		t.Fatal(got)
	}

	if s.Render(nil) != "nothing in past conversations matches" {
		t.Fatal(s.Render(nil))
	}
	ts := "2025-01-06T14:30:00.000Z"
	task := int64(4)
	out := s.Render([]Result{
		{Hit: &Hit{Turn: Turn{ID: 2, Role: Assistant, Text: "sqlite  until\n\tit hurts", TS: ts},
			Before: []*Turn{{Role: User, Text: "postgres or\nsqlite?"}}, After: []*Turn{{Role: Assistant, Text: "ok"}}}},
		{Hit: &Hit{Turn: Turn{ID: 5, Role: Worker, Text: "made hello.txt", TaskID: &task, TS: ts}}},
		{Hit: &Hit{Turn: Turn{ID: 6, Role: Worker, Text: "x", TS: ts}}},
		{Hit: &Hit{Turn: Turn{ID: 7, Role: User, Text: "hi", TS: ts}}},
		{Hit: &Hit{Turn: Turn{ID: 8, Role: System, Text: "[recipe:x] y", TS: ts}}},
	})
	want := "[Jan 6, 9:30 AM] neo: sqlite until it hurts\n    user: postgres or sqlite?\n    neo: ok\n\n" +
		"[Jan 6, 9:30 AM] worker (task #4): made hello.txt\n\n" +
		"[Jan 6, 9:30 AM] worker (task #null): x\n\n" +
		"[Jan 6, 9:30 AM] Hanz: hi\n\n" +
		"[Jan 6, 9:30 AM] system: [recipe:x] y"
	if out != want {
		t.Fatalf("%q", out)
	}
}

func TestRenderRecent(t *testing.T) {
	if RenderRecent(nil, 100, 1000) != "" {
		t.Fatal("empty")
	}
	turns := []*Turn{
		{Role: User, Text: "oldest message", TS: "2026-10-20T13:00:00.000Z"},
		{Role: System, Text: "3 new jobs", TS: "2026-10-20T13:01:00.000Z"},
		{Role: User, Text: "a  very\nlong message here", TS: "2026-10-20T13:02:00.000Z"},
		{Role: Assistant, Text: "ok", TS: "2026-10-20T13:03:00.000Z"},
	}
	got := RenderRecent(turns, 6, 1000)
	for _, want := range []string{
		"[Oct 20, 9:00 AM] Hanz: oldest…",
		"neo (posted automatically): 3 new …",
		"Hanz: a very…\n[Oct 20, 9:03 AM] neo: ok\n[/earlier conversation]",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in\n%s", want, got)
		}
	}
	// the budget drops whole turns from the oldest end, never the newest
	got = RenderRecent(turns, 100, 100)
	if strings.Contains(got, "jobs") || !strings.Contains(got, "long message here\n[Oct 20, 9:03 AM] neo: ok") {
		t.Fatal(got)
	}
	if got := RenderRecent(turns[3:], 100, 1); !strings.Contains(got, "neo: ok") {
		t.Fatal(got)
	}
}

func TestChatTurnsBeforePagesBack(t *testing.T) {
	s := newStore(t)
	var ids []int64
	for i := range 5 {
		ids = append(ids, add(t, s, "!a", "t", User, fmt.Sprint(i), 0, nil).ID)
		add(t, s, "!b", "t", User, "other room", 0, nil)
	}
	texts := func(ts []*Turn) (out []string) {
		for _, t := range ts {
			out = append(out, t.Text)
		}
		return out
	}
	if got := texts(s.ChatTurnsBefore("!a", 0, 2)); !reflect.DeepEqual(got, []string{"3", "4"}) {
		t.Fatal(got)
	}
	if got := texts(s.ChatTurnsBefore("!a", ids[3], 2)); !reflect.DeepEqual(got, []string{"1", "2"}) {
		t.Fatal(got)
	}
	if got := texts(s.ChatTurnsBefore("!a", ids[1], 2)); !reflect.DeepEqual(got, []string{"0"}) {
		t.Fatal(got)
	}
}
