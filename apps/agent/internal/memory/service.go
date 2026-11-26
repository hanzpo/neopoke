package memory

// Orchestrates memory: recall before a turn, ingest after it.

import (
	"context"
	"fmt"
	"log"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hanzpo/neopoke/apps/agent/internal/jev"
	"github.com/hanzpo/neopoke/apps/agent/internal/vault"
)

// ExtractFunc turns a message into fact sentences (see Extractor.Extract).
type ExtractFunc func(ctx context.Context, prompt string, recent []Turn) ([]Extracted, error)

// Options configure a Service.
type Options struct {
	Jev jev.Evaluator
	Log *jev.DecisionLog
	// EphemeralTTLDays is how long ephemeral facts live (21 when zero).
	EphemeralTTLDays float64
	// Extract is the generation step; nil uses a default Extractor (real pi).
	Extract ExtractFunc
	// Generate runs the consolidation prompt; nil uses a toolless pi on the extract model.
	Generate GenerateFunc
}

// GenerateFunc answers a system prompt and a user message with text.
type GenerateFunc func(ctx context.Context, system, user string) (string, error)

// Service recalls and ingests facts.
type Service struct {
	Store    *Store
	jev      jev.Evaluator
	log      *jev.DecisionLog
	ttl      float64
	extract  ExtractFunc
	generate GenerateFunc

	notes atomic.Pointer[vault.Vault]
	// mu serialises note writes and syncs.
	mu    sync.Mutex
	stamp string
	now   func() time.Time
	// beforeSave runs just before a note is saved (tests).
	beforeSave func(path string)
}

// NewService wires a store to Jev and the decision log.
func NewService(store *Store, o Options) *Service {
	ttl := o.EphemeralTTLDays
	if ttl == 0 {
		ttl = 21
	}
	ex := o.Extract
	if ex == nil {
		ex = (&Extractor{}).Extract
	}
	gen := o.Generate
	if gen == nil {
		gen = (&Extractor{Timeout: 5 * time.Minute}).Generate
	}
	return &Service{Store: store, jev: o.Jev, log: o.Log, ttl: ttl, extract: ex, generate: gen, now: time.Now}
}

func (s *Service) configured() bool { return s.jev != nil && s.jev.Configured() }

// Recall returns the facts worth injecting for this prompt. Empty when nothing
// matches or Jev is unavailable. Facts in skip (already shown to this session)
// are not candidates.
func (s *Service) Recall(ctx context.Context, prompt string, recent []Turn, skip map[int64]bool) []RecallPick {
	// Lexical hits first, then the rest of the live facts (newest first) up to a cap.
	// Jev judges relevance semantically, so small stores are sent whole.
	if s.notes.Load() != nil && s.mu.TryLock() {
		if err := s.syncIfChanged(ctx); err != nil {
			log.Printf("[memory] sync: %v", err)
		}
		s.mu.Unlock()
	}
	last := recent
	if len(last) > 2 {
		last = last[len(last)-2:]
	}
	texts := make([]string, len(last))
	for i, t := range last {
		texts[i] = t.Text
	}
	candidates := []*Fact{}
	for _, f := range s.candidates(prompt+" "+strings.Join(texts, " "), 60) {
		if !skip[f.ID] {
			candidates = append(candidates, f)
		}
	}
	if len(candidates) == 0 {
		return []RecallPick{}
	}
	if !s.configured() {
		n := min(3, len(candidates))
		out := make([]RecallPick, n)
		for i := range n {
			out[i] = RecallPick{Fact: candidates[i], Score: 1}
		}
		return out
	}
	ids := make([]int64, len(candidates))
	for i, c := range candidates {
		ids[i] = c.ID
	}
	state := struct {
		Prompt       string  `json:"prompt"`
		RecentTurns  []Turn  `json:"recent_turns"`
		CandidateIDs []int64 `json:"candidate_ids"`
	}{prompt, nonNil(recent), ids}
	questions := RelevanceQuestions(candidates)
	res, err := s.jev.Evaluate(ctx, state, questions)
	if err != nil {
		log.Printf("[memory] recall jev error: %s", err.Error())
		return []RecallPick{}
	}
	picks := DecideRecall(candidates, res.Answers, 5, 1.0)
	picked := make([]int64, len(picks))
	for i, p := range picks {
		picked[i] = p.Fact.ID
	}
	s.log.Record("memory.recall", state, questions, res, map[string]any{"picked": picked})
	return picks
}

func nonNil(t []Turn) []Turn {
	if t == nil {
		return []Turn{}
	}
	return t
}

// candidates is FTS hits first, then remaining live facts newest-first, deduped, capped.
func (s *Service) candidates(query string, limit int) []*Fact {
	seen := map[int64]bool{}
	out := []*Fact{}
	for _, f := range append(s.Store.Search(query, limit), s.Store.Live(limit)...) {
		if seen[f.ID] {
			continue
		}
		seen[f.ID] = true
		out = append(out, f)
		if len(out) >= limit {
			break
		}
	}
	return out
}

// RenderBlock renders picks for the manager's prompt.
func (s *Service) RenderBlock(picks []RecallPick) string { return RenderMemoryBlock(picks) }

// Ingest runs after a turn: gate with Jev, extract if warranted, store with
// supersede. Returns the stored facts. source is "auto" when empty.
func (s *Service) Ingest(ctx context.Context, prompt string, recent []Turn, source string) ([]*Fact, error) {
	if source == "" {
		source = "auto"
	}
	extract := ExplicitRemember(prompt)
	if !extract {
		if !s.configured() {
			return []*Fact{}, nil
		}
		state := struct {
			Prompt      string `json:"prompt"`
			RecentTurns []Turn `json:"recent_turns"`
		}{prompt, nonNil(recent)}
		res, err := s.jev.Evaluate(ctx, state, GateQuestions())
		if err != nil {
			log.Printf("[memory] gate jev error: %s", err.Error())
			return []*Fact{}, nil
		}
		gate := DecideGate(res.Answers, 0.5)
		extract = gate.Extract
		s.log.Record("memory.gate", state, GateQuestions(), res, map[string]any{"extract": gate.Extract, "kind": gate.Kind, "p": gate.P})
	}
	if !extract {
		return []*Fact{}, nil
	}
	extracted, err := s.extract(ctx, prompt, recent)
	if err != nil {
		return nil, err
	}
	stored := []*Fact{}
	for _, e := range extracted {
		f, err := s.RememberTopic(ctx, e.Text, e.Kind, e.Topic, source)
		if err == ErrForgotten {
			continue
		}
		if err != nil {
			return stored, err
		}
		stored = append(stored, f)
	}
	return stored, nil
}

// Remember stores a fact, replacing an existing one if Jev says it's a
// restatement or update. source is "tool" when empty.
func (s *Service) Remember(ctx context.Context, text, kind, source string) (*Fact, error) {
	return s.RememberTopic(ctx, text, kind, "", source)
}

// RememberTopic is Remember with the extractor's topic, which picks the note for plain
// facts. With a vault the fact is written to its note first; ErrForgotten means Hanz
// asked to forget it.
func (s *Service) RememberTopic(ctx context.Context, text, kind, topic, source string) (*Fact, error) {
	if source == "" {
		source = "tool"
	}
	if s.notes.Load() == nil {
		replaces := s.supersedes(ctx, text)
		ttl := 0.0
		if kind == Ephemeral {
			ttl = s.ttl
		}
		fact, err := s.Store.Insert(text, kind, source, ttl)
		if err != nil {
			return nil, err
		}
		return fact, s.replaced(fact, replaces)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.syncIfChanged(ctx); err != nil {
		log.Printf("[memory] sync: %v", err)
	}
	text = oneLine(text)
	if s.forgotten(ctx, text) {
		return nil, ErrForgotten
	}
	b := s.batch()
	var out *Fact
	if err := b.remember(text, kind, topic, source, s.supersedes(ctx, text), "", "", &out); err != nil {
		return nil, err
	}
	if err := b.commit(ctx, true); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *Service) replaced(fact *Fact, replaces int64) error {
	note := ""
	if replaces != 0 {
		if err := s.Store.Supersede(replaces, fact.ID); err != nil {
			return err
		}
		note = fmt.Sprintf(", replaces #%d", replaces)
	}
	log.Printf("[memory] +#%d (%s%s) %s", fact.ID, fact.Kind, note, fact.Text)
	return nil
}

// supersedes is the id of the live fact text restates or updates (0 for none), per Jev.
func (s *Service) supersedes(ctx context.Context, text string) int64 {
	similar := s.candidates(text, 30)
	if len(similar) == 0 || !s.configured() {
		return 0
	}
	type existing struct {
		ID   int64  `json:"id"`
		Text string `json:"text"`
	}
	ex := make([]existing, len(similar))
	for i, f := range similar {
		ex[i] = existing{f.ID, f.Text}
	}
	state := struct {
		NewFact  string     `json:"new_fact"`
		Existing []existing `json:"existing"`
	}{text, ex}
	questions := jev.Questions{"s": SupersedeQuestion(similar)}
	res, err := s.jev.Evaluate(ctx, state, questions)
	if err != nil {
		log.Printf("[memory] supersede jev error: %s", err.Error())
		return 0
	}
	replaces := DecideSupersede(res.Answers["s"], 0.6)
	var meta any
	if replaces != 0 {
		meta = replaces
	}
	s.log.Record("memory.supersede", state, questions, res, map[string]any{"replaces": meta})
	return replaces
}
