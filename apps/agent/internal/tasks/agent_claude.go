package tasks

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/hanzpo/neopoke/apps/agent/internal/jsjson"
	"github.com/hanzpo/neopoke/apps/agent/internal/usage"
)

type claudeAgent struct{}

func init() { register(claudeAgent{}) }

func (claudeAgent) ID() string   { return AgentClaude }
func (claudeAgent) Name() string { return "Claude" }

var hookEvents = []string{"SessionStart", "UserPromptSubmit", "Stop", "Notification", "SubagentStart", "SubagentStop"}

func (claudeAgent) Command(l Launch) string {
	cmd := "claude --dangerously-skip-permissions --settings " + Shq(HookSettings(l))
	if l.Model != "" {
		cmd += " --model " + Shq(l.Model)
	}
	if l.Session != "" {
		cmd += " --resume " + Shq(l.Session)
	}
	return cmd
}

func HookSettings(l Launch) string {
	hook := `[{"hooks":[{"type":"command","command":` + jsjson.Quote(hookCurl(l)) + `,"timeout":15}]}]`
	var b strings.Builder
	b.WriteString(`{"disableAllHooks":false,"hooks":{`)
	for i, e := range hookEvents {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(jsjson.Quote(e) + ":" + hook)
	}
	b.WriteByte('}')
	// The status line is the only place Claude Code exposes its rate limits; the script
	// reports them to the board (throttled) and prints a one-line status.
	// disableAllHooks: false because Hanz's Mac sets it to true in his own settings, which
	// would silence these hooks; settings passed on the command line win over his file.
	if l.Repo != "" {
		sl := fmt.Sprintf("%s/apps/agent/scripts/claude-statusline.sh %s %d %s", l.Repo, l.Base, l.TaskID, l.Token)
		b.WriteString(`,"statusLine":{"type":"command","command":` + jsjson.Quote(sl) + `}`)
	}
	b.WriteByte('}')
	return b.String()
}

const (
	ScreenReady    = "ready"
	ScreenTrust    = "trust"
	ScreenDialog   = "dialog"
	ScreenStarting = "starting"
)

var (
	trustRe  = regexp.MustCompile(`(?i)trust this folder|Yes, I trust`)
	dialogRe = regexp.MustCompile(`Enter to confirm`)
	readyRe  = regexp.MustCompile(`bypass permissions on`)
)

func ScreenState(screen string) string {
	switch {
	case trustRe.MatchString(screen):
		return ScreenTrust
	case dialogRe.MatchString(screen):
		return ScreenDialog
	case readyRe.MatchString(screen):
		return ScreenReady
	}
	return ScreenStarting
}

func (claudeAgent) Startup(screen string) (bool, []string) {
	switch ScreenState(screen) {
	case ScreenReady:
		return true, nil
	case ScreenTrust:
		return false, []string{"down", "enter"}
	case ScreenDialog:
		return false, []string{"escape"}
	}
	return false, nil
}

func (claudeAgent) Interrupt() []string                     { return []string{"escape"} }
func (claudeAgent) Hook(b HookBody) (HookBody, bool)        { return b, true }
func (claudeAgent) Transcript(raw string) []TranscriptEntry { return ParseTranscript(raw) }
func (claudeAgent) Title(raw, _ string, _ ReadFile) string  { return AITitle(raw) }
func (claudeAgent) Limits(string) *usage.Limits             { return nil }
func (claudeAgent) LiveReply(screen string) string          { return LiveReply(screen) }

// Busy reads Claude Code's footer, the last lines of its screen: its mode line ends in
// "esc to interrupt" while a turn runs. A dialog or menu replaces the footer.
func (claudeAgent) Busy(screen string) (bool, bool) {
	lines := strings.Split(strings.TrimRight(screen, " \n"), "\n")
	tail := strings.Join(lines[max(0, len(lines)-4):], "\n")
	if !strings.Contains(tail, "shift+tab to cycle") && !strings.Contains(tail, "? for shortcuts") {
		return false, false
	}
	return strings.Contains(tail, "esc to interrupt"), true
}

// SignedOut is Claude Code's error when its OAuth login has lapsed and won't refresh.
func (claudeAgent) SignedOut(screen string) bool {
	tail := screen[max(0, len(screen)-2000):]
	return strings.Contains(tail, "Please run /login") || strings.Contains(tail, "OAuth session expired")
}

func parseResetsAt(v any) float64 {
	switch x := v.(type) {
	case float64:
		if x > 1e12 {
			return x / 1000
		}
		return x
	case string:
		s := strings.TrimSpace(x)
		if s == "" {
			return 0
		}
		for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04:05.999999999-0700", "2006-01-02T15:04:05-0700"} {
			if t, err := time.Parse(layout, s); err == nil {
				return float64(t.Unix())
			}
		}
		if n, err := strconv.ParseFloat(s, 64); err == nil {
			if n > 1e12 {
				return n / 1000
			}
			return n
		}
	}
	return 0
}

func ClaudeStatusLimits(body []byte) *usage.Limits {
	var line struct {
		RateLimits map[string]any `json:"rate_limits"`
	}
	if json.Unmarshal(body, &line) != nil {
		return nil
	}
	l := &usage.Limits{Windows: map[string]usage.Window{}}
	for name, minutes := range map[string]float64{"five_hour": 300, "seven_day": 10080} {
		o, ok := line.RateLimits[name].(map[string]any)
		if !ok {
			continue
		}
		used, ok1 := o["used_percentage"].(float64)
		if !ok1 {
			continue
		}
		resets := parseResetsAt(o["resets_at"])
		l.Windows[name] = usage.Window{UsedPercentage: used, ResetsAt: resets, Minutes: minutes}
	}
	if len(l.Windows) == 0 {
		return nil
	}
	return l
}
