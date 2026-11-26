package memory

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"regexp"
	"strings"

	"github.com/hanzpo/neopoke/apps/agent/internal/owner"
	"github.com/hanzpo/neopoke/apps/agent/internal/vault"
)

// ConsolidateSystem is the nightly tidy's system prompt.
func ConsolidateSystem() string { return owner.Fill(consolidateSystem) }

const consolidateSystem = `You keep the memory of neo, {{owner}}'s personal assistant, tidy. The memory is a set of notes about {{owner}}, one fact per line, each line with an id.
You get the current notes and new material: a day of chat between {{owner}} and neo, or notes {{owner}} wrote themselves.
Output ONLY a JSON array of operations, each one of:
{"op":"add","note":NOTE,"text":SENTENCE} (for note "for-now" you may add "expires":"YYYY-MM-DD")
{"op":"update","id":ID,"text":SENTENCE}
{"op":"retire","id":ID}
{"op":"move","id":ID,"note":NOTE}
NOTE is one of: "preferences" (how they like things done), "about" (stable facts about them: where they live, their tools, accounts, setup), "goals" (what they are working towards), "school" (courses, terms, exams), "people" (family, friends, classmates, coworkers), "projects" (things they build or run), "for-now" (true only for days or weeks: a trip, this week's deadlines).
Rules:
- Keep only what will still matter in a month. Drop task chatter, one-off requests, what neo did or is doing, debugging, and anything that only made sense in one conversation.
- Each SENTENCE is one self-contained third-person sentence about {{owner}}, understandable with no context, e.g. "{{owner}} takes CS 241 in Fall 2026."
- Use absolute dates (2026-11-14, Fall 2026), never "tomorrow" or "next week".
- Add only what the notes don't already say. When new material changes a fact, update that line instead of adding one.
- When lines say the same thing, update one to the combined sentence and retire the rest.
- Retire lines that are no longer true or are one-offs. Move lines that sit in the wrong note.
- {{owner}} edits these notes themselves. Don't reword their lines unless the facts changed.
- If nothing needs to change, output [].`

// Op is one change the consolidation asks for.
type Op struct {
	Op      string `json:"op"`
	ID      string `json:"id,omitempty"`
	Note    string `json:"note,omitempty"`
	Text    string `json:"text,omitempty"`
	Expires string `json:"expires,omitempty"`
}

var dateRe = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)

// ParseOps reads the first '[' to the last ']' as the op list, dropping malformed ops.
func ParseOps(raw string) []Op {
	out := []Op{}
	start, end := strings.Index(raw, "["), strings.LastIndex(raw, "]")
	if start < 0 || end <= start {
		return out
	}
	var arr []json.RawMessage
	if json.Unmarshal([]byte(raw[start:end+1]), &arr) != nil {
		return out
	}
	for _, x := range arr {
		var o Op
		if json.Unmarshal(x, &o) != nil {
			continue
		}
		o.ID = strings.TrimPrefix(jsTrim(o.ID), "^")
		o.Text = oneLine(o.Text)
		if !dateRe.MatchString(o.Expires) {
			o.Expires = ""
		}
		ok := false
		switch o.Op {
		case "add":
			ok = isTopic(o.Note) && utf16Len(o.Text) > 3
		case "update":
			ok = o.ID != "" && utf16Len(o.Text) > 3
		case "retire":
			ok = o.ID != ""
		case "move":
			ok = o.ID != "" && isTopic(o.Note)
		}
		if ok {
			out = append(out, o)
		}
	}
	return out
}

// Consolidated counts what a consolidation changed.
type Consolidated struct {
	Added   int `json:"added"`
	Updated int `json:"updated"`
	Retired int `json:"retired"`
	Moved   int `json:"moved"`
	Expired int `json:"expired"`
	Skipped int `json:"skipped"`
}

// Consolidate tidies the notes: retires expired facts, then asks the model to fold turns
// (a day of chat) and sources (notes Hanz wrote) into the notes and applies its ops
// through the normal write path.
func (s *Service) Consolidate(ctx context.Context, turns []Turn, sources string) (Consolidated, error) {
	var res Consolidated
	if s.notes.Load() == nil {
		return res, errors.New("no notes vault")
	}
	s.mu.Lock()
	err := s.syncNow(ctx)
	if err == nil {
		res.Expired, err = s.retireExpired(ctx)
	}
	current := s.Store.Noted()
	s.mu.Unlock()
	if err != nil {
		return res, err
	}
	if len(turns) == 0 && jsTrim(sources) == "" {
		return res, nil
	}
	out, err := s.generate(ctx, ConsolidateSystem(), ConsolidateUser(s.today(), current, turns, sources))
	if err != nil {
		return res, err
	}
	ops := ParseOps(out)
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.syncNow(ctx); err != nil {
		return res, err
	}
	b := s.batch()
	for _, o := range ops {
		applied, err := s.apply(ctx, b, o)
		if err != nil {
			return res, err
		}
		switch {
		case !applied:
			res.Skipped++
		case o.Op == "add":
			res.Added++
		case o.Op == "update":
			res.Updated++
		case o.Op == "retire":
			res.Retired++
		case o.Op == "move":
			res.Moved++
		}
	}
	if err := b.commit(ctx, true); err != nil {
		return res, err
	}
	log.Printf("[memory] consolidated: %+v", res)
	return res, nil
}

func (s *Service) apply(ctx context.Context, b *batch, o Op) (bool, error) {
	if o.Op == "add" {
		if s.forgotten(ctx, o.Text) {
			return false, nil
		}
		for _, f := range s.Store.Noted() {
			if normText(f.Text) == normText(o.Text) {
				return false, nil
			}
		}
		for _, d := range b.docs {
			for _, it := range d.items() {
				if normText(it.e.Text) == normText(o.Text) {
					return false, nil
				}
			}
		}
		if err := b.remember(o.Text, kindOf(o.Note), "", "consolidate", s.supersedes(ctx, o.Text), o.Note, o.Expires, nil); err != nil {
			return false, err
		}
		return true, nil
	}
	f := s.Store.ByBlock(o.ID)
	if f == nil {
		return false, nil
	}
	switch o.Op {
	case "update":
		if jsTrim(f.Text) == o.Text {
			return false, nil
		}
		return true, b.remember(o.Text, f.Kind, "", "consolidate", f.ID, *f.Note, "", nil)
	case "retire":
		return true, b.drop(f, false)
	case "move":
		if *f.Note == o.Note {
			return false, nil
		}
		from, err := b.doc(notePath(*f.Note))
		if err != nil {
			return false, err
		}
		i := from.find(o.ID)
		if i < 0 {
			return false, nil
		}
		e, _ := parseEntry(from.lines[i])
		from.remove(i)
		if o.Note != "for-now" {
			e.Expires = ""
		} else if e.Expires == "" {
			e.Expires = day(s.now().AddDate(0, 0, int(s.ttl)))
		}
		to, err := b.doc(notePath(o.Note))
		if err != nil {
			return false, err
		}
		to.add(e.String())
		b.then(func() error {
			if err := s.Store.Place(f.ID, o.ID, o.Note, kindOf(o.Note)); err != nil {
				return err
			}
			return s.Store.SetExpires(f.ID, endOf(e.Expires))
		})
		return true, nil
	}
	return false, nil
}

// retireExpired removes the lines of facts past their expiry and retires them.
func (s *Service) retireExpired(ctx context.Context) (int, error) {
	now := s.now().UTC().Format("2006-01-02T15:04:05.000Z")
	b := s.batch()
	n := 0
	for _, f := range s.Store.Noted() {
		if f.ExpiresAt != nil && *f.ExpiresAt <= now {
			if err := b.drop(f, false); err != nil {
				return 0, err
			}
			n++
		}
	}
	if n == 0 {
		return 0, nil
	}
	return n, b.commit(ctx, false)
}

// ConsolidateUser is the consolidation's user message.
func ConsolidateUser(today string, current []*Fact, turns []Turn, sources string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Today is %s.\n\nCurrent notes:\n", today)
	for _, t := range Topics {
		fmt.Fprintf(&b, "\n## %s\n", t)
		for _, f := range current {
			if f.Note != nil && *f.Note == t {
				fmt.Fprintf(&b, "- id %s: %s\n", *f.BlockID, f.Text)
			}
		}
	}
	if len(turns) > 0 {
		b.WriteString("\nChat from the last day:\n")
		total := 0
		for _, t := range turns {
			line := t.Role + ": " + sliceRunes(oneLine(t.Text), 600) + "\n"
			if total += len(line); total > 40000 {
				break
			}
			b.WriteString(line)
		}
	}
	if s := jsTrim(sources); s != "" {
		b.WriteString("\nNotes " + owner.Name() + " wrote themselves:\n" + s + "\n")
	}
	return b.String()
}

func sliceRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// SeedSources are the notes the first consolidation reads so neo starts knowing the term.
var SeedSources = []string{"areas/goals.md", "areas/school/", vault.TodoFile}

// Seed runs the consolidation once over SeedSources.
func (s *Service) Seed(ctx context.Context) (Consolidated, error) {
	v := s.notes.Load()
	if v == nil {
		return Consolidated{}, errors.New("no notes vault")
	}
	notes, _ := v.List()
	var b strings.Builder
	for _, src := range SeedSources {
		for _, n := range notes {
			if n.Path != src && !(strings.HasSuffix(src, "/") && strings.HasPrefix(n.Path, src)) {
				continue
			}
			f, err := v.Read(n.Path)
			if err != nil {
				continue
			}
			fmt.Fprintf(&b, "\n### %s\n%s\n", n.Path, sliceRunes(f.Text, 8000))
			if b.Len() > 60000 {
				break
			}
		}
	}
	return s.Consolidate(ctx, nil, b.String())
}
