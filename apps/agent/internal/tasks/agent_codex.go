package tasks

import (
	"encoding/json"
	"regexp"
	"strings"

	"github.com/hanzpo/neopoke/apps/agent/internal/jsjson"
	"github.com/hanzpo/neopoke/apps/agent/internal/usage"
)

type codexAgent struct{}

func init() { register(codexAgent{}) }

func (codexAgent) ID() string   { return AgentCodex }
func (codexAgent) Name() string { return "Codex" }

var codexHookEvents = []string{"SessionStart", "UserPromptSubmit", "Stop", "PermissionRequest", "SubagentStart", "SubagentStop"}

func (codexAgent) Command(l Launch) string {
	// Hooks from the command line are not in ~/.codex's trust list, hence the bypass. The
	// update check would stop at a question before the prompt.
	parts := []string{"codex"}
	if l.Session != "" {
		parts = append(parts, "resume", Shq(l.Session))
	}
	parts = append(parts, "--dangerously-bypass-approvals-and-sandbox", "--dangerously-bypass-hook-trust", "--enable", "hooks", "-c", "check_for_update_on_startup=false")
	if l.Model != "" {
		parts = append(parts, "-m", Shq(l.Model))
	}
	hook := `[{hooks=[{type="command",command=` + jsjson.Quote(hookCurl(l)) + `,timeout=15}]}]`
	for _, e := range codexHookEvents {
		parts = append(parts, "-c", Shq("hooks."+e+"="+hook))
	}
	return strings.Join(parts, " ")
}

var (
	codexTrustRe = regexp.MustCompile(`Trust this folder\?`)
	codexReadyRe = regexp.MustCompile(`\? for shortcuts`)
)

func (codexAgent) Startup(screen string) (bool, []string) {
	switch {
	case codexTrustRe.MatchString(screen):
		return false, []string{"enter"}
	case codexReadyRe.MatchString(screen):
		return true, nil
	}
	return false, nil
}

func (codexAgent) Interrupt() []string { return []string{"escape"} }

func (codexAgent) Hook(b HookBody) (HookBody, bool) {
	if b.HookEventName == "PermissionRequest" {
		b.HookEventName, b.NotificationType = "Notification", "permission_prompt"
		if b.Message == "" {
			b.Message = "Codex is asking for permission to use " + b.ToolName
		}
	}
	return b, true
}

type codexLine struct {
	Timestamp string          `json:"timestamp"`
	Type      string          `json:"type"`
	Payload   json.RawMessage `json:"payload"`
}

var codexContextRe = regexp.MustCompile(`^\s*(<[a-z_]+>|# AGENTS\.md instructions)`)

func (codexAgent) Transcript(raw string) []TranscriptEntry {
	out := []TranscriptEntry{}
	model := ""
	for _, line := range strings.Split(raw, "\n") {
		var l codexLine
		if jsTrim(line) == "" || json.Unmarshal([]byte(line), &l) != nil {
			continue
		}
		ts := &l.Timestamp
		switch l.Type {
		case "turn_context":
			var c struct{ Model string }
			if json.Unmarshal(l.Payload, &c) == nil && c.Model != "" {
				model = c.Model
			}
		case "compacted":
			var c struct{ Message string }
			_ = json.Unmarshal(l.Payload, &c)
			out = append(out, TranscriptEntry{TS: ts, Role: "user", Kind: "compact", Text: jsTrim(c.Message)})
		case "response_item":
			if e, ok := codexItem(l.Payload, model); ok {
				e.TS = ts
				out = append(out, e)
			}
		}
	}
	return out
}

func codexItem(raw json.RawMessage, model string) (TranscriptEntry, bool) {
	var p struct {
		Type      string          `json:"type"`
		Role      string          `json:"role"`
		Content   json.RawMessage `json:"content"`
		Summary   []struct{ Text string }
		Name      string          `json:"name"`
		Arguments string          `json:"arguments"`
		Input     string          `json:"input"`
		Output    json.RawMessage `json:"output"`
	}
	if json.Unmarshal(raw, &p) != nil {
		return TranscriptEntry{}, false
	}
	switch p.Type {
	case "message":
		text := jsTrim(codexText(p.Content))
		if text == "" {
			return TranscriptEntry{}, false
		}
		switch p.Role {
		case "user":
			if codexContextRe.MatchString(text) {
				return TranscriptEntry{}, false
			}
			return WithPictures(TranscriptEntry{Role: "user", Kind: "text", Text: text}), true
		case "assistant":
			return TranscriptEntry{Role: "assistant", Kind: "text", Text: text, Model: model}, true
		}
	case "reasoning":
		var parts []string
		for _, s := range p.Summary {
			parts = append(parts, s.Text)
		}
		if t := jsTrim(strings.Join(parts, "\n")); t != "" {
			return TranscriptEntry{Role: "assistant", Kind: "thinking", Text: clipUTF16(t, 2000), Model: model}, true
		}
	case "function_call", "custom_tool_call":
		input := p.Arguments
		if p.Type == "custom_tool_call" {
			input = p.Input
		}
		return TranscriptEntry{Role: "assistant", Kind: "tool", Text: p.Name + " " + clipUTF16(input, 600), Model: model}, true
	case "function_call_output", "custom_tool_call_output":
		var s string
		if json.Unmarshal(p.Output, &s) != nil {
			s = codexText(p.Output)
		}
		return TranscriptEntry{Role: "user", Kind: "result", Text: clipUTF16(s, 1500)}, true
	}
	return TranscriptEntry{}, false
}

func codexText(raw json.RawMessage) string {
	var items []struct{ Text string }
	if json.Unmarshal(raw, &items) != nil {
		return ""
	}
	var b strings.Builder
	for _, it := range items {
		b.WriteString(it.Text)
	}
	return b.String()
}

func (codexAgent) Title(raw, path string, read ReadFile) string {
	home, _, ok := strings.Cut(path, "/sessions/")
	if !ok || read == nil {
		return ""
	}
	first, _, _ := strings.Cut(raw, "\n")
	var meta struct {
		Payload struct {
			SessionID string `json:"session_id"`
			ID        string `json:"id"`
		}
	}
	if json.Unmarshal([]byte(first), &meta) != nil {
		return ""
	}
	id := meta.Payload.SessionID
	if id == "" {
		id = meta.Payload.ID
	}
	index, err := read(home + "/session_index.jsonl")
	if id == "" || err != nil {
		return ""
	}
	title := ""
	for _, line := range strings.Split(index, "\n") {
		if !strings.Contains(line, id) {
			continue
		}
		var e struct {
			ID         string `json:"id"`
			ThreadName string `json:"thread_name"`
		}
		if json.Unmarshal([]byte(line), &e) == nil && e.ID == id && jsTrim(e.ThreadName) != "" {
			title = jsTrim(e.ThreadName)
		}
	}
	return title
}

type codexWindow struct {
	UsedPercent   float64 `json:"used_percent"`
	WindowMinutes float64 `json:"window_minutes"`
	ResetsAt      float64 `json:"resets_at"`
}

func (codexAgent) Limits(raw string) *usage.Limits {
	lines := strings.Split(raw, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if !strings.Contains(lines[i], `"token_count"`) {
			continue
		}
		var l struct {
			Timestamp string `json:"timestamp"`
			Payload   struct {
				Type       string `json:"type"`
				RateLimits struct {
					Primary, Secondary *codexWindow
				} `json:"rate_limits"`
			} `json:"payload"`
		}
		if json.Unmarshal([]byte(lines[i]), &l) != nil || l.Payload.Type != "token_count" {
			continue
		}
		out := &usage.Limits{Windows: map[string]usage.Window{}, At: l.Timestamp}
		for name, w := range map[string]*codexWindow{"primary": l.Payload.RateLimits.Primary, "secondary": l.Payload.RateLimits.Secondary} {
			if w != nil {
				out.Windows[name] = usage.Window{UsedPercentage: w.UsedPercent, ResetsAt: w.ResetsAt, Minutes: w.WindowMinutes}
			}
		}
		if len(out.Windows) > 0 {
			return out
		}
	}
	return nil
}

func (codexAgent) LiveReply(string) string { return "" }
