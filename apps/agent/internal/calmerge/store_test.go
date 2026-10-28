package calmerge

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/hanzpo/neopoke/apps/agent/internal/db"
	"github.com/hanzpo/neopoke/apps/agent/internal/google"
)

type fakeCal struct {
	events   map[string]map[string]any
	patches  map[string]google.EventPatch
	removed  []string
	restored []string
}

func newFakeCal(events ...google.EventOut) *fakeCal {
	f := &fakeCal{events: map[string]map[string]any{}, patches: map[string]google.EventPatch{}}
	for _, e := range events {
		priv := map[string]any{}
		if e.Neo {
			priv["neoBy"] = "neo"
		}
		if e.NeoKey != nil {
			priv["neoKey"] = *e.NeoKey
		}
		f.events[e.ID] = map[string]any{"id": e.ID, "summary": e.Summary, "updated": e.Updated, "status": "confirmed",
			"start": map[string]any{"dateTime": e.StartAt}, "end": map[string]any{"dateTime": e.EndAt},
			"organizer":          map[string]any{"self": !e.Invited},
			"extendedProperties": map[string]any{"private": priv}}
	}
	return f
}

func (f *fakeCal) GetRaw(_ context.Context, id string) (json.RawMessage, error) {
	e, ok := f.events[id]
	if !ok {
		return nil, errors.New("google api 404: Not Found")
	}
	return json.Marshal(e)
}

func (f *fakeCal) Update(_ context.Context, id string, p google.EventPatch) (google.EventOut, error) {
	f.patches[id] = p
	f.events[id]["summary"] = *p.Summary
	f.events[id]["updated"] = "patched"
	return google.EventOut{ID: id}, nil
}

func (f *fakeCal) Remove(_ context.Context, id string) error {
	f.removed = append(f.removed, id)
	delete(f.events, id)
	return nil
}

func (f *fakeCal) Restore(_ context.Context, id string, snap json.RawMessage) error {
	var e map[string]any
	if err := json.Unmarshal(snap, &e); err != nil {
		return err
	}
	f.events[id] = e
	f.restored = append(f.restored, id)
	return nil
}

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

func statPlan(t *testing.T) Plan {
	c := Cluster{IDs: []string{"m1", "m2"}, Kind: "deadline", Confidence: 0.9, Summary: "STAT 231 Assignment #1 due",
		Claims: map[string]string{"m1": "2026-11-02T03:59:00Z", "m2": "2026-11-02T04:59:00Z"},
		Time:   "2026-11-02T04:59:00Z", TimeFrom: "S1", Quote: "due on Sunday, November 1 at 11:59 PM"}
	p, err := Build(c, []google.EventOut{statEarly, statLate}, []Source{statMail})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestNeosOwnDuplicatesMergeRightAwayAndUndo(t *testing.T) {
	s, cal := newStore(t), newFakeCal(statEarly, statLate)
	ctx := context.Background()
	m, err := s.Propose(ctx, cal, statPlan(t))
	if err != nil || m.Status != Applied {
		t.Fatalf("%+v %v", m, err)
	}
	if len(cal.removed) != 1 || cal.removed[0] != "m2" {
		t.Fatal(cal.removed)
	}
	kept := cal.patches["m1"]
	if *kept.End != "2026-11-02T04:59:00Z" || len(kept.Aliases) != 1 || kept.Aliases[0] != "mail:x2:0" {
		t.Fatalf("%+v", kept)
	}
	// The removed entry coming back under a new id is noticed once.
	again := statLate
	again.ID = "m3"
	back, _ := s.Reappeared([]google.EventOut{again, statLate})
	if len(back) != 1 || back[0].ID != "m3" {
		t.Fatal(back)
	}
	if returned, _ := s.Returned(again); !returned {
		t.Fatal("not returned")
	}
	_ = s.MarkReported(again)
	if back, _ = s.Reappeared([]google.EventOut{again}); len(back) != 0 {
		t.Fatal(back)
	}

	if m, err = s.Undo(ctx, cal, m.ID); err != nil || m.Status != Undone {
		t.Fatalf("%+v %v", m, err)
	}
	if len(cal.restored) != 2 || cal.events["m1"]["summary"] != "STAT 231 Assignment #1 due" || cal.events["m1"]["updated"] != "u-m1" {
		t.Fatal(cal.restored, cal.events["m1"])
	}
	if returned, _ := s.Returned(again); returned {
		t.Fatal("undo forgets the merge")
	}
}

func TestOthersEntriesWaitForHanz(t *testing.T) {
	s, cal := newStore(t), newFakeCal(a5Stale, a5Block, a5Site)
	ctx := context.Background()
	p, err := Build(a5Cluster(), a5All, []Source{a5Row})
	if err != nil {
		t.Fatal(err)
	}
	m, err := s.Propose(ctx, cal, p)
	if err != nil || m.Status != Pending || len(cal.removed) != 0 || len(cal.patches) != 0 {
		t.Fatalf("%+v %v", m, err)
	}
	if busy, _ := s.Busy(); !busy["a5old"] {
		t.Fatal(busy)
	}
	if _, err := s.Propose(ctx, cal, p); err == nil {
		t.Fatal("asked twice")
	}
	m, err = s.Apply(ctx, cal, m.ID)
	if err != nil || m.Status != Applied || len(cal.removed) != 2 || cal.patches["a5site"].Summary == nil {
		t.Fatalf("%+v %v %v", m, err, cal.removed)
	}
	if _, err := s.Apply(ctx, cal, m.ID); err == nil {
		t.Fatal("applied twice")
	}
}

func TestAMergeGoesStaleWhenAnEntryChangedOrVanished(t *testing.T) {
	ctx := context.Background()
	p, _ := Build(a5Cluster(), a5All, []Source{a5Row})

	s, cal := newStore(t), newFakeCal(a5Stale, a5Block, a5Site)
	m, _ := s.Propose(ctx, cal, p)
	cal.events["a5old"]["updated"] = "edited by Hanz"
	m, err := s.Apply(ctx, cal, m.ID)
	if err != nil || m.Status != Stale || len(cal.removed) != 0 {
		t.Fatalf("%+v %v", m, err)
	}

	s, cal = newStore(t), newFakeCal(a5Stale, a5Block, a5Site)
	m, _ = s.Propose(ctx, cal, p)
	delete(cal.events, "a5blk")
	if m, _ = s.Apply(ctx, cal, m.ID); m.Status != Stale {
		t.Fatal(m.Status)
	}

	// An entry that turned into someone else's invite is vetoed live.
	s, cal = newStore(t), newFakeCal(a5Stale, a5Block, a5Site)
	m, _ = s.Propose(ctx, cal, p)
	cal.events["a5blk"]["organizer"] = map[string]any{"self": false}
	if m, _ = s.Apply(ctx, cal, m.ID); m.Status != Stale || len(cal.removed) != 0 {
		t.Fatal(m.Status)
	}
}

func TestRejectedMergesAreNotAskedAgain(t *testing.T) {
	s, cal := newStore(t), newFakeCal(a5Stale, a5Block, a5Site)
	p, _ := Build(a5Cluster(), a5All, []Source{a5Row})
	m, _ := s.Propose(context.Background(), cal, p)
	if err := s.Reject(m.ID); err != nil {
		t.Fatal(err)
	}
	if decided, _ := s.Decided(p.IDs()); !decided {
		t.Fatal("forgot the no")
	}
	if busy, _ := s.Busy(); len(busy) != 0 {
		t.Fatal(busy)
	}
	if _, err := s.Get(99); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
}

func TestAPlanThatLiesAboutOwnershipIsRefused(t *testing.T) {
	s := newStore(t)
	p := statPlan(t)
	cal := newFakeCal(statEarly, statLate)
	delete(cal.events["m2"]["extendedProperties"].(map[string]any)["private"].(map[string]any), "neoBy")
	delete(cal.events["m2"]["extendedProperties"].(map[string]any)["private"].(map[string]any), "neoKey")
	if _, err := s.Propose(context.Background(), cal, p); err == nil || len(cal.removed) != 0 {
		t.Fatal(err)
	}
}
