package memory

import (
	"crypto/rand"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/hanzpo/neopoke/apps/agent/internal/owner"
	"github.com/hanzpo/neopoke/apps/agent/internal/tz"
	"github.com/hanzpo/neopoke/apps/agent/internal/vault"
)

// NotesDir is where neo's memory lives in Hanz's vault.
const NotesDir = "agents/neo"

// Topics are the notes facts go in, one per topic.
var Topics = []string{"preferences", "about", "goals", "school", "people", "projects", "for-now"}

const forgottenTopic = "forgotten"

var titles = map[string]string{
	"preferences": "Preferences",
	"about":       "About {{owner}}",
	"goals":       "Goals",
	"school":      "School",
	"people":      "People",
	"projects":    "Projects",
	"for-now":     "For now",
	"forgotten":   "Forgotten",
}

func isTopic(t string) bool {
	for _, x := range Topics {
		if x == t {
			return true
		}
	}
	return false
}

// files are topic notes whose plain name is taken elsewhere in Hanz's vault, where
// names must be unique for [[links]] to resolve.
var files = map[string]string{"goals": "neo-goals"}

// Overview is the folder's hub note, named like the vault's other domain hubs.
const Overview = NotesDir + "/neo-overview.md"

func notePath(topic string) string {
	if f, ok := files[topic]; ok {
		return NotesDir + "/" + f + ".md"
	}
	return NotesDir + "/" + topic + ".md"
}

// topicOfFile is the topic a note file holds.
func topicOfFile(name string) string {
	name = strings.TrimSuffix(name, ".md")
	for t, f := range files {
		if f == name {
			return t
		}
	}
	return name
}

// kindOf is the kind of fact a note holds.
func kindOf(topic string) string {
	switch topic {
	case "preferences":
		return Preference
	case "goals":
		return Goal
	case "for-now":
		return Ephemeral
	}
	return KindFact
}

// topicFor is the note a fact goes in: by kind, then by the extractor's topic for plain facts.
func topicFor(kind, topic string) string {
	switch kind {
	case Preference:
		return "preferences"
	case Goal:
		return "goals"
	case Ephemeral:
		return "for-now"
	}
	switch topic {
	case "school", "people", "projects":
		return topic
	}
	return "about"
}

// entry is one fact line: `- <text> [since:: d] [expires:: d] ^<id>`.
type entry struct {
	Text, Since, Expires, Forgotten, ID string
}

var (
	bulletRe = regexp.MustCompile(`^\s*[-*+]\s+(.*)$`)
	blockRe  = regexp.MustCompile(`\s*\^([A-Za-z0-9-]+)\s*$`)
	fieldRe  = regexp.MustCompile(`\s*\[(since|expires|forgotten)::\s*([^\]]*)\]`)
)

func parseEntry(line string) (entry, bool) {
	m := bulletRe.FindStringSubmatch(line)
	if m == nil {
		return entry{}, false
	}
	rest := m[1]
	var e entry
	if b := blockRe.FindStringSubmatchIndex(rest); b != nil {
		e.ID = rest[b[2]:b[3]]
		rest = rest[:b[0]]
	}
	for _, f := range fieldRe.FindAllStringSubmatch(rest, -1) {
		v := jsTrim(f[2])
		switch f[1] {
		case "since":
			e.Since = v
		case "expires":
			e.Expires = v
		case "forgotten":
			e.Forgotten = v
		}
	}
	e.Text = jsTrim(fieldRe.ReplaceAllString(rest, ""))
	if e.Text == "" {
		return entry{}, false
	}
	return e, true
}

func (e entry) String() string {
	var b strings.Builder
	b.WriteString("- " + e.Text)
	if e.Since != "" {
		b.WriteString(" [since:: " + e.Since + "]")
	}
	if e.Expires != "" {
		b.WriteString(" [expires:: " + e.Expires + "]")
	}
	if e.Forgotten != "" {
		b.WriteString(" [forgotten:: " + e.Forgotten + "]")
	}
	if e.ID != "" {
		b.WriteString(" ^" + e.ID)
	}
	return b.String()
}

const idChars = "abcdefghijklmnopqrstuvwxyz0123456789"

func newBlockID() string {
	b := make([]byte, 6)
	rand.Read(b)
	for i := range b {
		b[i] = idChars[int(b[i])%len(idChars)]
	}
	return string(b)
}

// oneLine makes text fit on one bullet line.
func oneLine(s string) string { return jsTrim(strings.Join(strings.Fields(s), " ")) }

func day(t time.Time) string { return t.In(tz.Loc).Format("2006-01-02") }

// dayOf is the Toronto date of an ISO time ("" for nil).
func dayOf(iso *string) string {
	if iso == nil || *iso == "" {
		return ""
	}
	t := tz.ParseISO(*iso)
	if t.IsZero() {
		return ""
	}
	return day(t)
}

// endOf is the last minute of a YYYY-MM-DD in Toronto as ISO, nil when d is not a date.
func endOf(d string) *string {
	t, err := time.ParseInLocation("2006-01-02", d, tz.Loc)
	if err != nil {
		return nil
	}
	s := t.Add(24*time.Hour - time.Minute).UTC().Format("2006-01-02T15:04:05.000Z")
	return &s
}

func words(s string) map[string]bool {
	out := map[string]bool{}
	for _, w := range strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
		out[w] = true
	}
	return out
}

func normText(s string) string {
	return strings.Join(strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }), " ")
}

// similarity is the Jaccard overlap of two sentences' words.
func similarity(a, b string) float64 {
	wa, wb := words(a), words(b)
	if len(wa) == 0 || len(wb) == 0 {
		return 0
	}
	both := 0
	for w := range wa {
		if wb[w] {
			both++
		}
	}
	return float64(both) / float64(len(wa)+len(wb)-both)
}

func overlap(a, b string) int {
	wa, wb := words(a), words(b)
	name := strings.ToLower(owner.Name())
	n := 0
	for w := range wa {
		if len(w) > 3 && w != name && w != name+"'s" && wb[w] {
			n++
		}
	}
	return n
}

// doc is a note being edited: its lines and the version it was read at.
type doc struct {
	path  string
	file  *vault.File
	lines []string
	dirty bool
}

func newDoc(path, title string, today string) *doc {
	text := "---\ntags: [neo, kb, memory]\ntype: memory\nupdated: " + today + "\n---\n\n# " + title + "\n"
	return &doc{path: path, lines: strings.Split(text, "\n"), dirty: true}
}

func (d *doc) text() string { return strings.Join(d.lines, "\n") }

type item struct {
	idx int
	e   entry
}

// items are the note's fact lines, frontmatter and code skipped.
func (d *doc) items() []item {
	out := []item{}
	start := 0
	if len(d.lines) > 0 && strings.TrimSpace(d.lines[0]) == "---" {
		for i := 1; i < len(d.lines); i++ {
			if strings.TrimSpace(d.lines[i]) == "---" {
				start = i + 1
				break
			}
		}
	}
	fence := false
	for i := start; i < len(d.lines); i++ {
		if strings.HasPrefix(strings.TrimSpace(d.lines[i]), "```") {
			fence = !fence
			continue
		}
		if fence {
			continue
		}
		if e, ok := parseEntry(d.lines[i]); ok {
			out = append(out, item{i, e})
		}
	}
	return out
}

func (d *doc) find(id string) int {
	for _, it := range d.items() {
		if it.e.ID == id {
			return it.idx
		}
	}
	return -1
}

func (d *doc) set(i int, e entry) {
	if d.lines[i] != e.String() {
		d.lines[i] = e.String()
		d.dirty = true
	}
}

func (d *doc) remove(i int) {
	d.lines = append(d.lines[:i:i], d.lines[i+1:]...)
	d.dirty = true
}

// add puts a line after the note's last line, a blank line after a heading.
func (d *doc) add(lines ...string) {
	end := len(d.lines)
	for end > 0 && strings.TrimSpace(d.lines[end-1]) == "" {
		end--
	}
	ins := []string{}
	if end > 0 && strings.HasPrefix(strings.TrimSpace(d.lines[end-1]), "#") {
		ins = append(ins, "")
	}
	ins = append(ins, lines...)
	rest := append([]string{}, d.lines[end:]...)
	if len(rest) == 0 {
		rest = []string{""}
	}
	d.lines = append(append(d.lines[:end:end], ins...), rest...)
	d.dirty = true
}

func (d *doc) touch(today string) {
	if len(d.lines) == 0 || strings.TrimSpace(d.lines[0]) != "---" {
		return
	}
	for i := 1; i < len(d.lines); i++ {
		l := strings.TrimSpace(d.lines[i])
		if l == "---" {
			return
		}
		if strings.HasPrefix(l, "updated:") {
			d.lines[i] = "updated: " + today
			return
		}
	}
}
