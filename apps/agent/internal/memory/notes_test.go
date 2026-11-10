package memory

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/hanzpo/neopoke/apps/agent/internal/jev"
	"github.com/hanzpo/neopoke/apps/agent/internal/vault"
)

func newVault(t *testing.T, files map[string]string) *vault.Vault {
	t.Helper()
	root := t.TempDir()
	for p, text := range files {
		full := filepath.Join(root, filepath.FromSlash(p))
		os.MkdirAll(filepath.Dir(full), 0o755)
		if err := os.WriteFile(full, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	bin, _ := filepath.Abs("testdata/fake-nsync.sh")
	return vault.New(root, bin)
}

func noted(t *testing.T, j jev.Evaluator, files map[string]string, o Options) (*Service, *vault.Vault, string) {
	t.Helper()
	v := newVault(t, files)
	logPath := filepath.Join(t.TempDir(), "decisions.jsonl")
	o.Jev, o.Log = j, jev.NewDecisionLog(logPath)
	s := NewService(newStore(t), o)
	if _, err := s.UseVault(context.Background(), v); err != nil {
		t.Fatal(err)
	}
	return s, v, logPath
}

func note(t *testing.T, v *vault.Vault, topic string) string {
	t.Helper()
	path := filepath.Join(v.Root, filepath.FromSlash(notePath(topic)))
	if topic == "README" {
		path = filepath.Join(v.Root, filepath.FromSlash(Overview))
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func write(t *testing.T, v *vault.Vault, topic, text string) {
	t.Helper()
	full := filepath.Join(v.Root, NotesDir, topic+".md")
	if err := os.WriteFile(full, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(time.Duration(len(text)) * time.Second)
	os.Chtimes(full, future, future)
}

func lineOf(text, needle string) string {
	for _, l := range strings.Split(text, "\n") {
		if strings.Contains(l, needle) {
			return l
		}
	}
	return ""
}

var lineRe = regexp.MustCompile(`^- .+ \[since:: \d{4}-\d{2}-\d{2}\]( \[expires:: \d{4}-\d{2}-\d{2}\])? \^[a-z0-9]{6}$`)

func TestUseVaultCreatesTheNotes(t *testing.T) {
	s, v, _ := noted(t, &fakeJev{}, map[string]string{"agents/INDEX.md": "# Agents KB index\n\n## Personal\n\n- x\n"}, Options{})
	for _, topic := range append(append([]string{}, Topics...), "forgotten", "README") {
		text := note(t, v, topic)
		if !strings.HasPrefix(text, "---\n") {
			t.Fatalf("%s: %q", topic, text)
		}
	}
	if !strings.Contains(note(t, v, "about"), "# About Hanz") || !strings.Contains(note(t, v, "README"), "type: overview") {
		t.Fatal(note(t, v, "about"))
	}
	idx, _ := os.ReadFile(filepath.Join(v.Root, "agents/INDEX.md"))
	if !strings.Contains(string(idx), "- x\n\n## neo\n\n- [neo's memory](neo/neo-overview.md)") {
		t.Fatal(string(idx))
	}
	if created, err := s.UseVault(context.Background(), v); created || err != nil {
		t.Fatal(created, err)
	}
	f, _ := s.Remember(context.Background(), "Hanz lives in Waterloo.", KindFact, "")
	os.RemoveAll(filepath.Join(v.Root, NotesDir))
	if created, err := s.UseVault(context.Background(), v); !created || err != nil {
		t.Fatal(created, err)
	}
	if g := s.Store.Get(f.ID); g.RetiredAt != nil || lineOf(note(t, v, "about"), "Waterloo") == "" || strings.Contains(note(t, v, "forgotten"), "Waterloo") {
		t.Fatal("a missing folder forgot everything", g)
	}
	idx2, _ := os.ReadFile(filepath.Join(v.Root, "agents/INDEX.md"))
	if string(idx2) != string(idx) {
		t.Fatal("registered twice")
	}
}

func TestWritesGoToTheRightNote(t *testing.T) {
	s, v, _ := noted(t, &fakeJev{}, nil, Options{})
	ctx := context.Background()
	cases := []struct{ text, kind, topic, note string }{
		{"Hanz prefers short replies.", Preference, "", "preferences"},
		{"Hanz wants to run a marathon in 2027.", Goal, "", "goals"},
		{"Hanz is in Montreal this week.", Ephemeral, "", "for-now"},
		{"Hanz takes CS 241 in Fall 2026.", KindFact, "school", "school"},
		{"Hanz's brother is Nathan.", KindFact, "people", "people"},
		{"Hanz runs neopoke on EC2.", KindFact, "projects", "projects"},
		{"Hanz lives in Waterloo.", KindFact, "", "about"},
		{"Hanz uses a MacBook.", KindFact, "weird", "about"},
	}
	for _, c := range cases {
		f, err := s.RememberTopic(ctx, c.text, c.kind, c.topic, "tool")
		if err != nil {
			t.Fatal(err)
		}
		l := lineOf(note(t, v, c.note), c.text)
		if !lineRe.MatchString(l) || !strings.HasSuffix(l, "^"+*f.BlockID) || *f.Note != c.note || f.Kind != kindOf(c.note) {
			t.Fatalf("%s: line %q fact %+v", c.text, l, f)
		}
		if strings.Contains(l, "expires") != (c.note == "for-now") {
			t.Fatalf("expiry: %q", l)
		}
	}
	e := s.Store.ByBlock(*s.Store.Search("montreal", 1)[0].BlockID)
	if dayOf(e.ExpiresAt) != day(time.Now().Add(21*24*time.Hour)) {
		t.Fatal(*e.ExpiresAt)
	}
	if s.Store.Count() != len(cases) {
		t.Fatal(s.Store.Count())
	}
}

func TestSupersedeRewritesTheLineInPlace(t *testing.T) {
	j := &fakeJev{configured: true, answer: func(any, jev.Questions) (jev.Answers, error) {
		return jev.Answers{"s": {Type: "choice", Choice: "none", Confidence: 1}}, nil
	}}
	s, v, _ := noted(t, j, nil, Options{})
	ctx := context.Background()
	old, _ := s.Remember(ctx, "Hanz prefers spaces over tabs.", Preference, "")
	s.Remember(ctx, "Hanz prefers dark mode.", Preference, "")
	j.answer = func(state any, q jev.Questions) (jev.Answers, error) {
		if _, ok := q["s"]; ok {
			return jev.Answers{"s": {Type: "choice", Choice: "f1", Confidence: 0.9}}, nil
		}
		return jev.Answers{}, nil
	}
	n, err := s.Remember(ctx, "Hanz prefers tabs now.", Preference, "")
	if err != nil {
		t.Fatal(err)
	}
	text := note(t, v, "preferences")
	if strings.Contains(text, "spaces over tabs") || strings.Count(text, "\n- ") != 2 {
		t.Fatal(text)
	}
	if *n.BlockID != *old.BlockID || !strings.HasSuffix(lineOf(text, "tabs now"), "^"+*old.BlockID) {
		t.Fatal(text)
	}
	if strings.Index(text, "tabs now") > strings.Index(text, "dark mode") {
		t.Fatal("moved, not rewritten in place:\n" + text)
	}
	if got := s.Store.Get(old.ID); got.SupersededBy == nil || *got.SupersededBy != n.ID {
		t.Fatalf("history: %+v", got)
	}
}

func TestSyncPicksUpHanzsEditsAddsAndDeletes(t *testing.T) {
	s, v, _ := noted(t, &fakeJev{}, nil, Options{})
	ctx := context.Background()
	keep, _ := s.RememberTopic(ctx, "Hanz lives in Waterloo.", KindFact, "", "")
	edit, _ := s.RememberTopic(ctx, "Hanz uses neovim.", KindFact, "", "")
	gone, _ := s.RememberTopic(ctx, "Hanz has a cat named Miso.", KindFact, "", "")
	move, _ := s.RememberTopic(ctx, "Hanz's sister is Mia.", KindFact, "", "")
	stripped, _ := s.RememberTopic(ctx, "Hanz drinks oat milk lattes every morning.", KindFact, "", "")

	text := note(t, v, "about")
	text = strings.Replace(text, "Hanz uses neovim.", "Hanz uses Zed now.", 1)
	text = strings.Replace(text, lineOf(text, "Miso")+"\n", "", 1)
	text = strings.Replace(text, lineOf(text, "Mia")+"\n", "", 1)
	text = strings.Replace(text, lineOf(text, "oat milk"), "- Hanz drinks oat milk lattes every single morning.", 1)
	text += "* Hanz is left-handed.\n"
	write(t, v, "about", text)
	people := note(t, v, "people") + "- Hanz's sister is Mia. ^" + *move.BlockID + "\n"
	write(t, v, "people", people)

	s.Recall(ctx, "editor", nil, nil)
	if f := s.Store.ByBlock(*keep.BlockID); f == nil || f.ID != keep.ID {
		t.Fatal("untouched line changed", f)
	}
	if f := s.Store.ByBlock(*edit.BlockID); f == nil || f.Text != "Hanz uses Zed now." || f.Source != "vault" || *s.Store.Get(edit.ID).SupersededBy != f.ID {
		t.Fatalf("edit: %+v", f)
	}
	if f := s.Store.Get(gone.ID); f.RetiredAt == nil {
		t.Fatalf("delete: %+v", f)
	}
	if !strings.Contains(note(t, v, "forgotten"), "- Hanz has a cat named Miso. [forgotten:: ") {
		t.Fatal(note(t, v, "forgotten"))
	}
	if f := s.Store.ByBlock(*move.BlockID); f == nil || f.ID != move.ID || *f.Note != "people" {
		t.Fatalf("move: %+v", f)
	}
	if f := s.Store.ByBlock(*stripped.BlockID); f == nil || !strings.Contains(f.Text, "every single morning") {
		t.Fatalf("an edit that lost its id: %+v", f)
	}
	after := note(t, v, "about")
	added := lineOf(after, "left-handed")
	if !lineRe.MatchString(added) {
		t.Fatalf("added line not given an id: %q", added)
	}
	f := s.Store.ByBlock(added[len(added)-6:])
	if f == nil || f.Text != "Hanz is left-handed." || f.Kind != KindFact {
		t.Fatalf("add: %+v", f)
	}
	if !strings.HasSuffix(lineOf(after, "every single morning"), "^"+*stripped.BlockID) {
		t.Fatal(after)
	}
	if strings.Contains(note(t, v, "forgotten"), "Mia") || strings.Contains(note(t, v, "forgotten"), "oat milk") {
		t.Fatal("a move or an edit was filed as forgotten")
	}
	if s.Store.Count() != 5 {
		t.Fatal(s.Store.Count())
	}
}

func TestSyncTakesExpiryEditsAndSkipsWhenUnchanged(t *testing.T) {
	s, v, _ := noted(t, &fakeJev{}, nil, Options{})
	ctx := context.Background()
	f, _ := s.Remember(ctx, "Hanz is in Montreal this week.", Ephemeral, "")
	text := note(t, v, "for-now")
	l := lineOf(text, "Montreal")
	e, _ := parseEntry(l)
	e.Expires = "2030-01-02"
	write(t, v, "for-now", strings.Replace(text, l, e.String(), 1))
	if err := s.syncIfChanged(ctx); err != nil {
		t.Fatal(err)
	}
	if got := s.Store.Get(f.ID); dayOf(got.ExpiresAt) != "2030-01-02" {
		t.Fatal(*got.ExpiresAt)
	}
	stamp := s.stamp
	if err := s.syncIfChanged(ctx); err != nil || s.stamp != stamp {
		t.Fatal("re-synced an unchanged folder")
	}
}

func TestForgottenBlocksRelearning(t *testing.T) {
	j := &fakeJev{}
	s, v, logPath := noted(t, j, nil, Options{})
	ctx := context.Background()
	f, _ := s.Remember(ctx, "Hanz likes pineapple on pizza.", Preference, "")
	if !s.Forget(ctx, f.ID) {
		t.Fatal("forget")
	}
	if strings.Contains(note(t, v, "preferences"), "pineapple") || !strings.Contains(note(t, v, "forgotten"), "Hanz likes pineapple on pizza. [forgotten:: ") {
		t.Fatal(note(t, v, "forgotten"))
	}
	if s.Forget(ctx, f.ID) {
		t.Fatal("forgot twice")
	}
	if _, err := s.Remember(ctx, "hanz likes pineapple on pizza", Preference, ""); err != ErrForgotten {
		t.Fatal("exact re-learn saved", err)
	}
	b, _ := os.ReadFile(logPath)
	if !strings.Contains(string(b), `"site":"memory.forgotten"`) || !strings.Contains(string(b), `"match":"text"`) {
		t.Fatal(string(b))
	}
	j.configured = true
	j.answer = func(state any, q jev.Questions) (jev.Answers, error) {
		if _, ok := q["g"]; ok {
			return jev.Answers{"g": {Type: "choice", Choice: "g1", Confidence: 0.9}}, nil
		}
		return jev.Answers{"s": {Type: "choice", Choice: "none", Confidence: 1}}, nil
	}
	if _, err := s.Remember(ctx, "Hanz enjoys Hawaiian pizza with pineapple.", Preference, ""); err != ErrForgotten {
		t.Fatal("reworded re-learn saved", err)
	}
	b, _ = os.ReadFile(logPath)
	if !strings.Contains(string(b), `"match":"jev"`) || !strings.Contains(string(b), `"blocked":true`) {
		t.Fatal(string(b))
	}
	ex := func(context.Context, string, []Turn) ([]Extracted, error) {
		return []Extracted{{"Hanz likes pineapple on pizza.", Preference, ""}, {"Hanz likes olives.", Preference, ""}}, nil
	}
	s.extract = ex
	j.answer = func(state any, q jev.Questions) (jev.Answers, error) {
		return jev.Answers{"g": {Type: "choice", Choice: "none", Confidence: 1}, "s": {Type: "choice", Choice: "none", Confidence: 1}}, nil
	}
	got, err := s.Ingest(ctx, "remember I like pineapple pizza and olives", nil, "")
	if err != nil || len(got) != 1 || got[0].Text != "Hanz likes olives." {
		t.Fatal(got, err)
	}
	if strings.Contains(note(t, v, "preferences"), "pineapple") {
		t.Fatal("forgotten fact written back")
	}
}

func TestConsolidationOpsApply(t *testing.T) {
	var gotUser string
	gen := func(ctx context.Context, system, user string) (string, error) {
		gotUser = user
		return "", nil
	}
	s, v, _ := noted(t, &fakeJev{}, nil, Options{Generate: func(ctx context.Context, system, user string) (string, error) { return gen(ctx, system, user) }})
	ctx := context.Background()
	a, _ := s.RememberTopic(ctx, "Hanz uses neovim.", KindFact, "", "")
	b, _ := s.RememberTopic(ctx, "Hanz debugged the CI today.", KindFact, "", "")
	c, _ := s.RememberTopic(ctx, "Hanz takes CS 241.", KindFact, "", "")
	old, _ := s.Remember(ctx, "Hanz has a deadline last month.", Ephemeral, "")
	forNow := note(t, v, "for-now")
	l := lineOf(forNow, "last month")
	e, _ := parseEntry(l)
	e.Expires = "2020-01-01"
	write(t, v, "for-now", strings.Replace(forNow, l, e.String(), 1))

	gen = func(ctx context.Context, system, user string) (string, error) {
		gotUser = user
		return `Here you go:
[{"op":"update","id":"` + *a.BlockID + `","text":"Hanz uses Zed as his editor."},
 {"op":"retire","id":"^` + *b.BlockID + `"},
 {"op":"move","id":"` + *c.BlockID + `","note":"school"},
 {"op":"add","note":"people","text":"Hanz's roommate is Ryan."},
 {"op":"add","note":"for-now","text":"Hanz has a CS 241 midterm on 2026-11-20.","expires":"2026-11-21"},
 {"op":"add","note":"about","text":"Hanz uses Zed as his editor."},
 {"op":"retire","id":"nope00"},
 {"op":"explode"}]`, nil
	}
	res, err := s.Consolidate(ctx, []Turn{{"user", "I switched to Zed"}, {"assistant", "noted"}}, "")
	if err != nil {
		t.Fatal(err)
	}
	if res != (Consolidated{Added: 2, Updated: 1, Retired: 1, Moved: 1, Expired: 1, Skipped: 2}) {
		t.Fatalf("%+v", res)
	}
	if !strings.Contains(gotUser, "- id "+*a.BlockID+": Hanz uses neovim.") || !strings.Contains(gotUser, "user: I switched to Zed") || strings.Contains(gotUser, "deadline last month") {
		t.Fatal(gotUser)
	}
	about := note(t, v, "about")
	if !strings.HasSuffix(lineOf(about, "Zed"), "^"+*a.BlockID) || strings.Count(about, "Zed") != 1 || strings.Contains(about, "CI") || strings.Contains(about, "241") {
		t.Fatal(about)
	}
	if !strings.HasSuffix(lineOf(note(t, v, "school"), "CS 241"), "^"+*c.BlockID) || *s.Store.ByBlock(*c.BlockID).Note != "school" {
		t.Fatal(note(t, v, "school"))
	}
	if lineOf(note(t, v, "people"), "Ryan") == "" {
		t.Fatal(note(t, v, "people"))
	}
	forNow = note(t, v, "for-now")
	if strings.Contains(forNow, "last month") || !strings.Contains(lineOf(forNow, "midterm"), "[expires:: 2026-11-21]") {
		t.Fatal(forNow)
	}
	if s.Store.Get(b.ID).RetiredAt == nil || s.Store.Get(old.ID).RetiredAt == nil {
		t.Fatal("not retired")
	}
	if strings.Contains(note(t, v, "forgotten"), "CI") {
		t.Fatal("a tidy-up retire is not Hanz forgetting")
	}
	if got := s.Store.ByBlock(*a.BlockID); got.Text != "Hanz uses Zed as his editor." || *s.Store.Get(a.ID).SupersededBy != got.ID {
		t.Fatalf("%+v", got)
	}
}

func TestSeedReadsGoalsSchoolAndTodos(t *testing.T) {
	var gotUser string
	s, v, _ := noted(t, &fakeJev{}, map[string]string{
		"areas/goals.md":        "# Goals\n- lift 5 times a week\n",
		"areas/school/cs241.md": "# CS 241\nassembler\n",
		"to do.md":              "# To do\n- [ ] study for stat midterm\n",
		"areas/career/x.md":     "secret career note\n",
	}, Options{Generate: func(ctx context.Context, system, user string) (string, error) {
		gotUser = user
		return `[{"op":"add","note":"goals","text":"Hanz wants to lift five times a week this term."}]`, nil
	}})
	res, err := s.Seed(context.Background())
	if err != nil || res.Added != 1 {
		t.Fatal(res, err)
	}
	for _, want := range []string{"### areas/goals.md", "lift 5 times", "### areas/school/cs241.md", "### to do.md", "stat midterm"} {
		if !strings.Contains(gotUser, want) {
			t.Fatal(want, gotUser)
		}
	}
	if strings.Contains(gotUser, "career") {
		t.Fatal(gotUser)
	}
	if lineOf(note(t, v, "goals"), "five times") == "" {
		t.Fatal(note(t, v, "goals"))
	}
}

func TestMigrationCollapsesDuplicates(t *testing.T) {
	store := newStore(t)
	duo1 := mustInsert(t, store, "Hanz approves Duo pushes himself.", Preference, "", 0)
	duo2 := mustInsert(t, store, "Hanz approves Duo pushes himself", Preference, "", 0)
	cf1 := mustInsert(t, store, "Hanz hosts everything on Cloudflare.", Preference, "", 0)
	cf2 := mustInsert(t, store, "Hanz wants all hosting on Cloudflare, never Vercel.", Preference, "", 0)
	ci := mustInsert(t, store, "Hanz wants CI to run on every push.", Preference, "", 0)
	duo3 := mustInsert(t, store, "Hanz wants to approve Duo pushes on his phone himself.", Preference, "", 0)
	fact := mustInsert(t, store, "Hanz lives in Waterloo.", KindFact, "", 0)
	gone := mustInsert(t, store, "Hanz is old news.", KindFact, "", 0)
	store.Forget(gone.ID)

	j := &fakeJev{configured: true, answer: func(state any, q jev.Questions) (jev.Answers, error) {
		raw, _ := json.Marshal(state)
		var st struct {
			NewFact string `json:"new_fact"`
		}
		json.Unmarshal(raw, &st)
		crit := q["s"].Criteria.(map[string]*string)
		for _, want := range []struct {
			word string
			into *Fact
		}{{"Cloudflare", cf2}, {"Duo", duo3}} {
			key := fmt.Sprintf("f%d", want.into.ID)
			if _, ok := crit[key]; ok && strings.Contains(st.NewFact, want.word) {
				return jev.Answers{"s": {Type: "choice", Choice: key, Confidence: 0.9}}, nil
			}
		}
		return jev.Answers{"s": {Type: "choice", Choice: "none", Confidence: 1}}, nil
	}}
	v := newVault(t, nil)
	s := NewService(store, Options{Jev: j})
	if _, err := s.UseVault(context.Background(), v); err != nil {
		t.Fatal(err)
	}
	prefs := note(t, v, "preferences")
	if strings.Count(prefs, "Duo") != 1 || !strings.Contains(prefs, "on his phone") || strings.Count(prefs, "Cloudflare") != 1 || !strings.Contains(prefs, "never Vercel") || strings.Count(prefs, "CI") != 1 {
		t.Fatal(prefs)
	}
	if !strings.Contains(note(t, v, "about"), "Waterloo") || strings.Contains(note(t, v, "about"), "old news") {
		t.Fatal(note(t, v, "about"))
	}
	for _, old := range []*Fact{duo1, duo2} {
		if got := s.Store.Get(old.ID); got.SupersededBy == nil || *got.SupersededBy != duo3.ID {
			t.Fatalf("%+v", got)
		}
	}
	if got := s.Store.Get(cf1.ID); got.SupersededBy == nil || *got.SupersededBy != cf2.ID {
		t.Fatalf("%+v", got)
	}
	if s.Store.Count() != 4 || len(s.Store.Unnoted()) != 0 {
		t.Fatal(s.Store.Count())
	}
	for _, f := range []*Fact{ci, fact} {
		if g := s.Store.Get(f.ID); g.BlockID == nil || !strings.Contains(note(t, v, *g.Note), "^"+*g.BlockID) {
			t.Fatalf("%+v", g)
		}
	}
	if l := lineOf(prefs, "CI"); !strings.Contains(l, "[since:: "+dayOf(&ci.CreatedAt)+"]") {
		t.Fatal(l)
	}
}

func TestConcurrentEditWhileSavingMerges(t *testing.T) {
	s, v, _ := noted(t, &fakeJev{}, nil, Options{})
	ctx := context.Background()
	s.RememberTopic(ctx, "Hanz lives in Waterloo.", KindFact, "", "")
	s.beforeSave = func(path string) {
		if path != notePath("about") {
			return
		}
		s.beforeSave = nil
		full := filepath.Join(v.Root, filepath.FromSlash(path))
		b, _ := os.ReadFile(full)
		text := strings.Replace(string(b), "# About Hanz\n", "# About Hanz\n\nWritten on the laptop.\n", 1)
		os.WriteFile(full, []byte(text), 0o644)
	}
	f, err := s.RememberTopic(ctx, "Hanz uses a MacBook Air.", KindFact, "", "")
	if err != nil {
		t.Fatal(err)
	}
	about := note(t, v, "about")
	if !strings.Contains(about, "Written on the laptop.") || !strings.Contains(about, "Waterloo") || !strings.HasSuffix(lineOf(about, "MacBook"), "^"+*f.BlockID) {
		t.Fatal(about)
	}
	if s.Store.Count() != 2 {
		t.Fatal(s.Store.Count())
	}
}

func TestNoVaultKeepsSQLiteOnly(t *testing.T) {
	s, _ := newService(t, &fakeJev{}, nil)
	f, err := s.RememberTopic(context.Background(), "Hanz likes tea.", KindFact, "school", "")
	if err != nil || f.BlockID != nil || f.Note != nil {
		t.Fatal(f, err)
	}
	if !s.Forget(context.Background(), f.ID) {
		t.Fatal("forget")
	}
	if _, err := s.Consolidate(context.Background(), nil, ""); err == nil {
		t.Fatal("consolidate without a vault")
	}
}

func TestEntryRoundTripAndOps(t *testing.T) {
	e, ok := parseEntry("* Hanz likes tea. [expires:: 2026-12-01]  [since:: 2026-11-10] ^ab12cd ")
	if !ok || e != (entry{Text: "Hanz likes tea.", Since: "2026-11-10", Expires: "2026-12-01", ID: "ab12cd"}) {
		t.Fatalf("%+v", e)
	}
	if e.String() != "- Hanz likes tea. [since:: 2026-11-10] [expires:: 2026-12-01] ^ab12cd" {
		t.Fatal(e.String())
	}
	if _, ok := parseEntry("# heading"); ok {
		t.Fatal("heading")
	}
	if d := dayOf(endOf("2026-11-10")); d != "2026-11-10" {
		t.Fatal(d)
	}
	ops := ParseOps(`[{"op":"add","note":"nowhere","text":"Hanz x y."},{"op":"move","id":"a","note":"goals"},{"op":"update","id":"b","text":"no"},{"op":"add","note":"goals","text":"Hanz runs.","expires":"soon"}]`)
	if len(ops) != 2 || ops[0].Op != "move" || ops[1].Expires != "" {
		t.Fatalf("%+v", ops)
	}
	if got := ParseFacts(`[{"text":"Hanz takes CS 241.","kind":"fact","topic":"school"},{"text":"Hanz likes jazz.","kind":"preference","topic":"music"}]`); got[0].Topic != "school" || got[1].Topic != "" {
		t.Fatalf("%+v", got)
	}
}

func TestOldNoteNamesAreMovedToTheirNewNames(t *testing.T) {
	s, v, _ := noted(t, &fakeJev{}, map[string]string{
		NotesDir + "/README.md": "# neo's memory\n",
		NotesDir + "/goals.md":  "---\ntags: [neo, kb, memory]\n---\n# Goals\n- Hanz wants to run a marathon. [since:: 2026-11-10] ^abc123\n",
	}, Options{})
	if _, err := os.Stat(filepath.Join(v.Root, NotesDir, "goals.md")); !os.IsNotExist(err) {
		t.Fatal("goals.md still there")
	}
	if lineOf(note(t, v, "goals"), "marathon") == "" || !strings.Contains(note(t, v, "README"), "neo's memory") {
		t.Fatal(note(t, v, "goals"))
	}
	if f := s.Store.Search("marathon", 5); len(f) != 1 || f[0].Kind != Goal {
		t.Fatalf("%+v", f)
	}
}
