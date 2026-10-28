// Package calmerge folds calendar entries that mean the same thing into one. A model
// proposes which entries belong together; the checks here decide whether a proposal may
// stand. Two rules hold whatever the model says: the merged entry is never later than
// what the entries or sources support, and nothing merges across a hard difference
// (course, numbered item, recurring series, someone else's invite, a week apart).
package calmerge

import (
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/hanzpo/neopoke/apps/agent/internal/google"
	"github.com/hanzpo/neopoke/apps/agent/internal/tz"
)

// Window is how far apart two entries can be and still be one thing.
const Window = 7 * 24 * time.Hour

// DeadlineLead is how long a deadline entry runs, ending at the due time.
const DeadlineLead = 15 * time.Minute

// Source is something that states a time with authority: a D2L or course-site row,
// or an email.
type Source struct {
	ID   string `json:"id"`
	Kind string `json:"kind"`
	Text string `json:"text"`
	// At is the instant a structured source states; zero for free text.
	At time.Time `json:"at"`
	// Events are the entries this source was written for (by neo key).
	Events []string `json:"events"`
}

// Cluster is the model's proposal for one real thing.
type Cluster struct {
	IDs        []string          `json:"ids"`
	Confidence float64           `json:"confidence"`
	Reason     string            `json:"reason"`
	Kind       string            `json:"kind"`
	Summary    string            `json:"summary"`
	Claims     map[string]string `json:"claims"`
	Time       string            `json:"time"`
	TimeFrom   string            `json:"time_from"`
	Quote      string            `json:"quote"`
	Keep       string            `json:"keep"`
	Location   string            `json:"location"`
}

// Plan is a checked merge: patch Keep to the normalized fields, delete the rest.
type Plan struct {
	Events      []google.EventOut `json:"events"`
	Keep        string            `json:"keep"`
	Summary     string            `json:"summary"`
	Start       string            `json:"start"`
	End         string            `json:"end"`
	Location    string            `json:"location,omitempty"`
	Description string            `json:"description"`
	Reminders   []float64         `json:"reminders"`
	Deadline    bool              `json:"deadline"`
	Reason      string            `json:"reason"`
	Source      string            `json:"source,omitempty"`
}

// Removed is every entry the plan deletes.
func (p Plan) Removed() []google.EventOut {
	var out []google.EventOut
	for _, e := range p.Events {
		if e.ID != p.Keep {
			out = append(out, e)
		}
	}
	return out
}

// Auto is whether neo may apply the plan without asking: every entry is its own.
func (p Plan) Auto() bool {
	for _, e := range p.Events {
		if !e.Neo {
			return false
		}
	}
	return true
}

// IDs is the sorted ids, the plan's identity.
func (p Plan) IDs() string { return IDKey(p.Events) }

// IDKey is a set of entries' sorted ids.
func IDKey(events []google.EventOut) string {
	ids := make([]string, len(events))
	for i, e := range events {
		ids[i] = e.ID
	}
	sort.Strings(ids)
	return strings.Join(ids, " ")
}

var (
	reCode    = regexp.MustCompile(`\b([A-Z]{2,5}) ?(\d{3}[A-Z]?)\b`)
	reItem    = regexp.MustCompile(`(?i)\b(tutorial quiz|tutorial|programming question|pq|assignment|asst|quiz|midterm|final exam|final|exam|test|lab|project|homework|hw|problem set|ps|a)\s*#?\s*(\d{1,2})?\b`)
	reBareAPQ = regexp.MustCompile(`(?i)\b(a|pq|hw|ps)(\d{1,2})\b`)
)

var itemKind = map[string]string{
	"asst": "assignment", "a": "assignment", "programming question": "pq",
	"homework": "hw", "problem set": "ps", "final exam": "final",
}

// Courses is the course codes a title names, like "CS240".
func Courses(summary string) map[string]bool {
	out := map[string]bool{}
	for _, m := range reCode.FindAllStringSubmatch(summary, -1) {
		out[m[1]+m[2]] = true
	}
	return out
}

// items is the numbered things a title names, like "assignment 3" or "midterm" (no
// number). A lone "a" without a number is not an item.
func items(summary string) map[string]bool {
	out := map[string]bool{}
	for _, m := range reBareAPQ.FindAllStringSubmatch(summary, -1) {
		k := strings.ToLower(m[1])
		if v, ok := itemKind[k]; ok {
			k = v
		}
		out[k+" "+strings.TrimLeft(m[2], "0")] = true
	}
	for _, m := range reItem.FindAllStringSubmatch(summary, -1) {
		k := strings.ToLower(m[1])
		if k == "a" && m[2] == "" {
			continue
		}
		if v, ok := itemKind[k]; ok {
			k = v
		}
		out[k+" "+strings.TrimLeft(m[2], "0")] = true
	}
	return out
}

func disjoint(a, b map[string]bool) bool {
	for k := range a {
		if b[k] {
			return false
		}
	}
	return true
}

// At is when an entry starts.
func At(e google.EventOut) time.Time { return tz.ParseISO(e.StartAt) }

func endAt(e google.EventOut) time.Time { return tz.ParseISO(e.EndAt) }

// Veto is the first hard difference among entries, or nil.
func Veto(events []google.EventOut) error {
	if len(events) < 2 {
		return errors.New("fewer than two entries")
	}
	for _, e := range events {
		switch {
		case e.Recurring:
			return fmt.Errorf("%q repeats", e.Summary)
		case e.Invited:
			return fmt.Errorf("%q is someone else's invite", e.Summary)
		case At(e).IsZero():
			return fmt.Errorf("%q has no start", e.Summary)
		}
	}
	for i, a := range events {
		for _, b := range events[i+1:] {
			if d := At(a).Sub(At(b)); d > Window || d < -Window {
				return fmt.Errorf("%q and %q are more than a week apart", a.Summary, b.Summary)
			}
			if ca, cb := Courses(a.Summary), Courses(b.Summary); len(ca) > 0 && len(cb) > 0 && disjoint(ca, cb) {
				return fmt.Errorf("%q and %q are different courses", a.Summary, b.Summary)
			}
			if ia, ib := items(a.Summary), items(b.Summary); len(ia) > 0 && len(ib) > 0 && disjoint(ia, ib) {
				return fmt.Errorf("%q and %q are different items", a.Summary, b.Summary)
			}
			if a.AllDay != b.AllDay && localDay(At(a)) != localDay(At(b)) {
				return fmt.Errorf("%q and %q are on different days", a.Summary, b.Summary)
			}
		}
	}
	return nil
}

func localDay(t time.Time) string { return t.In(tz.Loc).Format("2006-01-02") }

// claimRank orders claims for "earliest": an all-day claim counts as the end of its day,
// so a timed claim that day comes first.
func claimRank(t time.Time, allDay bool) time.Time {
	if allDay {
		return tz.StartOfDay(t, tz.Loc).AddDate(0, 0, 1).Add(-time.Second)
	}
	return t
}

func instant(s string) (time.Time, bool) {
	t := tz.ParseISO(strings.TrimSpace(s))
	return t, !t.IsZero()
}

func squash(s string) string { return strings.Join(strings.Fields(strings.ToLower(s)), " ") }

var months = []string{"january", "february", "march", "april", "may", "june", "july", "august", "september", "october", "november", "december"}

// mentions is whether a quote names t's date: its day of month and its month.
func mentions(quote string, t time.Time) bool {
	t = t.In(tz.Loc)
	q := squash(quote)
	if strings.Contains(q, t.Format("2006-01-02")) {
		return true
	}
	day := regexp.MustCompile(fmt.Sprintf(`(^|\D)0?%d(st|nd|rd|th)?($|\D)`, t.Day()))
	month := months[t.Month()-1]
	return day.MatchString(q) && (strings.Contains(q, month) || regexp.MustCompile(`\b`+month[:3]+`\b`).MatchString(q))
}

// Build checks a cluster against the entries and sources and makes the plan. Every
// rule the model is asked to follow is enforced here too.
func Build(c Cluster, all []google.EventOut, sources []Source) (Plan, error) {
	byID := map[string]google.EventOut{}
	for _, e := range all {
		byID[e.ID] = e
	}
	var events []google.EventOut
	seen := map[string]bool{}
	for _, id := range c.IDs {
		e, ok := byID[id]
		if !ok {
			return Plan{}, fmt.Errorf("unknown entry %s", id)
		}
		if !seen[id] {
			seen[id] = true
			events = append(events, e)
		}
	}
	if err := Veto(events); err != nil {
		return Plan{}, err
	}
	deadline := c.Kind == "deadline"

	// Each entry's claim must be its own start or end: the model cannot invent one.
	earliest, earliestAllDay := time.Time{}, false
	for _, e := range events {
		raw, ok := c.Claims[e.ID]
		if !ok {
			return Plan{}, fmt.Errorf("no claim for %s", e.ID)
		}
		t, ok := instant(raw)
		if !ok || (!t.Equal(At(e)) && !t.Equal(endAt(e))) {
			return Plan{}, fmt.Errorf("claim %q is not when %q starts or ends", raw, e.Summary)
		}
		if earliest.IsZero() || claimRank(t, e.AllDay).Before(claimRank(earliest, earliestAllDay)) {
			earliest, earliestAllDay = t, e.AllDay
		}
	}

	chosen, ok := instant(c.Time)
	if !ok {
		return Plan{}, fmt.Errorf("bad time %q", c.Time)
	}
	srcByID := map[string]Source{}
	for _, s := range sources {
		srcByID[s.ID] = s
	}
	allDay := false
	sourceNote := ""
	if src, ok := srcByID[c.TimeFrom]; ok {
		if c.Quote == "" || !strings.Contains(squash(src.Text), squash(c.Quote)) {
			return Plan{}, fmt.Errorf("quote is not in %s", src.ID)
		}
		if !mentions(c.Quote, chosen) {
			return Plan{}, fmt.Errorf("quote %q does not give %s", c.Quote, tz.FmtDateTime(chosen))
		}
		known := !src.At.IsZero() && src.At.Equal(chosen)
		for _, e := range events {
			if t, _ := instant(c.Claims[e.ID]); t.Equal(chosen) {
				known = true
				allDay = allDay || e.AllDay
			}
		}
		if !known {
			return Plan{}, fmt.Errorf("%s is not a time any entry or %s gives", tz.FmtDateTime(chosen), src.ID)
		}
		sourceNote = src.Kind
	} else {
		if !chosen.Equal(earliest) {
			return Plan{}, fmt.Errorf("without a source the earliest claim, %s, wins", tz.FmtDateTime(earliest))
		}
		allDay = earliestAllDay
	}
	for _, s := range sources {
		if !s.At.IsZero() && (s.ID == c.TimeFrom || ties(s, seen)) && chosen.After(s.At) {
			return Plan{}, fmt.Errorf("%s is after %s's %s", tz.FmtDateTime(chosen), s.ID, tz.FmtDateTime(s.At))
		}
	}

	keep := pickKeep(events, c.Keep)
	summary := strings.TrimSpace(c.Summary)
	if summary == "" || len([]rune(summary)) > 100 {
		summary = byID[keep].Summary
	}
	location := byID[keep].Location
	for _, e := range events {
		if e.Location != "" && (e.Location == c.Location || location == "") {
			location = e.Location
		}
	}

	p := Plan{Events: events, Keep: keep, Summary: summary, Location: location, Deadline: deadline,
		Reason: strings.TrimSpace(c.Reason), Source: sourceNote, Description: describe(events, keep)}
	switch {
	case allDay:
		day := chosen.In(tz.Loc).Format("2006-01-02")
		p.Start, p.End = day, day
	case deadline:
		p.Start, p.End = chosen.Add(-DeadlineLead).Format(time.RFC3339), chosen.Format(time.RFC3339)
	default:
		k := byID[keep]
		length := endAt(k).Sub(At(k))
		if k.AllDay || length <= 0 || length > 24*time.Hour {
			length = time.Hour
		}
		p.Start, p.End = chosen.Format(time.RFC3339), chosen.Add(length).Format(time.RFC3339)
	}
	if deadline {
		p.Reminders = []float64{1440, 120}
	} else {
		p.Reminders = []float64{1440, 60}
	}
	return p, nil
}

func ties(s Source, ids map[string]bool) bool {
	for _, id := range s.Events {
		if ids[id] {
			return true
		}
	}
	return false
}

// pickKeep keeps the entry a sync recipe owns, so its next run finds it, then the
// model's pick, then the first.
func pickKeep(events []google.EventOut, want string) string {
	for _, prefix := range []string{"deadline:", ""} {
		for _, e := range events {
			if e.NeoKey != nil && strings.HasPrefix(*e.NeoKey, prefix) {
				return e.ID
			}
		}
	}
	for _, e := range events {
		if e.ID == want {
			return want
		}
	}
	return events[0].ID
}

// describe keeps every distinct line the entries' descriptions had, the kept one first.
func describe(events []google.EventOut, keep string) string {
	ordered := append([]google.EventOut(nil), events...)
	sort.SliceStable(ordered, func(i, j int) bool { return ordered[i].ID == keep && ordered[j].ID != keep })
	seen := map[string]bool{}
	var lines []string
	for _, e := range ordered {
		for _, l := range strings.Split(e.Description, "\n") {
			l = strings.TrimSpace(l)
			if l == "" || seen[l] || strings.HasPrefix(l, "(added by neo") || strings.HasPrefix(l, "(neo merged") {
				continue
			}
			seen[l] = true
			lines = append(lines, l)
		}
	}
	lines = append(lines, "", fmt.Sprintf("(neo merged %d calendar entries into this one)", len(events)))
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

// Keys is the neo keys the removed entries carried, kept as aliases on the survivor.
func (p Plan) Keys() []string {
	var out []string
	for _, e := range p.Removed() {
		if e.NeoKey != nil {
			out = append(out, *e.NeoKey)
		}
	}
	return out
}

// Fingerprint is an entry's title and start, to notice it being added again.
func Fingerprint(e google.EventOut) string {
	return google.NormalizeSummary(e.Summary) + "|" + At(e).UTC().Format(time.RFC3339)
}
