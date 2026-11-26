package memory

// Turn a message (plus a little context) into self-contained fact sentences.
// Only called when Jev's gate says the message contains something durable,
// so this LLM call is rare. Uses a toolless, extension-free pi run pinned to
// the cheap `extract` model from models.yaml (Jev cannot generate text; this is
// the one generation step).

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"github.com/hanzpo/neopoke/apps/agent/internal/models"
	"github.com/hanzpo/neopoke/apps/agent/internal/owner"
)

// Extracted is one fact sentence, its kind, and for plain facts the note it belongs in.
type Extracted struct {
	Text  string `json:"text"`
	Kind  string `json:"kind"`
	Topic string `json:"topic,omitempty"`
}

// ExtractSystem is the extractor's system prompt.
func ExtractSystem() string { return owner.Fill(extractSystem) }

const extractSystem = `You extract durable facts about {{owner}} from one chat message.
Output ONLY a JSON array of objects: {"text": string, "kind": "preference"|"fact"|"goal"|"ephemeral", "topic": "about"|"school"|"people"|"projects"}.
Rules:
- "topic" is "school" for courses, terms and exams, "people" for someone in their life, "projects" for things they build or run, else "about".
- Each "text" is one self-contained third-person sentence about {{owner}}, understandable with no context, e.g. "{{owner}} prefers spaces over tabs."
- Only include things that would still be true and useful weeks from now, or mark them "ephemeral" if they expire within weeks.
- Do not include questions, requests, opinions about the assistant, or restatements of the recent turns unless the message confirms them.
- If nothing qualifies, output [].`

// Extractor runs `pi -p` without tools to extract facts.
type Extractor struct {
	// Bin is the pi executable ("pi" when empty).
	Bin string
	// Model overrides $NEOPOKE_EXTRACT_MODEL and models.yaml's extract role.
	Model string
	// Timeout kills the run (60s when zero).
	Timeout time.Duration
	// Run executes bin with args and returns its stdout; nil runs the process.
	// A run that fails still returns whatever it printed.
	Run func(ctx context.Context, bin string, args []string) (string, error)
}

// ExtractArgs is pi's argv (after the binary) for one extraction.
func ExtractArgs(model, prompt string, recent []Turn) []string {
	ctx := ""
	if len(recent) > 0 {
		lines := make([]string, len(recent))
		for i, t := range recent {
			lines[i] = t.Role + ": " + t.Text
		}
		ctx = "Recent turns for context (do not extract from these):\n" + strings.Join(lines, "\n") + "\n\n"
	}
	user := ctx + "Message from " + owner.Name() + ":\n\"\"\"\n" + prompt + "\n\"\"\""
	return []string{"-p", "--no-tools", "--no-extensions", "--no-session", "--model", model, "--system-prompt", ExtractSystem(), user}
}

// Extract returns the facts in prompt. It errors only when no model can be
// resolved; a failed or timed-out run yields no facts.
func (e *Extractor) Extract(ctx context.Context, prompt string, recent []Turn) ([]Extracted, error) {
	out, err := e.run(ctx, func(model string) []string { return ExtractArgs(model, prompt, recent) })
	if err != nil {
		return nil, err
	}
	return ParseFacts(out), nil
}

// Generate is one toolless pi run with system and user on the extract model.
func (e *Extractor) Generate(ctx context.Context, system, user string) (string, error) {
	return e.run(ctx, func(model string) []string {
		return []string{"-p", "--no-tools", "--no-extensions", "--no-session", "--model", model, "--system-prompt", system, user}
	})
}

func (e *Extractor) run(ctx context.Context, argv func(model string) []string) (string, error) {
	model := e.Model
	if model == "" {
		model = os.Getenv("NEOPOKE_EXTRACT_MODEL")
	}
	if model == "" {
		m, err := models.For("extract")
		if err != nil {
			return "", err
		}
		model = m
	}
	bin := e.Bin
	if bin == "" {
		bin = "pi"
	}
	timeout := e.Timeout
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	run := e.Run
	if run == nil {
		run = runProcess
	}
	rctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	out, _ := run(rctx, bin, argv(model))
	return out, nil
}

// runProcess runs bin with stdin closed and stderr discarded, SIGTERM on cancel.
func runProcess(ctx context.Context, bin string, args []string) (string, error) {
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = 5 * time.Second
	var out bytes.Buffer
	cmd.Stdout = &out
	err := cmd.Run()
	return out.String(), err
}

var kinds = map[string]bool{Preference: true, KindFact: true, Goal: true, Ephemeral: true}

// ParseFacts is a tolerant parse: it reads the first '[' to the last ']' as a JSON array.
func ParseFacts(raw string) []Extracted {
	out := []Extracted{}
	start := strings.Index(raw, "[")
	end := strings.LastIndex(raw, "]")
	if start < 0 || end <= start {
		return out
	}
	var arr []any
	if err := json.Unmarshal([]byte(raw[start:end+1]), &arr); err != nil {
		return out
	}
	for _, x := range arr {
		m, ok := x.(map[string]any)
		if !ok {
			continue
		}
		text, ok := m["text"].(string)
		if !ok || utf16Len(jsTrim(text)) <= 3 {
			continue
		}
		kind, _ := m["kind"].(string)
		if !kinds[kind] {
			kind = KindFact
		}
		topic, _ := m["topic"].(string)
		switch topic {
		case "school", "people", "projects":
		default:
			topic = ""
		}
		out = append(out, Extracted{Text: jsTrim(text), Kind: kind, Topic: topic})
	}
	return out
}
