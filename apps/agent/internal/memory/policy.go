package memory

// Pure decision logic for memory. Jev decides; code applies thresholds.
// Questions follow docs.typesafe.ai: full judgment in instructions, state
// referenced by backtick path, literal criteria, speculative fan-out.

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/hanzpo/neopoke/apps/agent/internal/jev"
	"github.com/hanzpo/neopoke/apps/agent/internal/owner"
)

// Turn is one recent exchange line given to Jev and the extractor.
type Turn struct {
	Role string `json:"role"` // user | assistant
	Text string `json:"text"`
}

// ---- write gate: does this message contain something worth remembering? ----

// GateQuestions ask whether a message holds a durable fact, and what kind.
func GateQuestions() jev.Questions {
	return jev.Questions{
		"has_fact": jev.Noul(
			"Does `prompt` tell us something about "+owner.Name()+" that will still be true weeks from now: a preference, a fact about their life, family, work, tools, or setup, a goal, or a decision? Any message where they ask to remember something counts as true.",
			"`prompt` states a lasting preference, a personal fact (including about family or friends), a tool or setup they use, a goal, or a decision; or they say 'remember', 'note that', or 'for future reference'.",
			"`prompt` is only a question, a request for work, a reaction, small talk, or a state that lasts hours or days like being tired, busy, or hungry.",
		),
		"kind": jev.Choice("If `prompt` contains something to remember, what kind is it? Pick `none` when nothing durable is stated.", map[string]string{
			"preference": "How " + owner.Name() + " likes things done, their tastes, their style rules.",
			"fact":       "A stable fact about their life, work, tools, people, accounts, or setup.",
			"goal":       "Something they are trying to achieve or a plan they have committed to.",
			"ephemeral":  "True only for days or weeks: travel this week, a deadline this month, a current mood.",
			"none":       "Nothing durable is stated.",
		}),
	}
}

// GateDecision is the gate's verdict.
type GateDecision struct {
	Extract bool
	Kind    string // a fact kind or "none"
	P       float64
}

var rememberRe = regexp.MustCompile(`(?i)\b(remember|note that|for future reference|don't forget|keep in mind)\b`)

// ExplicitRemember is the deterministic part: an explicit ask to remember never goes through the model.
func ExplicitRemember(prompt string) bool { return rememberRe.MatchString(prompt) }

// DecideGate applies the thresholds. Extraction is cheap and reversible, so the
// bar is moderate: P(has_fact) >= minP (0.5), or a confident non-none kind with
// P(has_fact) >= 0.35 (the two questions are independent signals; agreement from
// either side is enough).
func DecideGate(a jev.Answers, minP float64) GateDecision {
	kind := a["kind"].Choice
	p := a["has_fact"].Noul
	extract := kind != "none" && (p >= minP || (p >= 0.35 && a["kind"].Confidence >= 0.8))
	return GateDecision{Extract: extract, Kind: kind, P: p}
}

// ---- supersede: does a new fact restate or update an existing one? ----

// SupersedeQuestion asks which candidate (if any) a new fact replaces.
func SupersedeQuestion(candidates []*Fact) jev.Question {
	criteria := map[string]string{
		"none": "`new_fact` is about something different from every existing fact listed in `existing`.",
	}
	for _, c := range candidates {
		criteria[fmt.Sprintf("f%d", c.ID)] = fmt.Sprintf("`new_fact` restates, refines, or updates existing fact #%d: \"%s\"", c.ID, c.Text)
	}
	return jev.Choice("Which fact in `existing` does `new_fact` restate or update, so that the old one should be replaced by the new one? Choose `none` if `new_fact` is genuinely new information.", criteria)
}

var factKeyRe = regexp.MustCompile(`^f(\d+)$`)

// DecideSupersede returns the id of the fact to replace, or 0 for none (ids start at 1).
func DecideSupersede(a jev.Answer, minConf float64) int64 {
	if a.Choice == "none" || a.Confidence < minConf {
		return 0
	}
	m := factKeyRe.FindStringSubmatch(a.Choice)
	if m == nil {
		return 0
	}
	n, _ := strconv.ParseInt(m[1], 10, 64)
	return n
}

// ---- recall: which stored facts matter for this prompt? ----

var relLevels = []string{
	"not relevant to `prompt`",
	"loosely related; might inform tone or assumptions",
	"directly useful for answering `prompt` well",
}

// RelevanceQuestions is one score question per candidate, keyed r<id>.
func RelevanceQuestions(candidates []*Fact) jev.Questions {
	qs := jev.Questions{}
	for _, c := range candidates {
		qs[fmt.Sprintf("r%d", c.ID)] = jev.Score(
			fmt.Sprintf("How relevant is stored fact #%d (\"%s\") to answering `prompt` in the context of `recent_turns`?", c.ID, c.Text),
			relLevels...)
	}
	return qs
}

// RecallPick is a recalled fact and its relevance score.
type RecallPick struct {
	Fact  *Fact
	Score float64
}

// DecideRecall keeps facts whose expected relevance level (Jev's score, 0-2) is
// at least minScore, best first, capped at max. Scoring by the expected level
// rather than the most probable one drops the coin-flip "loosely related" picks
// that otherwise ride along on most messages.
func DecideRecall(candidates []*Fact, answers jev.Answers, max int, minScore float64) []RecallPick {
	picks := []RecallPick{}
	for _, c := range candidates {
		a, ok := answers[fmt.Sprintf("r%d", c.ID)]
		if !ok {
			continue
		}
		if a.Score >= minScore {
			picks = append(picks, RecallPick{Fact: c, Score: a.Score})
		}
	}
	sort.SliceStable(picks, func(i, j int) bool { return picks[i].Score > picks[j].Score })
	if len(picks) > max {
		picks = picks[:max]
	}
	return picks
}

// RenderMemoryBlock renders recalled facts for the manager's prompt ("" for none).
func RenderMemoryBlock(picks []RecallPick) string {
	if len(picks) == 0 {
		return ""
	}
	lines := []string{"[memory] Things you know about " + owner.Name() + " from earlier conversations:"}
	for _, p := range picks {
		lines = append(lines, fmt.Sprintf("- (#%d) %s", p.Fact.ID, p.Fact.Text))
	}
	lines = append(lines, "[/memory]")
	return strings.Join(lines, "\n")
}
