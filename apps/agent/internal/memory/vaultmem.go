package memory

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/hanzpo/neopoke/apps/agent/internal/jev"
	"github.com/hanzpo/neopoke/apps/agent/internal/owner"
	"github.com/hanzpo/neopoke/apps/agent/internal/vault"
)

// ErrForgotten is a fact Hanz asked neo to forget; it is not saved again.
var ErrForgotten = errors.New("on the forgotten list")

const readme = `---
tags: [neo, kb, memory, overview]
type: overview
updated: %s
---

# neo's memory

What neo, {{owner}}'s assistant, knows about them. neo reads these notes before it answers and writes to them when it learns something. {{owner}}'s edits win.

- [[preferences]]: how {{owner}} likes things done
- [[about]]: facts about {{owner}}
- [[neo-goals]]: what they're working towards
- [[school]]: courses, terms, exams
- [[people]]: people in their life
- [[projects]]: things they build or run
- [[for-now]]: true for days or weeks; each line expires
- [[forgotten]]: things neo must not learn again

## Lines

One fact per line: ` + "`- <sentence> [since:: YYYY-MM-DD] [expires:: YYYY-MM-DD] ^<id>`" + `. Only short-lived facts have ` + "`expires`" + `. The ` + "`^id`" + ` ties the line to neo's index; keep it when editing.

- Edit a line to correct it. Add a line and neo picks it up. Move a line to another note to recategorise it.
- Delete a line and neo forgets it: the text goes to [[forgotten]], and neo won't learn it again. Delete it from there to allow it again.
- Every night at 4am neo tidies these notes from the day's chat: merges duplicates, drops what no longer holds, removes expired lines.
`

// UseVault keeps memory as notes under agents/neo/ in v from now on. On first use it
// creates the folder; it always exports facts that have no line yet (collapsing
// near-duplicates), then syncs. created says the folder is new, so it needs a seed.
func (s *Service) UseVault(ctx context.Context, v *vault.Vault) (created bool, err error) {
	if v == nil {
		return false, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.notes.Store(v)
	if err := renameOld(ctx, v); err != nil {
		return false, err
	}
	if _, err := os.Stat(filepath.Join(v.Root, filepath.FromSlash(NotesDir))); errors.Is(err, os.ErrNotExist) {
		created = true
		if err := s.Store.Unplace(); err != nil {
			return created, err
		}
		if err := s.create(ctx); err != nil {
			return created, err
		}
	}
	if err := s.export(ctx); err != nil {
		return created, err
	}
	return created, s.syncNow(ctx)
}

// renameOld moves notes made under names that clash with others in the vault to their
// current names, fixing links to them.
func renameOld(ctx context.Context, v *vault.Vault) error {
	moves := [][2]string{{NotesDir + "/README.md", Overview}}
	for t, f := range files {
		moves = append(moves, [2]string{NotesDir + "/" + t + ".md", NotesDir + "/" + f + ".md"})
	}
	for _, m := range moves {
		if _, err := v.Read(m[0]); err != nil {
			continue
		}
		if _, err := v.Read(m[1]); err == nil {
			continue
		}
		if err := v.Move(ctx, m[0], m[1]); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) today() string { return day(s.now()) }

func (s *Service) create(ctx context.Context) error {
	b := s.batch()
	for _, t := range append(append([]string{}, Topics...), forgottenTopic) {
		if _, err := b.doc(notePath(t)); err != nil {
			return err
		}
	}
	r, err := b.doc(Overview)
	if err != nil {
		return err
	}
	if r.file == nil {
		r.lines = strings.Split(owner.Fill(fmt.Sprintf(readme, s.today())), "\n")
	}
	if idx, err := b.doc("agents/INDEX.md"); err == nil && idx.file != nil && !strings.Contains(idx.text(), "neo/neo-overview") && !strings.Contains(idx.text(), "neo/README") {
		idx.add("", "## neo", "", "- [neo's memory](neo/neo-overview.md): what "+owner.Name()+"'s assistant knows about them, one note per topic")
	}
	return b.commit(ctx, false)
}

// batch collects note edits, saves them, then applies the table changes that go with them.
type batch struct {
	s     *Service
	docs  map[string]*doc
	after []func() error
}

func (s *Service) batch() *batch { return &batch{s: s, docs: map[string]*doc{}} }

// doc is the note at path, read once per batch; a missing topic note starts from its template.
func (b *batch) doc(path string) (*doc, error) {
	if d, ok := b.docs[path]; ok {
		return d, nil
	}
	f, err := b.s.notes.Load().Read(path)
	var d *doc
	switch {
	case err == nil:
		d = &doc{path: path, file: f, lines: strings.Split(f.Text, "\n")}
	case errors.Is(err, vault.ErrNotFound) && strings.HasPrefix(path, NotesDir+"/"):
		topic := topicOfFile(filepath.Base(path))
		d = newDoc(path, owner.Fill(titles[topic]), b.s.today())
	case errors.Is(err, vault.ErrNotFound):
		d = &doc{path: path}
	default:
		return nil, err
	}
	b.docs[path] = d
	return d, nil
}

func (b *batch) then(f func() error) { b.after = append(b.after, f) }

// commit saves every changed note (merging with edits made since it was read), then
// applies the table changes, then syncs the table with what the merge produced.
func (b *batch) commit(ctx context.Context, sync bool) error {
	v := b.s.notes.Load()
	paths := make([]string, 0, len(b.docs))
	for p, d := range b.docs {
		if d.dirty && len(d.lines) > 0 {
			paths = append(paths, p)
		}
	}
	sort.Strings(paths)
	for _, p := range paths {
		d := b.docs[p]
		d.touch(b.s.today())
		if b.s.beforeSave != nil {
			b.s.beforeSave(p)
		}
		base, ver := "", ""
		if d.file != nil {
			base, ver = d.file.Text, d.file.Version
		}
		if _, err := v.Save(ctx, p, base, ver, d.text()); err != nil {
			return fmt.Errorf("saving %s: %w", p, err)
		}
	}
	for _, f := range b.after {
		if err := f(); err != nil {
			return err
		}
	}
	if sync {
		return b.s.syncNow(ctx)
	}
	return nil
}

// remember writes a fact's line: over the line of the fact it replaces, else at the end of
// its note. note forces the note ("" routes by kind and topic); expires overrides a
// for-now line's default expiry.
func (b *batch) remember(text, kind, topic, source string, replaces int64, note, expires string, out **Fact) error {
	s := b.s
	e := entry{Text: text, Since: s.today()}
	if note == "" {
		note = topicFor(kind, topic)
	}
	placed := false
	if replaces != 0 {
		if old := s.Store.Get(replaces); old != nil && old.BlockID != nil && old.Note != nil {
			d, err := b.doc(notePath(*old.Note))
			if err != nil {
				return err
			}
			if i := d.find(*old.BlockID); i >= 0 {
				e.ID, note = *old.BlockID, *old.Note
				prev, _ := parseEntry(d.lines[i])
				e.Expires = prev.Expires
				if note == "for-now" && e.Expires == "" {
					e.Expires = day(s.now().Add(time.Duration(s.ttl * float64(24*time.Hour))))
				}
				d.set(i, e)
				placed = true
			}
		}
	}
	if !placed {
		if note == "for-now" {
			e.Expires = day(s.now().Add(time.Duration(s.ttl * float64(24*time.Hour))))
		}
		e.ID = newBlockID()
		d, err := b.doc(notePath(note))
		if err != nil {
			return err
		}
		d.add(e.String())
	}
	if expires != "" && note == "for-now" {
		e.Expires = expires
		if d, err := b.doc(notePath(note)); err == nil {
			if i := d.find(e.ID); i >= 0 {
				d.set(i, e)
			}
		}
	}
	b.then(func() error {
		f, err := s.Store.InsertNoted(e.Text, kindOf(note), source, endOf(e.Expires), e.ID, note)
		if err != nil {
			return err
		}
		if out != nil {
			*out = f
		}
		return s.replaced(f, replaces)
	})
	return nil
}

// drop removes a fact's line; toForgotten also files its text in forgotten.md.
func (b *batch) drop(f *Fact, toForgotten bool) error {
	if f.BlockID != nil && f.Note != nil {
		d, err := b.doc(notePath(*f.Note))
		if err != nil {
			return err
		}
		if i := d.find(*f.BlockID); i >= 0 {
			d.remove(i)
		}
	}
	if toForgotten {
		if err := b.forget(f); err != nil {
			return err
		}
	}
	b.then(func() error { b.s.Store.Forget(f.ID); return nil })
	return nil
}

func (b *batch) forget(f *Fact) error {
	d, err := b.doc(notePath(forgottenTopic))
	if err != nil {
		return err
	}
	for _, it := range d.items() {
		if normText(it.e.Text) == normText(f.Text) {
			return nil
		}
	}
	e := entry{Text: f.Text, Forgotten: b.s.today()}
	if f.BlockID != nil {
		e.ID = *f.BlockID
	}
	d.add(e.String())
	return nil
}

// Forget retires a fact. With a vault its line moves to forgotten.md, so it is not learned again.
func (s *Service) Forget(ctx context.Context, id int64) bool {
	if s.notes.Load() == nil {
		return s.Store.Forget(id)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.syncIfChanged(ctx); err != nil {
		log.Printf("[memory] sync: %v", err)
	}
	f := s.Store.Get(id)
	if f == nil || f.SupersededBy != nil || f.RetiredAt != nil {
		return false
	}
	b := s.batch()
	if err := b.drop(f, true); err != nil {
		log.Printf("[memory] forget #%d: %v", id, err)
		return false
	}
	if err := b.commit(ctx, true); err != nil {
		log.Printf("[memory] forget #%d: %v", id, err)
		return false
	}
	log.Printf("[memory] forgot #%d %s", id, f.Text)
	return true
}

// ForgottenQuestion asks which forgotten line (if any) a new fact restates.
func ForgottenQuestion(lines []string) jev.Question {
	criteria := map[string]string{
		"none": "`new_fact` says something different from every line in `forgotten`.",
	}
	for i, l := range lines {
		criteria[fmt.Sprintf("g%d", i+1)] = fmt.Sprintf("`new_fact` says the same thing as forgotten line %d: \"%s\"", i+1, l)
	}
	return jev.Choice(owner.Name()+" asked to forget each line in `forgotten`. Does `new_fact` say the same thing as one of them, even in other words? Choose `none` if it is about something else or adds real new information.", criteria)
}

var forgottenKeyRe = regexp.MustCompile(`^g(\d+)$`)

// forgotten says whether text is on the forgotten list: near-exact text first, then Jev.
// Every block is logged to decisions.jsonl as memory.forgotten.
func (s *Service) forgotten(ctx context.Context, text string) bool {
	f, err := s.notes.Load().Read(notePath(forgottenTopic))
	if err != nil {
		return false
	}
	d := &doc{lines: strings.Split(f.Text, "\n")}
	var all []string
	for _, it := range d.items() {
		all = append(all, it.e.Text)
	}
	state := struct {
		NewFact   string   `json:"new_fact"`
		Forgotten []string `json:"forgotten"`
	}{text, []string{}}
	for _, l := range all {
		if normText(l) == normText(text) || similarity(l, text) >= 0.85 {
			state.Forgotten = []string{l}
			s.log.Record("memory.forgotten", state, nil, nil, map[string]any{"blocked": true, "match": "text", "line": l})
			log.Printf("[memory] not saving forgotten fact: %s", text)
			return true
		}
	}
	if !s.configured() {
		return false
	}
	type scored struct {
		text string
		n    int
	}
	var cands []scored
	for _, l := range all {
		if n := overlap(l, text); n > 0 {
			cands = append(cands, scored{l, n})
		}
	}
	if len(cands) == 0 {
		return false
	}
	sort.SliceStable(cands, func(i, j int) bool { return cands[i].n > cands[j].n })
	if len(cands) > 10 {
		cands = cands[:10]
	}
	for _, c := range cands {
		state.Forgotten = append(state.Forgotten, c.text)
	}
	questions := jev.Questions{"g": ForgottenQuestion(state.Forgotten)}
	res, err := s.jev.Evaluate(ctx, state, questions)
	if err != nil {
		log.Printf("[memory] forgotten jev error: %s", err.Error())
		return false
	}
	a := res.Answers["g"]
	blocked := false
	line := ""
	if m := forgottenKeyRe.FindStringSubmatch(a.Choice); m != nil && a.Confidence >= 0.6 {
		n, _ := strconv.Atoi(m[1])
		if n >= 1 && n <= len(state.Forgotten) {
			blocked, line = true, state.Forgotten[n-1]
		}
	}
	s.log.Record("memory.forgotten", state, questions, res, map[string]any{"blocked": blocked, "match": "jev", "line": line})
	if blocked {
		log.Printf("[memory] not saving forgotten fact: %s", text)
	}
	return blocked
}

// stampNow changes whenever a note in agents/neo does.
func (s *Service) stampNow() string {
	v := s.notes.Load()
	ents, err := os.ReadDir(filepath.Join(v.Root, filepath.FromSlash(NotesDir)))
	if err != nil {
		return ""
	}
	var b strings.Builder
	for _, e := range ents {
		if info, err := e.Info(); err == nil && strings.HasSuffix(e.Name(), ".md") {
			fmt.Fprintf(&b, "%s:%d:%d;", e.Name(), info.ModTime().UnixNano(), info.Size())
		}
	}
	return b.String()
}

func (s *Service) syncIfChanged(ctx context.Context) error {
	if s.notes.Load() == nil || s.stampNow() == s.stamp {
		return nil
	}
	return s.syncNow(ctx)
}

// syncNow reconciles the table with the notes until a pass changes nothing.
func (s *Service) syncNow(ctx context.Context) error {
	for range 3 {
		stamp := s.stampNow()
		if stamp == "" {
			return nil
		}
		wrote, err := s.syncOnce(ctx)
		if err != nil {
			return err
		}
		if !wrote {
			s.stamp = stamp
			return nil
		}
	}
	s.stamp = s.stampNow()
	return nil
}

type placed struct {
	topic string
	idx   int
	e     entry
}

// syncOnce reads every topic note and makes the table match: a line whose text changed
// replaces its fact (history kept), a moved line changes the fact's note, a new line
// becomes a fact, and a fact whose line is gone is retired and filed in forgotten.md.
// A line that lost its ^id but reads like a fact whose line is gone counts as an edit.
func (s *Service) syncOnce(ctx context.Context) (bool, error) {
	b := s.batch()
	var lines []placed
	seen := map[string]bool{}
	for _, t := range Topics {
		d, err := b.doc(notePath(t))
		if err != nil {
			return false, err
		}
		if d.file == nil {
			continue
		}
		for _, it := range d.items() {
			e := it.e
			if e.ID != "" && seen[e.ID] {
				e.ID = ""
			}
			seen[e.ID] = e.ID != ""
			lines = append(lines, placed{t, it.idx, e})
		}
	}
	rows := s.Store.Noted()
	byID := map[string]*Fact{}
	for _, r := range rows {
		byID[*r.BlockID] = r
	}
	matched := map[int64]bool{}
	var fresh []int
	for i, l := range lines {
		if l.e.ID == "" {
			fresh = append(fresh, i)
			continue
		}
		if r := byID[l.e.ID]; r != nil {
			matched[r.ID] = true
			s.reconcile(b, r, l)
		} else {
			s.adopt(b, l)
		}
	}
	for _, i := range fresh {
		l := &lines[i]
		var best *Fact
		bestSim := 0.8
		for _, r := range rows {
			if sim := similarity(r.Text, l.e.Text); !matched[r.ID] && sim >= bestSim {
				best, bestSim = r, sim
			}
		}
		d := b.docs[notePath(l.topic)]
		if best != nil {
			matched[best.ID] = true
			l.e.ID = *best.BlockID
			if l.e.Since == "" {
				l.e.Since = dayOf(&best.CreatedAt)
			}
			d.set(l.idx, l.e)
			s.reconcile(b, best, *l)
			continue
		}
		l.e.ID = newBlockID()
		if l.e.Since == "" {
			l.e.Since = s.today()
		}
		if l.topic == "for-now" && l.e.Expires == "" {
			l.e.Expires = day(s.now().Add(time.Duration(s.ttl * float64(24*time.Hour))))
		}
		d.set(l.idx, l.e)
		s.adopt(b, *l)
	}
	for _, r := range rows {
		if !matched[r.ID] {
			if err := b.forget(r); err != nil {
				return false, err
			}
			b.then(func() error {
				s.Store.Forget(r.ID)
				log.Printf("[memory] -#%d (deleted from the notes) %s", r.ID, r.Text)
				return nil
			})
		}
	}
	wrote := false
	for _, d := range b.docs {
		wrote = wrote || d.dirty
	}
	return wrote, b.commit(ctx, false)
}

func (s *Service) adopt(b *batch, l placed) {
	b.then(func() error {
		f, err := s.Store.InsertNoted(l.e.Text, kindOf(l.topic), "vault", endOf(l.e.Expires), l.e.ID, l.topic)
		if err == nil {
			log.Printf("[memory] +#%d (added in the notes) %s", f.ID, f.Text)
		}
		return err
	})
}

func (s *Service) reconcile(b *batch, r *Fact, l placed) {
	b.then(func() error {
		if *r.Note != l.topic || r.Kind != kindOf(l.topic) {
			if err := s.Store.Place(r.ID, *r.BlockID, l.topic, kindOf(l.topic)); err != nil {
				return err
			}
		}
		if jsTrim(r.Text) != l.e.Text {
			f, err := s.Store.InsertNoted(l.e.Text, kindOf(l.topic), "vault", endOf(l.e.Expires), l.e.ID, l.topic)
			if err != nil {
				return err
			}
			log.Printf("[memory] +#%d (edited in the notes, replaces #%d) %s", f.ID, r.ID, f.Text)
			return s.Store.Supersede(r.ID, f.ID)
		}
		if dayOf(r.ExpiresAt) != l.e.Expires {
			return s.Store.SetExpires(r.ID, endOf(l.e.Expires))
		}
		return nil
	})
}

// export writes every live fact without a line into the notes, newest wording first, and
// supersedes the older near-duplicates of each instead of writing them.
func (s *Service) export(ctx context.Context) error {
	rows := s.Store.Unnoted()
	if len(rows) == 0 {
		return nil
	}
	var kept []*Fact
	dupOf := map[int64]int64{}
	for _, r := range rows {
		var into int64
		for _, k := range kept {
			if normText(k.Text) == normText(r.Text) || similarity(k.Text, r.Text) >= 0.6 {
				into = k.ID
				break
			}
		}
		if into == 0 && s.configured() {
			var cands []*Fact
			for _, k := range kept {
				if overlap(k.Text, r.Text) > 0 {
					cands = append(cands, k)
				}
			}
			if len(cands) > 0 {
				into = s.duplicateOf(ctx, r, cands)
			}
		}
		if into != 0 {
			dupOf[r.ID] = into
			continue
		}
		kept = append(kept, r)
	}
	b := s.batch()
	for i := len(kept) - 1; i >= 0; i-- {
		r := kept[i]
		note := topicFor(r.Kind, "")
		e := entry{Text: oneLine(r.Text), Since: dayOf(&r.CreatedAt), Expires: dayOf(r.ExpiresAt), ID: newBlockID()}
		d, err := b.doc(notePath(note))
		if err != nil {
			return err
		}
		d.add(e.String())
		b.then(func() error { return s.Store.Place(r.ID, e.ID, note, kindOf(note)) })
	}
	for old, into := range dupOf {
		b.then(func() error { return s.Store.Supersede(old, into) })
	}
	if err := b.commit(ctx, false); err != nil {
		return err
	}
	log.Printf("[memory] exported %d fact(s) to the notes, %d duplicate(s) folded in", len(kept), len(dupOf))
	return nil
}

func (s *Service) duplicateOf(ctx context.Context, r *Fact, cands []*Fact) int64 {
	type existing struct {
		ID   int64  `json:"id"`
		Text string `json:"text"`
	}
	ex := make([]existing, len(cands))
	for i, f := range cands {
		ex[i] = existing{f.ID, f.Text}
	}
	state := struct {
		NewFact  string     `json:"new_fact"`
		Existing []existing `json:"existing"`
	}{r.Text, ex}
	questions := jev.Questions{"s": SupersedeQuestion(cands)}
	res, err := s.jev.Evaluate(ctx, state, questions)
	if err != nil {
		log.Printf("[memory] migrate jev error: %s", err.Error())
		return 0
	}
	into := DecideSupersede(res.Answers["s"], 0.6)
	s.log.Record("memory.migrate", state, questions, res, map[string]any{"duplicate_of": into})
	return into
}
