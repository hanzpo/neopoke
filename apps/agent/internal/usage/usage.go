// Package usage reports usage for the board's home page: each coding agent's rate
// limits (Claude's from its status line, Codex's from its transcript) and OpenCode Go's,
// which it reports itself.
package usage

import (
	"context"
	"encoding/json"
	"log"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/hanzpo/neopoke/apps/agent/internal/db"
)

type Window struct {
	UsedPercentage float64 `json:"used_percentage"`
	ResetsAt       float64 `json:"resets_at"`
	Minutes        float64 `json:"window_minutes,omitempty"`
}

// Limits are one agent's windows by name ("five_hour", "seven_day", ...) as of At. In
// JSON the windows sit beside "at": {"five_hour": {...}, "at": "..."}.
type Limits struct {
	Windows map[string]Window
	At      string
}

func (l Limits) MarshalJSON() ([]byte, error) {
	m := map[string]any{"at": l.At}
	for k, w := range l.Windows {
		m[k] = w
	}
	return json.Marshal(m)
}

func (l *Limits) UnmarshalJSON(b []byte) error {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(b, &m); err != nil {
		return err
	}
	l.Windows = map[string]Window{}
	for k, raw := range m {
		if k == "at" {
			_ = json.Unmarshal(raw, &l.At)
			continue
		}
		var w Window
		if json.Unmarshal(raw, &w) == nil {
			l.Windows[k] = w
		}
	}
	return nil
}

// GoUsage is OpenCode Go's report. The windows ({percent, resetsAt, ...}) are passed
// through exactly as OpenCode sent them.
type GoUsage struct {
	Rolling json.RawMessage `json:"rolling,omitempty"`
	Weekly  json.RawMessage `json:"weekly,omitempty"`
	Monthly json.RawMessage `json:"monthly,omitempty"`
	At      string          `json:"at"`
}

// Snapshot is what GET /api/usage returns: each agent's limits under its id, and "go".
type Snapshot struct {
	Agents map[string]*Limits
	Go     *GoUsage
}

func (s Snapshot) MarshalJSON() ([]byte, error) {
	m := map[string]any{"go": s.Go}
	for k, l := range s.Agents {
		m[k] = l
	}
	return json.Marshal(m)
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

// Service keeps each agent's last report on disk and caches Go's for a minute.
type Service struct {
	file string
	// GoURL, HTTP and Getenv are swapped in tests.
	GoURL  string
	HTTP   *http.Client
	Getenv func(string) string
	now    func() time.Time

	mu          sync.Mutex
	agents      map[string]*Limits
	goValue     *GoUsage
	goFetched   time.Time
	goNextFetch time.Time
	goInflight  chan struct{}
}

const goErrorBackoff = 15 * time.Second

// New loads the last reports from home/agent-usage.json.
func New(home string) *Service {
	s := &Service{
		file:   filepath.Join(home, "agent-usage.json"),
		GoURL:  GoUsageURL,
		HTTP:   &http.Client{Timeout: 8 * time.Second},
		Getenv: os.Getenv,
		now:    time.Now,
		agents: map[string]*Limits{},
	}
	if raw, err := os.ReadFile(s.file); err == nil {
		_ = json.Unmarshal(raw, &s.agents)
	}
	return s
}

func (s *Service) nowFn() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

func cloneLimits(l *Limits) *Limits {
	if l == nil {
		return nil
	}
	return &Limits{
		Windows: maps.Clone(l.Windows),
		At:      l.At,
	}
}

func cloneGo(g *GoUsage) *GoUsage {
	if g == nil {
		return nil
	}
	cp := *g
	return &cp
}

func (s *Service) Report(agent string, l *Limits) {
	if l == nil || len(l.Windows) == 0 {
		return
	}
	now := s.nowFn()
	at := l.At
	if at == "" {
		at = db.ISO(now)
	}
	nowSec := float64(now.Unix())
	s.mu.Lock()
	defer s.mu.Unlock()
	merged := &Limits{
		Windows: make(map[string]Window, len(l.Windows)),
		At:      at,
	}
	if prev := s.agents[agent]; prev != nil {
		for k, w := range prev.Windows {
			if w.ResetsAt == 0 || w.ResetsAt >= nowSec {
				merged.Windows[k] = w
			}
		}
	}
	for k, w := range l.Windows {
		merged.Windows[k] = w
	}
	s.agents[agent] = merged
	raw, err := json.Marshal(s.agents)
	if err != nil {
		log.Printf("[usage] marshal %s: %v", s.file, err)
		return
	}
	tmp := s.file + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		log.Printf("[usage] write %s: %v", tmp, err)
		return
	}
	if err := os.Rename(tmp, s.file); err != nil {
		_ = os.Remove(tmp)
		log.Printf("[usage] rename %s: %v", s.file, err)
	}
}

func (s *Service) fetchGo(ctx context.Context) *GoUsage {
	for {
		s.mu.Lock()
		if !s.goNextFetch.IsZero() && s.nowFn().Before(s.goNextFetch) {
			v := cloneGo(s.goValue)
			s.mu.Unlock()
			return v
		}
		if wait := s.goInflight; wait != nil {
			s.mu.Unlock()
			select {
			case <-wait:
				continue
			case <-ctx.Done():
				s.mu.Lock()
				v := cloneGo(s.goValue)
				s.mu.Unlock()
				return v
			}
		}
		done := make(chan struct{})
		s.goInflight = done
		s.mu.Unlock()

		key := GoKey(s.Getenv)
		var val *GoUsage
		ok := false
		if key == "" {
			ok = true
		} else {
			val, ok = s.get(ctx, key)
		}

		s.mu.Lock()
		now := s.nowFn()
		if ok {
			s.goValue = val
			s.goFetched = now
			s.goNextFetch = now.Add(time.Minute)
		} else {
			s.goNextFetch = now.Add(goErrorBackoff)
		}
		v := cloneGo(s.goValue)
		s.goInflight = nil
		close(done)
		s.mu.Unlock()
		return v
	}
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
	return &GoUsage{Rolling: body.Usage.Rolling, Weekly: body.Usage.Weekly, Monthly: body.Usage.Monthly, At: db.ISO(s.nowFn())}, true
}

// Snapshot is each agent's last report and Go's (cached for a minute).
func (s *Service) Snapshot(ctx context.Context) Snapshot {
	g := s.fetchGo(ctx)
	s.mu.Lock()
	defer s.mu.Unlock()
	agents := make(map[string]*Limits, len(s.agents))
	for k, l := range s.agents {
		agents[k] = cloneLimits(l)
	}
	return Snapshot{Agents: agents, Go: g}
}
