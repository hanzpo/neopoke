// Package jev is a typed client for TypeSafe's System One API (Jev):
// POST {base}/v1/systemone. Jev answers bounded questions with calibrated
// probabilities; it never generates text.
package jev

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Question types: "noul" (boolean), "choice", "score".
type Question struct {
	Type         string `json:"type"`
	Instructions string `json:"instructions"`
	// Criteria is map[string]string ({"true":..,"false":..}) for noul,
	// map[string]*string (option -> description) for choice, []string for score.
	Criteria any `json:"criteria,omitempty"`
}

// Questions maps a question key to its question.
type Questions map[string]Question

// Noul is a boolean question.
func Noul(instructions string, criteria ...string) Question {
	q := Question{Type: "noul", Instructions: instructions}
	if len(criteria) == 2 {
		q.Criteria = map[string]string{"true": criteria[0], "false": criteria[1]}
	}
	return q
}

// Choice is a choice question; options map key -> description ("" for null).
func Choice(instructions string, options map[string]string) Question {
	c := make(map[string]*string, len(options))
	for k, v := range options {
		if v == "" {
			c[k] = nil
		} else {
			v := v
			c[k] = &v
		}
	}
	return Question{Type: "choice", Instructions: instructions, Criteria: c}
}

// Score is a score question; levels ordered lowest -> highest.
func Score(instructions string, levels ...string) Question {
	return Question{Type: "score", Instructions: instructions, Criteria: levels}
}

// Answer carries whichever fields its type uses.
type Answer struct {
	Type string `json:"type"`
	// noul: P(true), 0..1
	Noul float64 `json:"noul,omitempty"`
	// choice
	Choice        string             `json:"choice,omitempty"`
	Probabilities map[string]float64 `json:"probabilities,omitempty"`
	Confidence    float64            `json:"confidence,omitempty"`
	// score: interpolated across levels, 0..(levels-1)
	Score  float64           `json:"score,omitempty"`
	Legend map[string]string `json:"legend,omitempty"`
}

// MarshalJSON keeps noul/score present even when zero, as the API returns them.
func (a Answer) MarshalJSON() ([]byte, error) {
	m := map[string]any{"type": a.Type}
	switch a.Type {
	case "noul":
		m["noul"] = a.Noul
	case "choice":
		m["choice"] = a.Choice
		m["probabilities"] = a.Probabilities
		m["confidence"] = a.Confidence
	case "score":
		m["score"] = a.Score
		m["legend"] = a.Legend
		m["probabilities"] = a.Probabilities
		m["confidence"] = a.Confidence
	}
	return json.Marshal(m)
}

// Answers maps a question key to its answer.
type Answers map[string]Answer

// Usage is the token count of one call.
type Usage struct {
	InputTokens  int `json:"input_tokens"`
	OutputTokens int `json:"output_tokens"`
}

// Result is one evaluation.
type Result struct {
	Answers   Answers
	Usage     Usage
	LatencyMs int64
	Model     string
}

// Error is a failed call; Status is 0 for network failures.
type Error struct {
	Msg    string
	Status int
	Body   string
}

func (e *Error) Error() string { return e.Msg }

// Evaluator is what callers depend on, so tests can fake Jev.
type Evaluator interface {
	Configured() bool
	Evaluate(ctx context.Context, state any, questions Questions) (*Result, error)
}

// Client calls the API.
type Client struct {
	APIKey     string
	BaseURL    string
	Model      string
	HTTP       *http.Client
	MaxRetries int
	Timeout    time.Duration
	// Sleep is swapped in tests to skip backoff.
	Sleep func(time.Duration)
}

// New reads TYPESAFE_API_KEY and TYPESAFE_BASE_URL from the environment.
func New() *Client {
	base := os.Getenv("TYPESAFE_BASE_URL")
	if base == "" {
		base = "https://api.typesafe.ai"
	}
	return &Client{
		APIKey:     os.Getenv("TYPESAFE_API_KEY"),
		BaseURL:    strings.TrimRight(base, "/"),
		Model:      "jev-latest",
		HTTP:       http.DefaultClient,
		MaxRetries: 3,
		Timeout:    10 * time.Second,
		Sleep:      time.Sleep,
	}
}

// Configured reports whether an API key is set.
func (c *Client) Configured() bool { return c.APIKey != "" }

// Evaluate asks questions about state (a string or anything JSON-encodable).
// 429 and 529 and network failures are retried with backoff.
func (c *Client) Evaluate(ctx context.Context, state any, questions Questions) (*Result, error) {
	if !c.Configured() {
		return nil, &Error{Msg: "TYPESAFE_API_KEY is not set"}
	}
	body, err := json.Marshal(map[string]any{"state": state, "model": c.Model, "questions": questions})
	if err != nil {
		return nil, err
	}
	started := time.Now()
	sleep := c.Sleep
	if sleep == nil {
		sleep = time.Sleep
	}
	httpc := c.HTTP
	if httpc == nil {
		httpc = http.DefaultClient
	}
	for attempt := 0; ; {
		rctx, cancel := context.WithTimeout(ctx, c.Timeout)
		req, _ := http.NewRequestWithContext(rctx, http.MethodPost, strings.TrimRight(c.BaseURL, "/")+"/v1/systemone", bytes.NewReader(body))
		req.Header.Set("content-type", "application/json")
		req.Header.Set("authorization", "Bearer "+c.APIKey)
		res, err := httpc.Do(req)
		if err != nil {
			cancel()
			if attempt++; attempt <= c.MaxRetries {
				sleep(backoff(attempt))
				continue
			}
			return nil, &Error{Msg: "jev request failed: " + err.Error()}
		}
		raw, _ := io.ReadAll(res.Body)
		res.Body.Close()
		cancel()
		if res.StatusCode == 429 || res.StatusCode == 529 {
			if attempt++; attempt <= c.MaxRetries {
				sleep(backoff(attempt))
				continue
			}
		}
		if res.StatusCode < 200 || res.StatusCode > 299 {
			text := string(raw)
			if len(text) > 300 {
				text = text[:300]
			}
			return nil, &Error{Msg: fmt.Sprintf("jev %d: %s", res.StatusCode, text), Status: res.StatusCode, Body: string(raw)}
		}
		var out struct {
			Model   string  `json:"model"`
			Answers Answers `json:"answers"`
			Usage   Usage   `json:"usage"`
		}
		if err := json.Unmarshal(raw, &out); err != nil {
			return nil, &Error{Msg: "jev: bad response: " + err.Error()}
		}
		return &Result{Answers: out.Answers, Usage: out.Usage, LatencyMs: time.Since(started).Milliseconds(), Model: out.Model}, nil
	}
}

func backoff(attempt int) time.Duration {
	ms := min(4000.0, 250*float64(int(1)<<attempt)) + rand.Float64()*100
	return time.Duration(ms * float64(time.Millisecond))
}

// DecisionRecord is one JSONL line of the decision log: the eval set, joined
// later with what actually happened.
type DecisionRecord struct {
	TS           string         `json:"ts"`
	Site         string         `json:"site"`
	StateHash    string         `json:"stateHash"`
	StatePreview string         `json:"statePreview"`
	Questions    []string       `json:"questions"`
	Answers      Answers        `json:"answers"`
	LatencyMs    int64          `json:"latencyMs"`
	Usage        Usage          `json:"usage"`
	Meta         map[string]any `json:"meta,omitempty"`
}

// DecisionLog appends every Jev decision to a JSONL file.
type DecisionLog struct {
	Path string
	mu   sync.Mutex
}

// NewDecisionLog logs to path.
func NewDecisionLog(path string) *DecisionLog { return &DecisionLog{Path: path} }

// DefaultLogPath is $NEOPOKE_DECISIONS, else $NEOPOKE_HOME/decisions.jsonl.
func DefaultLogPath() string {
	if p := os.Getenv("NEOPOKE_DECISIONS"); p != "" {
		return p
	}
	home := os.Getenv("NEOPOKE_HOME")
	if home == "" {
		home = filepath.Join(os.Getenv("HOME"), ".neopoke")
	}
	return filepath.Join(home, "decisions.jsonl")
}

// Record appends one decision. Logging never breaks a decision, so errors are dropped.
func (l *DecisionLog) Record(site string, state any, questions Questions, res *Result, meta map[string]any) DecisionRecord {
	var serialized string
	if s, ok := state.(string); ok {
		serialized = s
	} else {
		serialized = stringify(state)
	}
	sum := sha256.Sum256([]byte(serialized))
	keys := make([]string, 0, len(questions))
	for k := range questions {
		keys = append(keys, k)
	}
	sortStrings(keys)
	rec := DecisionRecord{
		TS:           time.Now().UTC().Format("2006-01-02T15:04:05.000Z"),
		Site:         site,
		StateHash:    hex.EncodeToString(sum[:])[:16],
		StatePreview: truncateUTF16(serialized, 200),
		Questions:    keys,
		Meta:         meta,
	}
	if res != nil {
		rec.Answers, rec.LatencyMs, rec.Usage = res.Answers, res.LatencyMs, res.Usage
	}
	if l == nil || l.Path == "" {
		return rec
	}
	line := []byte(stringify(rec))
	l.mu.Lock()
	defer l.mu.Unlock()
	_ = os.MkdirAll(filepath.Dir(l.Path), 0o755)
	f, err := os.OpenFile(l.Path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return rec
	}
	_, _ = f.Write(append(line, '\n'))
	_ = f.Close()
	return rec
}

// stringify is JSON.stringify: compact, no HTML escaping.
func stringify(v any) string {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if enc.Encode(v) != nil {
		return ""
	}
	return strings.TrimSuffix(b.String(), "\n")
}

func sortStrings(s []string) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j] < s[j-1]; j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
}

// truncateUTF16 cuts s to n UTF-16 code units at most, like JS's slice, without
// splitting a rune.
func truncateUTF16(s string, n int) string {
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
