package history

// Search past conversations: FTS candidates, Jev picks the ones that answer the question.

import (
	"context"
	"fmt"
	"log"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/hanzpo/neopoke/apps/agent/internal/jev"
	"github.com/hanzpo/neopoke/apps/agent/internal/owner"
	"github.com/hanzpo/neopoke/apps/agent/internal/tz"
)

var levels = []string{"does not answer `query`", "partly relevant to `query`", "directly answers `query`"}

// Result is a picked hit and its Jev score.
type Result struct {
	Hit   *Hit
	Score float64
}

// Service searches history with Jev's help.
type Service struct {
	Store *Store
	jev   jev.Evaluator
	log   *jev.DecisionLog
}

// NewService wires a store to Jev and the decision log.
func NewService(store *Store, j jev.Evaluator, l *jev.DecisionLog) *Service {
	return &Service{Store: store, jev: j, log: l}
}

func firstN(hits []*Hit, n int) []Result {
	n = min(n, len(hits))
	out := make([]Result, n)
	for i := range n {
		out[i] = Result{Hit: hits[i], Score: 1}
	}
	return out
}

type excerpt struct {
	ID      int64    `json:"id"`
	When    string   `json:"when"`
	Role    string   `json:"role"`
	Text    string   `json:"text"`
	Context []string `json:"context"`
}

// Search returns up to max turns that help answer query (8 in the API).
func (s *Service) Search(ctx context.Context, query string, max int) []Result {
	hits := s.Store.Search(query, 30, 1)
	if len(hits) == 0 {
		return []Result{}
	}
	if s.jev == nil || !s.jev.Configured() {
		return firstN(hits, max)
	}
	exs := make([]excerpt, len(hits))
	questions := jev.Questions{}
	for i, h := range hits {
		c := []string{}
		for _, t := range append(append([]*Turn{}, h.Before...), h.After...) {
			c = append(c, t.Role+": "+sliceUTF16(t.Text, 200))
		}
		exs[i] = excerpt{h.ID, h.TS, h.Role, sliceUTF16(h.Text, 500), c}
		questions[fmt.Sprintf("h%d", h.ID)] = jev.Score(fmt.Sprintf("Does excerpt id %d in `excerpts` (with its context) help answer `query`?", h.ID), levels...)
	}
	state := struct {
		Query    string    `json:"query"`
		Excerpts []excerpt `json:"excerpts"`
	}{query, exs}
	res, err := s.jev.Evaluate(ctx, state, questions)
	if err != nil {
		log.Printf("[history] jev error: %s", err.Error())
		return firstN(hits, max)
	}
	picked := []Result{}
	for _, h := range hits {
		a, ok := res.Answers[fmt.Sprintf("h%d", h.ID)]
		if !ok {
			continue
		}
		if argmax(a.Probabilities, a.Score) >= 1 {
			picked = append(picked, Result{Hit: h, Score: a.Score})
		}
	}
	sort.SliceStable(picked, func(i, j int) bool { return picked[i].Score > picked[j].Score })
	if len(picked) > max {
		picked = picked[:max]
	}
	ids := make([]int64, len(picked))
	for i, p := range picked {
		ids[i] = p.Hit.ID
	}
	s.log.Record("history.search", struct {
		Query      string `json:"query"`
		Candidates int    `json:"candidates"`
	}{query, len(hits)}, questions, res, map[string]any{"picked": ids})
	return picked
}

// jsSpaceRe is JavaScript's \s+.
var jsSpaceRe = regexp.MustCompile(`[\t\n\v\f\r \x{a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}\x{feff}]+`)

func squash(s string) string { return jsSpaceRe.ReplaceAllString(s, " ") }

// When renders a turn's timestamp like toLocaleString("en-US", {timeZone:
// "America/Toronto", month: "short", day: "numeric", hour: "numeric", minute: "2-digit"}),
// e.g. "Jan 6, 9:30 AM".
func When(ts string) string {
	t := tz.ParseISO(ts)
	if t.IsZero() {
		return "Invalid Date"
	}
	return t.In(tz.Loc).Format("Jan 2, 3:04 PM")
}

// Render is the dated, grouped rendering for the manager.
func (s *Service) Render(results []Result) string {
	if len(results) == 0 {
		return "nothing in past conversations matches"
	}
	blocks := make([]string, len(results))
	for i, r := range results {
		hit := r.Hit
		var who string
		switch hit.Role {
		case Worker:
			task := "null"
			if hit.TaskID != nil {
				task = strconv.FormatInt(*hit.TaskID, 10)
			}
			who = "worker (task #" + task + ")"
		case Assistant:
			who = "neo"
		case System:
			who = "system"
		default:
			who = owner.Name()
		}
		var ctx []string
		for _, t := range append(append([]*Turn{}, hit.Before...), hit.After...) {
			role := t.Role
			if role == Assistant {
				role = "neo"
			}
			ctx = append(ctx, "    "+role+": "+squash(sliceUTF16(t.Text, 160)))
		}
		b := "[" + When(hit.TS) + "] " + who + ": " + squash(sliceUTF16(hit.Text, 400))
		if len(ctx) > 0 {
			b += "\n" + strings.Join(ctx, "\n")
		}
		blocks[i] = b
	}
	return strings.Join(blocks, "\n\n")
}

// argmax is the integer probability key with the highest probability (lowest
// index wins a tie), else round(fallback).
func argmax(probs map[string]float64, fallback float64) int {
	keys := []int{}
	byKey := map[int]float64{}
	for k, p := range probs {
		f, err := strconv.ParseFloat(k, 64)
		if err != nil || f != math.Trunc(f) || math.IsInf(f, 0) {
			continue
		}
		keys = append(keys, int(f))
		byKey[int(f)] = p
	}
	sort.Ints(keys)
	best, bestP := -1, -1.0
	for _, k := range keys {
		if byKey[k] > bestP {
			bestP, best = byKey[k], k
		}
	}
	if best >= 0 {
		return best
	}
	return int(math.Floor(fallback + 0.5))
}

// sliceUTF16 is JavaScript's s.slice(0, n): at most n UTF-16 code units, never
// splitting a rune.
func sliceUTF16(s string, n int) string {
	if len(s) <= n {
		return s
	}
	units := 0
	for i, r := range s {
		w := 1
		if r >= 0x10000 {
			w = 2
		}
		if units+w > n {
			return s[:i]
		}
		units += w
	}
	return s
}

// RenderRecent renders the end of a room's chat for a fresh manager session,
// oldest first ("" for none). Each turn is cut to perTurn characters; whole turns
// are dropped from the oldest end until the block fits in budget.
func RenderRecent(turns []*Turn, perTurn, budget int) string {
	lines := []string{}
	used := 0
	for i := len(turns) - 1; i >= 0; i-- {
		t := turns[i]
		who := owner.Name()
		switch t.Role {
		case Assistant:
			who = "neo"
		case System:
			who = "neo (posted automatically)"
		}
		text := strings.TrimSpace(squash(t.Text))
		if cut := sliceUTF16(text, perTurn); cut != text {
			text = cut + "…"
		}
		line := "[" + When(t.TS) + "] " + who + ": " + text
		if used+len(line) > budget && len(lines) > 0 {
			break
		}
		used += len(line)
		lines = append(lines, line)
	}
	if len(lines) == 0 {
		return ""
	}
	for i, j := 0, len(lines)-1; i < j; i, j = i+1, j-1 {
		lines[i], lines[j] = lines[j], lines[i]
	}
	return "[earlier conversation] The last messages in this chat before this session started, oldest first:\n" +
		strings.Join(lines, "\n") + "\n[/earlier conversation]"
}
