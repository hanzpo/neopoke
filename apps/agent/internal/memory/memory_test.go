package memory

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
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

func mustInsert(t *testing.T, s *Store, text, kind, source string, ttl float64) *Fact {
	t.Helper()
	f, err := s.Insert(text, kind, source, ttl)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func ids(fs []*Fact) []int64 {
	out := []int64{}
	for _, f := range fs {
		out = append(out, f.ID)
	}
	return out
}

func has(fs []*Fact, id int64) bool {
	for _, f := range fs {
		if f.ID == id {
			return true
		}
	}
	return false
}

func TestStoreInsertSearchSupersedeForgetExpiry(t *testing.T) {
	s := newStore(t)
	a := mustInsert(t, s, "Hanz prefers spaces over tabs.", Preference, "", 0)
	b := mustInsert(t, s, "Hanz uses neovim as his editor.", KindFact, "", 0)
	e := mustInsert(t, s, "Hanz is in Toronto this week.", Ephemeral, "auto", 7)
	if s.Count() != 3 {
		t.Fatalf("count %d", s.Count())
	}
	if got := s.Search("what editor does hanz use", 20); got[0].ID != b.ID {
		t.Fatalf("best match %v", ids(got))
	}
	a2 := mustInsert(t, s, "Hanz prefers tabs now, not spaces.", Preference, "", 0)
	if err := s.Supersede(a.ID, a2.ID); err != nil {
		t.Fatal(err)
	}
	if has(s.Live(200), a.ID) {
		t.Fatal("superseded fact still live")
	}
	if has(s.Search("spaces tabs", 20), a.ID) {
		t.Fatal("superseded fact still searchable")
	}
	if !s.Forget(e.ID) {
		t.Fatal("forget failed")
	}
	if s.Count() != 2 {
		t.Fatalf("count %d", s.Count())
	}
	// history kept: the old row points at its replacement
	old := s.Get(a.ID)
	if old == nil || old.SupersededBy == nil || *old.SupersededBy != a2.ID {
		t.Fatalf("old %+v", old)
	}
	// forgetting twice, or forgetting a superseded fact, changes nothing
	if s.Forget(e.ID) || s.Forget(a.ID) {
		t.Fatal("forget should be a no-op")
	}
}

func TestStoreDefaultsAndExpiry(t *testing.T) {
	s := newStore(t)
	f := mustInsert(t, s, "  Hanz likes tea.  ", KindFact, "", 0)
	if f.Text != "Hanz likes tea." || f.Source != "auto" || f.ExpiresAt != nil || f.SupersededBy != nil || f.RetiredAt != nil {
		t.Fatalf("%+v", f)
	}
	e := mustInsert(t, s, "Hanz is busy this week.", Ephemeral, "!room", 7)
	if e.ExpiresAt == nil || *e.ExpiresAt <= f.CreatedAt {
		t.Fatalf("expiry %+v", e)
	}
	// an expired fact drops out of live, count and search
	x := mustInsert(t, s, "Hanz is travelling to Lisbon.", Ephemeral, "", -1)
	if has(s.Live(200), x.ID) || has(s.Search("lisbon", 10), x.ID) || s.Count() != 2 {
		t.Fatal("expired fact still live")
	}
	if s.Get(9999) != nil {
		t.Fatal("missing fact")
	}
	if got := s.Search("the and for", 10); len(got) != 0 || got == nil {
		t.Fatalf("stopword-only search %v", got)
	}
	// Live is newest first and capped
	if got := ids(s.Live(1)); !reflect.DeepEqual(got, []int64{e.ID}) {
		t.Fatalf("live %v", got)
	}
}

func TestFTSQueryDropsStopwords(t *testing.T) {
	if got := fts.Query("what editor does hanz use?", 12); got != `"editor" OR "hanz" OR "use"` {
		t.Fatal(got)
	}
	if got := fts.Query("the and for", 12); got != "" {
		t.Fatal(got)
	}
}

func TestExplicitRemember(t *testing.T) {
	cases := map[string]bool{
		"remember that my brother is Nathan": true,
		"Note that I moved":                  true,
		"what do you remember about me?":     true, // acceptable false positive: extraction is cheap
		"what's the capital of france":       false,
		"don't forget I'm vegetarian":        true,
		"remembering is hard":                false,
	}
	for in, want := range cases {
		if ExplicitRemember(in) != want {
			t.Errorf("%q: want %v", in, want)
		}
	}
}

func gate(p float64, kind string, conf float64) jev.Answers {
	return jev.Answers{
		"has_fact": {Type: "noul", Noul: p},
		"kind":     {Type: "choice", Choice: kind, Probabilities: map[string]float64{}, Confidence: conf},
	}
}

func TestGateDecisionThresholds(t *testing.T) {
	cases := []struct {
		a    jev.Answers
		want bool
	}{
		{gate(0.4, "fact", 0.95), true}, // confident kind rescues a middling has_fact
		{gate(0.4, "fact", 0.5), false},
		{gate(0.9, "preference", 0.9), true},
		{gate(0.2, "fact", 0.9), false},
		{gate(0.95, "none", 0.9), false},
	}
	for i, c := range cases {
		if got := DecideGate(c.a, 0.5).Extract; got != c.want {
			t.Errorf("case %d: got %v", i, got)
		}
	}
}

func TestSupersedeQuestionAndDecision(t *testing.T) {
	q := SupersedeQuestion([]*Fact{{ID: 7, Text: "old", Kind: KindFact, Source: "auto"}})
	crit := q.Criteria.(map[string]*string)
	keys := []string{}
	for k := range crit {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	if !reflect.DeepEqual(keys, []string{"f7", "none"}) {
		t.Fatal(keys)
	}
	if !strings.Contains(*crit["f7"], `existing fact #7: "old"`) {
		t.Fatal(*crit["f7"])
	}
	if DecideSupersede(jev.Answer{Type: "choice", Choice: "f7", Confidence: 0.9}, 0.6) != 7 {
		t.Fatal("want 7")
	}
	if DecideSupersede(jev.Answer{Type: "choice", Choice: "f7", Confidence: 0.3}, 0.6) != 0 {
		t.Fatal("low confidence")
	}
	if DecideSupersede(jev.Answer{Type: "choice", Choice: "none", Confidence: 1}, 0.6) != 0 {
		t.Fatal("none")
	}
	if DecideSupersede(jev.Answer{Type: "choice", Choice: "x7", Confidence: 1}, 0.6) != 0 {
		t.Fatal("garbage")
	}
}

func fact(id int64) *Fact {
	return &Fact{ID: id, Text: "fact " + string(rune('0'+id)), Kind: KindFact, Source: "auto"}
}

func TestRecallKeepsLooselyRelatedBestFirstCapped(t *testing.T) {
	cands := []*Fact{fact(1), fact(2), fact(3)}
	qs := RelevanceQuestions(cands)
	keys := []string{}
	for k := range qs {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	if !reflect.DeepEqual(keys, []string{"r1", "r2", "r3"}) {
		t.Fatal(keys)
	}
	picks := DecideRecall(cands, jev.Answers{
		"r1": {Score: 0.1, Probabilities: map[string]float64{"0": 0.9, "1": 0.1, "2": 0}},
		"r2": {Score: 1.9, Probabilities: map[string]float64{"0": 0, "1": 0.1, "2": 0.9}},
		"r3": {Score: 1.0, Probabilities: map[string]float64{"0": 0.2, "1": 0.7, "2": 0.1}},
	}, 5, 1.0)
	got := []int64{}
	for _, p := range picks {
		got = append(got, p.Fact.ID)
	}
	if !reflect.DeepEqual(got, []int64{2, 3}) {
		t.Fatal(got)
	}
	if !strings.Contains(RenderMemoryBlock(picks), "(#2) fact 2") {
		t.Fatal(RenderMemoryBlock(picks))
	}
	if RenderMemoryBlock(nil) != "" {
		t.Fatal("empty block")
	}
	// a lean towards "loosely related" (most probable level 1, expected 0.82) is not enough
	picks = DecideRecall(cands, jev.Answers{"r1": {Score: 0.82, Probabilities: map[string]float64{"0": 0.33, "1": 0.52, "2": 0.15}}}, 5, 1.0)
	if len(picks) != 0 {
		t.Fatal(picks)
	}
	// cap applies
	picks = DecideRecall(cands, jev.Answers{"r1": {Score: 1.2}, "r2": {Score: 0.4}, "r3": {Score: 2}}, 1, 1.0)
	if len(picks) != 1 || picks[0].Fact.ID != 3 {
		t.Fatal(picks)
	}
}

func TestRenderMemoryBlockFormat(t *testing.T) {
	got := RenderMemoryBlock([]RecallPick{{Fact: &Fact{ID: 4, Text: "Hanz likes ducks."}}})
	want := "[memory] Things you know about Hanz from earlier conversations:\n- (#4) Hanz likes ducks.\n[/memory]"
	if got != want {
		t.Fatal(got)
	}
}

func TestParseFacts(t *testing.T) {
	out := ParseFacts("Sure! Here:\n[{\"text\":\"Hanz likes ducks.\",\"kind\":\"preference\"},{\"text\":\"x\",\"kind\":\"fact\"},{\"text\":\"Hanz is at UW.\",\"kind\":\"weird\"}]\nthanks")
	want := []Extracted{{"Hanz likes ducks.", Preference, ""}, {"Hanz is at UW.", KindFact, ""}}
	if !reflect.DeepEqual(out, want) {
		t.Fatal(out)
	}
	if got := ParseFacts("nothing here"); len(got) != 0 {
		t.Fatal(got)
	}
	if got := ParseFacts(`[{"text":"Hanz uses Go."}] and ]`); len(got) != 0 {
		// first '[' to last ']' is not JSON: nothing
		t.Fatal(got)
	}
	if got := ParseFacts(`[1, "a", null, {"text": 5}, {"text":"  Hanz uses Go.  "}]`); !reflect.DeepEqual(got, []Extracted{{"Hanz uses Go.", KindFact, ""}}) {
		t.Fatal(got)
	}
	if got := ParseFacts(`{"text":"Hanz"}`); len(got) != 0 {
		t.Fatal(got)
	}
}

func TestExtractArgsAndRunner(t *testing.T) {
	args := ExtractArgs("m1", "I moved to Berlin", []Turn{{"user", "hi"}, {"assistant", "hey"}})
	if !reflect.DeepEqual(args[:8], []string{"-p", "--no-tools", "--no-extensions", "--no-session", "--model", "m1", "--system-prompt", ExtractSystem()}) {
		t.Fatal(args)
	}
	wantUser := "Recent turns for context (do not extract from these):\nuser: hi\nassistant: hey\n\nMessage from Hanz:\n\"\"\"\nI moved to Berlin\n\"\"\""
	if args[8] != wantUser {
		t.Fatalf("%q", args[8])
	}
	if got := ExtractArgs("m", "x", nil)[8]; got != "Message from Hanz:\n\"\"\"\nx\n\"\"\"" {
		t.Fatalf("%q", got)
	}

	var gotBin string
	e := &Extractor{Bin: "fakepi", Model: "cheap", Run: func(ctx context.Context, bin string, args []string) (string, error) {
		gotBin = bin
		return `[{"text":"Hanz moved to Berlin.","kind":"fact"}]`, errors.New("exit 1")
	}}
	out, err := e.Extract(context.Background(), "I moved to Berlin", nil)
	if err != nil || gotBin != "fakepi" || len(out) != 1 || out[0].Text != "Hanz moved to Berlin." {
		t.Fatal(out, err)
	}
}

func TestExtractRunsRealProcess(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "pi")
	// prints its model argument inside a fact, so the argv is checked end to end
	script := "#!/bin/sh\necho 'thinking...'\necho \"[{\\\"text\\\":\\\"Hanz uses $6.\\\",\\\"kind\\\":\\\"fact\\\"}]\"\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	out, err := (&Extractor{Bin: bin, Model: "cheap-model"}).Extract(context.Background(), "x", nil)
	if err != nil || !reflect.DeepEqual(out, []Extracted{{"Hanz uses cheap-model.", KindFact, ""}}) {
		t.Fatal(out, err)
	}
	// a missing binary yields no facts, not an error
	out, err = (&Extractor{Bin: filepath.Join(dir, "nope"), Model: "m"}).Extract(context.Background(), "x", nil)
	if err != nil || len(out) != 0 {
		t.Fatal(out, err)
	}
}

// fakeJev answers by site: whichever function matches the questions asked.
type fakeJev struct {
	mu         sync.Mutex
	configured bool
	answer     func(state any, q jev.Questions) (jev.Answers, error)
	calls      int
}

func (f *fakeJev) Configured() bool { return f.configured }
func (f *fakeJev) Evaluate(_ context.Context, state any, q jev.Questions) (*jev.Result, error) {
	f.mu.Lock()
	f.calls++
	f.mu.Unlock()
	a, err := f.answer(state, q)
	if err != nil {
		return nil, err
	}
	return &jev.Result{Answers: a}, nil
}

func newService(t *testing.T, j jev.Evaluator, ex ExtractFunc) (*Service, string) {
	t.Helper()
	logPath := filepath.Join(t.TempDir(), "decisions.jsonl")
	return NewService(newStore(t), Options{Jev: j, Log: jev.NewDecisionLog(logPath), Extract: ex}), logPath
}

func TestServiceRememberSupersedes(t *testing.T) {
	j := &fakeJev{configured: true}
	s, logPath := newService(t, j, nil)
	ctx := context.Background()
	old, err := s.Remember(ctx, "Hanz prefers spaces over tabs.", Preference, "")
	if err != nil {
		t.Fatal(err)
	}
	if old.Source != "tool" || j.calls != 0 { // nothing similar yet: no Jev call
		t.Fatalf("%+v calls=%d", old, j.calls)
	}
	j.answer = func(state any, q jev.Questions) (jev.Answers, error) {
		if _, ok := q["s"]; !ok {
			t.Fatalf("questions %v", q)
		}
		return jev.Answers{"s": {Type: "choice", Choice: "f1", Confidence: 0.9}}, nil
	}
	n, err := s.Remember(ctx, "Hanz prefers tabs now.", Preference, "tool")
	if err != nil {
		t.Fatal(err)
	}
	if got := s.Store.Get(old.ID); got.SupersededBy == nil || *got.SupersededBy != n.ID {
		t.Fatalf("not superseded: %+v", got)
	}
	if b, _ := os.ReadFile(logPath); !strings.Contains(string(b), `"site":"memory.supersede"`) || !strings.Contains(string(b), `"replaces":1`) {
		t.Fatal(string(b))
	}
	// a Jev error stores the fact without superseding
	j.answer = func(any, jev.Questions) (jev.Answers, error) { return nil, errors.New("down") }
	x, err := s.Remember(ctx, "Hanz prefers tabs, still.", Preference, "")
	if err != nil || s.Store.Get(n.ID).SupersededBy != nil {
		t.Fatal("superseded on error", err)
	}
	// ephemeral facts get the TTL
	e, _ := s.Remember(ctx, "Hanz is in Montreal this week.", Ephemeral, "")
	if e.ExpiresAt == nil || x.ExpiresAt != nil {
		t.Fatal("ttl")
	}
}

func TestServiceRecall(t *testing.T) {
	j := &fakeJev{}
	s, _ := newService(t, j, nil)
	ctx := context.Background()
	if got := s.Recall(ctx, "anything", nil, nil); len(got) != 0 {
		t.Fatal(got)
	}
	for _, txt := range []string{"Hanz uses neovim.", "Hanz has a cat named Miso.", "Hanz lives in Toronto.", "Hanz likes ducks."} {
		mustInsert(t, s.Store, txt, KindFact, "", 0)
	}
	// unconfigured: the first three candidates, FTS hits first
	got := s.Recall(ctx, "what is my cat called", []Turn{{"user", "x"}}, nil)
	if len(got) != 3 || got[0].Fact.Text != "Hanz has a cat named Miso." || got[0].Score != 1 {
		t.Fatal(got)
	}
	j.configured = true
	j.answer = func(state any, q jev.Questions) (jev.Answers, error) {
		if len(q) != 4 {
			t.Fatalf("all small-store facts are candidates: %d", len(q))
		}
		return jev.Answers{"r2": {Type: "score", Score: 2, Probabilities: map[string]float64{"2": 1}}}, nil
	}
	got = s.Recall(ctx, "what is my cat called", nil, nil)
	if len(got) != 1 || got[0].Fact.ID != 2 {
		t.Fatal(got)
	}
	// facts this session has already seen are not asked about again
	j.answer = func(state any, q jev.Questions) (jev.Answers, error) {
		if _, ok := q["r2"]; ok || len(q) != 3 {
			t.Fatalf("shown fact re-scored: %v", q)
		}
		return jev.Answers{}, nil
	}
	if got := s.Recall(ctx, "what is my cat called", nil, map[int64]bool{2: true}); len(got) != 0 {
		t.Fatal(got)
	}
	j.answer = func(any, jev.Questions) (jev.Answers, error) { return nil, errors.New("down") }
	if got := s.Recall(ctx, "cat", nil, nil); len(got) != 0 {
		t.Fatal(got)
	}
}

func TestServiceIngest(t *testing.T) {
	ctx := context.Background()
	var extracted []string
	ex := func(_ context.Context, prompt string, recent []Turn) ([]Extracted, error) {
		extracted = append(extracted, prompt)
		return []Extracted{{"Hanz has a brother named Nathan.", KindFact, "people"}}, nil
	}
	// unconfigured Jev: only explicit asks extract
	j := &fakeJev{}
	s, _ := newService(t, j, ex)
	got, err := s.Ingest(ctx, "what's up", nil, "")
	if err != nil || len(got) != 0 || len(extracted) != 0 {
		t.Fatal(got, err)
	}
	got, err = s.Ingest(ctx, "remember my brother is Nathan", nil, "!room")
	if err != nil || len(got) != 1 || got[0].Source != "!room" {
		t.Fatal(got, err)
	}
	// configured: the gate decides
	j.configured = true
	j.answer = func(state any, q jev.Questions) (jev.Answers, error) {
		if _, ok := q["has_fact"]; ok {
			return gate(0.9, "fact", 0.9), nil
		}
		return jev.Answers{"s": {Type: "choice", Choice: "none", Confidence: 1}}, nil
	}
	got, err = s.Ingest(ctx, "my brother Nathan lives in Ottawa", nil, "")
	if err != nil || len(got) != 1 || got[0].Source != "auto" {
		t.Fatal(got, err)
	}
	j.answer = func(state any, q jev.Questions) (jev.Answers, error) { return gate(0.1, "none", 0.9), nil }
	n := len(extracted)
	if got, _ := s.Ingest(ctx, "lol ok", nil, ""); len(got) != 0 || len(extracted) != n {
		t.Fatal("gate should block")
	}
	// an extractor error surfaces
	s2, _ := newService(t, &fakeJev{}, func(context.Context, string, []Turn) ([]Extracted, error) { return nil, errors.New("no model") })
	if _, err := s2.Ingest(ctx, "remember x", nil, ""); err == nil {
		t.Fatal("want error")
	}
}
