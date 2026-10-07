// Package usage reports usage for the board's home page. Claude's limits come from
// the status line of durable sessions (only Claude Code sees them); OpenCode Go
// reports its own.
package usage

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/hanzpo/neopoke/apps/agent/internal/db"
)

// Window is one Claude rate-limit window.
type Window struct {
	UsedPercentage float64 `json:"used_percentage"`
	ResetsAt       float64 `json:"resets_at"`
}

// ClaudeUsage is the last status-line report.
type ClaudeUsage struct {
	FiveHour *Window `json:"five_hour,omitempty"`
	SevenDay *Window `json:"seven_day,omitempty"`
	At       string  `json:"at"`
}

// GoUsage is OpenCode Go's report. The windows ({percent, resetsAt, ...}) are passed
// through exactly as OpenCode sent them.
type GoUsage struct {
	Rolling json.RawMessage `json:"rolling,omitempty"`
	Weekly  json.RawMessage `json:"weekly,omitempty"`
	Monthly json.RawMessage `json:"monthly,omitempty"`
	At      string          `json:"at"`
}

// Snapshot is what GET /api/usage returns.
type Snapshot struct {
	Claude *ClaudeUsage `json:"claude"`
	Go     *GoUsage     `json:"go"`
}

// GoUsageURL is OpenCode Go's usage endpoint.
const GoUsageURL = "https://opencode.ai/zen/go/v1/usage"

// GoKey is the OpenCode Go key: env first, else pi's auth.json (where neo's key lives).
// getenv is os.Getenv outside tests.
func GoKey(getenv func(string) string) string {
	if k := getenv("OPENCODE_API_KEY"); k != "" {
		return k
	}
	dir := getenv("PI_CODING_AGENT_DIR")
	if dir == "" {
		home, _ := os.UserHomeDir()
		dir = filepath.Join(home, ".pi", "agent")
	}
	raw, err := os.ReadFile(filepath.Join(dir, "auth.json"))
	if err != nil {
		return ""
	}
	var auth map[string]struct {
		Key any `json:"key"`
	}
	if json.Unmarshal(raw, &auth) != nil {
		return ""
	}
	k, _ := auth["opencode-go"].Key.(string)
	return k
}

// window keeps only a well-formed rate_limits window from Claude's status-line JSON.
func window(w any) *Window {
	o, ok := w.(map[string]any)
	if !ok {
		return nil
	}
	used, ok1 := o["used_percentage"].(float64)
	resets, ok2 := o["resets_at"].(float64)
	if !ok1 || !ok2 {
		return nil
	}
	return &Window{UsedPercentage: used, ResetsAt: resets}
}

// Service keeps Claude's last report on disk and caches Go's for a minute.
type Service struct {
	file string
	// GoURL, HTTP and Getenv are swapped in tests.
	GoURL  string
	HTTP   *http.Client
	Getenv func(string) string

	mu        sync.Mutex
	claude    *ClaudeUsage
	goValue   *GoUsage
	goFetched time.Time
}

// New loads the last Claude report from home/claude-usage.json.
func New(home string) *Service {
	s := &Service{
		file:   filepath.Join(home, "claude-usage.json"),
		GoURL:  GoUsageURL,
		HTTP:   &http.Client{Timeout: 8 * time.Second},
		Getenv: os.Getenv,
	}
	if raw, err := os.ReadFile(s.file); err == nil {
		var c ClaudeUsage
		if json.Unmarshal(raw, &c) == nil {
			s.claude = &c
		}
	}
	return s
}

// ReportClaude takes a status-line report from a durable session (the whole
// status-line JSON, as the request body). Anything malformed is ignored.
func (s *Service) ReportClaude(body []byte) {
	var line struct {
		RateLimits struct {
			FiveHour any `json:"five_hour"`
			SevenDay any `json:"seven_day"`
		} `json:"rate_limits"`
	}
	if json.Unmarshal(body, &line) != nil {
		return
	}
	five, seven := window(line.RateLimits.FiveHour), window(line.RateLimits.SevenDay)
	if five == nil && seven == nil {
		return
	}
	c := &ClaudeUsage{FiveHour: five, SevenDay: seven, At: db.ISO(time.Now())}
	s.mu.Lock()
	s.claude = c
	s.mu.Unlock()
	if raw, err := json.Marshal(c); err == nil {
		_ = os.WriteFile(s.file, raw, 0o644)
	}
}

func (s *Service) fetchGo(ctx context.Context) *GoUsage {
	s.mu.Lock()
	if time.Since(s.goFetched) < time.Minute {
		v := s.goValue
		s.mu.Unlock()
		return v
	}
	s.goFetched = time.Now()
	s.mu.Unlock()
	key := GoKey(s.Getenv)
	if key == "" {
		s.mu.Lock()
		s.goValue = nil
		s.mu.Unlock()
		return nil
	}
	if v, ok := s.get(ctx, key); ok {
		s.mu.Lock()
		s.goValue = v
		s.mu.Unlock()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.goValue
}

// get fetches Go's usage; ok is false when the cached value should stand.
func (s *Service) get(ctx context.Context, key string) (*GoUsage, bool) {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", s.GoURL, nil)
	if err != nil {
		return nil, false
	}
	req.Header.Set("authorization", "Bearer "+key)
	res, err := s.HTTP.Do(req)
	if err != nil {
		return nil, false
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode > 299 {
		return nil, false
	}
	var body struct {
		Usage *struct {
			Rolling json.RawMessage `json:"rolling"`
			Weekly  json.RawMessage `json:"weekly"`
			Monthly json.RawMessage `json:"monthly"`
		} `json:"usage"`
	}
	if json.NewDecoder(res.Body).Decode(&body) != nil {
		return nil, false
	}
	if body.Usage == nil {
		return nil, true
	}
	return &GoUsage{Rolling: body.Usage.Rolling, Weekly: body.Usage.Weekly, Monthly: body.Usage.Monthly, At: db.ISO(time.Now())}, true
}

// Snapshot is Claude's last report and Go's (cached for a minute).
func (s *Service) Snapshot(ctx context.Context) Snapshot {
	g := s.fetchGo(ctx)
	s.mu.Lock()
	defer s.mu.Unlock()
	return Snapshot{Claude: s.claude, Go: g}
}
