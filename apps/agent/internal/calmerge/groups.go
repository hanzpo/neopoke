package calmerge

import (
	"sort"
	"strings"
	"time"

	"github.com/hanzpo/neopoke/apps/agent/internal/google"
)

var common = map[string]bool{
	"due": true, "deadline": true, "assignment": true, "quiz": true, "midterm": true, "exam": true, "final": true,
	"test": true, "tutorial": true, "lecture": true, "appointment": true, "meeting": true, "event": true, "with": true,
	"from": true, "your": true, "the": true, "and": true, "for": true, "submission": true, "submit": true, "project": true,
	"class": true, "session": true, "online": true, "round": true, "registration": true, "call": true, "interview": true,
	"programming": true, "question": true, "this": true, "that": true, "week": true, "day": true, "lab": true,
}

// tokens is a title's words that can tie two entries together: course codes like
// "cs240", item codes like "pq2", and uncommon words of four letters or more.
func tokens(summary string) map[string]bool {
	out := map[string]bool{}
	for _, w := range strings.Fields(google.NormalizeSummary(summary)) {
		letters, digits := false, false
		for _, r := range w {
			if r >= '0' && r <= '9' {
				digits = true
			} else {
				letters = true
			}
		}
		if (letters && digits) || (letters && len(w) >= 4 && !common[w]) {
			out[w] = true
		}
	}
	return out
}

// Related is whether two entries could be the same thing and worth asking the model:
// within a week, and sharing a telling word or starting at the same moment.
func Related(a, b google.EventOut) bool {
	d := At(a).Sub(At(b))
	if d > Window || d < -Window {
		return false
	}
	if At(a).Equal(At(b)) {
		return true
	}
	ta := tokens(a.Summary)
	for w := range tokens(b.Summary) {
		if ta[w] {
			return true
		}
	}
	return false
}

// Eligible is an entry a merge may ever touch.
func Eligible(e google.EventOut) bool { return !e.Recurring && !e.Invited && !At(e).IsZero() }

// Groups is the sets of related eligible entries, each in start order, largest first
// capped at max entries.
func Groups(events []google.EventOut, max int) [][]google.EventOut {
	var es []google.EventOut
	for _, e := range events {
		if Eligible(e) {
			es = append(es, e)
		}
	}
	parent := make([]int, len(es))
	for i := range parent {
		parent[i] = i
	}
	var find func(int) int
	find = func(i int) int {
		if parent[i] != i {
			parent[i] = find(parent[i])
		}
		return parent[i]
	}
	for i := range es {
		for j := i + 1; j < len(es); j++ {
			if Related(es[i], es[j]) {
				parent[find(i)] = find(j)
			}
		}
	}
	byRoot := map[int][]google.EventOut{}
	var roots []int
	for i, e := range es {
		r := find(i)
		if byRoot[r] == nil {
			roots = append(roots, r)
		}
		byRoot[r] = append(byRoot[r], e)
	}
	var out [][]google.EventOut
	for _, r := range roots {
		g := byRoot[r]
		if len(g) < 2 || len(g) > max {
			continue
		}
		sort.SliceStable(g, func(i, j int) bool { return At(g[i]).Before(At(g[j])) })
		out = append(out, g)
	}
	return out
}

// Similar is the entries a new one might duplicate.
func Similar(summary string, start time.Time, events []google.EventOut) []google.EventOut {
	probe := google.EventOut{Summary: summary, StartAt: start.UTC().Format(time.RFC3339)}
	var out []google.EventOut
	for _, e := range events {
		if Eligible(e) && Related(probe, e) {
			out = append(out, e)
		}
	}
	return out
}
