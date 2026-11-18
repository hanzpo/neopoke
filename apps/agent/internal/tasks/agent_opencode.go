package tasks

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"github.com/hanzpo/neopoke/apps/agent/internal/usage"
)

type openCodeAgent struct{}

func init() { register(openCodeAgent{}) }

func (openCodeAgent) ID() string   { return AgentOpenCode }
func (openCodeAgent) Name() string { return "OpenCode" }

func (openCodeAgent) Command(l Launch) string {
	config := map[string]any{"autoupdate": false}
	if l.Model != "" {
		config["model"] = l.Model
	}
	raw, _ := json.Marshal(config)
	resume := ""
	if l.Session != "" {
		resume = " --session " + Shq(l.Session)
	}
	return fmt.Sprintf("NEOPOKE_HOOK_URL=%s NEOPOKE_HOOK_TOKEN=%s NEOPOKE_TASK=%d OPENCODE_CONFIG_DIR=%s OPENCODE_CONFIG_CONTENT=%s opencode --standalone --auto%s",
		Shq(l.hookURL()), Shq(l.Token), l.TaskID, ShPath(l.Repo+"/apps/agent/opencode"), Shq(string(raw)), resume)
}

var openCodeReadyRe = regexp.MustCompile(`Ask anything`)

func (openCodeAgent) Startup(screen string) (bool, []string) {
	return openCodeReadyRe.MatchString(screen), nil
}

// Interrupt: the first escape only arms it ("esc again to interrupt").
func (openCodeAgent) Interrupt() []string { return []string{"escape", "escape"} }

func (openCodeAgent) Hook(b HookBody) (HookBody, bool) { return b, true }

type openCodeLine struct {
	TranscriptEntry
	TS string `json:"ts"`
}

func (openCodeAgent) Transcript(raw string) []TranscriptEntry {
	out := []TranscriptEntry{}
	for _, line := range strings.Split(raw, "\n") {
		var l openCodeLine
		if jsTrim(line) == "" || json.Unmarshal([]byte(line), &l) != nil || l.Kind == "title" {
			continue
		}
		e := l.TranscriptEntry
		if l.TS != "" {
			ts := l.TS
			e.TS = &ts
		}
		switch {
		case e.Role != "user" && e.Role != "assistant":
			continue
		case e.Kind == "text" && jsTrim(e.Text) == "":
			continue
		case e.Kind == "thinking":
			e.Text = clipUTF16(e.Text, 2000)
		case e.Kind == "tool":
			e.Text = clipUTF16(e.Text, 600)
		case e.Kind == "result":
			e.Text = clipUTF16(e.Text, 1500)
		}
		out = append(out, WithPictures(e))
	}
	return out
}

func (openCodeAgent) Title(raw, _ string, _ ReadFile) string {
	title := ""
	for _, line := range strings.Split(raw, "\n") {
		if !strings.Contains(line, `"title"`) {
			continue
		}
		var e struct{ Kind, Text string }
		if json.Unmarshal([]byte(line), &e) == nil && e.Kind == "title" && jsTrim(e.Text) != "" {
			title = jsTrim(e.Text)
		}
	}
	return title
}

func (openCodeAgent) Limits(string) *usage.Limits { return nil }
func (openCodeAgent) LiveReply(string) string     { return "" }
