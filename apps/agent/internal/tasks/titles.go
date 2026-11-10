// Short titles for task cards. Claude tasks use the title Claude Code writes into its
// own transcript (an "ai-title" line); everything else, and Claude tasks before that
// exists, gets one from the cheap `title` model. Prompts that are already short are
// used as they are.

package tasks

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"
)

const titleSystem = `You write a title for a task someone asked an assistant to do.
Output only the title: 3 to 8 words, sentence case, no quotes, no trailing period.
Name the thing being done, not who asked. Example: "Market analysis for an international student app".`

const summarySystem = `You write a one-line summary of a task someone asked an assistant to do.
Output only the summary: at most 12 words, sentence case, no quotes, no trailing period.
Say what is wanted, concretely, without repeating a title. Example: "Limit to US and Canada, drop security, data and QA roles".`

// SummaryOver is how long a prompt has to be (characters) before it gets a summary;
// shorter ones are shown as they are.
const SummaryOver = 90

// isJSSpace is JavaScript's whitespace + line terminators (String.prototype.trim, \s).
func isJSSpace(r rune) bool {
	switch r {
	case '\t', '\n', '\v', '\f', '\r', ' ', 0xa0, 0x1680, 0x2028, 0x2029, 0x202f, 0x205f, 0x3000, 0xfeff:
		return true
	}
	return r >= 0x2000 && r <= 0x200a
}

// jsTrim is JavaScript's s.trim().
func jsTrim(s string) string { return strings.TrimFunc(s, isJSSpace) }

var (
	titlePrefix = regexp.MustCompile(`(?i)^(title:\s*)`)
	titleQuotes = regexp.MustCompile("^[\"'“”`*]+|[\"'“”`*.]+$")
	toolMarkup  = regexp.MustCompile(`(?i)</?(tool_call|function|parameter|invoke)\b|<function=|<parameter=`)
)

// CleanTitle is the first line, no quotes or trailing period, at most 80
// characters; "" if nothing usable, including a model that answered with a tool call.
func CleanTitle(raw string) string {
	if toolMarkup.MatchString(raw) {
		return ""
	}
	line := ""
	for _, l := range strings.Split(raw, "\n") {
		if l = jsTrim(l); l != "" {
			line = l
			break
		}
	}
	if line == "" {
		return ""
	}
	t := titlePrefix.ReplaceAllString(line, "")
	t = jsTrim(titleQuotes.ReplaceAllString(t, ""))
	return SliceUTF16(t, 80)
}

// utf16Len is JavaScript's s.length.
func utf16Len(s string) int {
	n := 0
	for _, r := range s {
		if r >= 0x10000 {
			n += 2
		} else {
			n++
		}
	}
	return n
}

// PromptAsTitle: a short prompt is its own title, just capitalised; "" when it is
// empty or longer than 50 characters.
func PromptAsTitle(goal string) string {
	g := strings.Join(strings.FieldsFunc(goal, isJSSpace), " ")
	n := utf16Len(g)
	if n == 0 || n > 50 {
		return ""
	}
	r, size := utf8.DecodeRuneInString(g)
	rest := strings.TrimSuffix(g[size:], ".")
	return strings.ToUpper(string(r)) + rest
}

// AITitle is the newest title Claude Code wrote into a session transcript, or "".
func AITitle(jsonl string) string {
	title := ""
	for _, line := range strings.Split(jsonl, "\n") {
		if !strings.Contains(line, `"ai-title"`) {
			continue
		}
		var e struct {
			Type    string `json:"type"`
			AITitle any    `json:"aiTitle"`
		}
		if json.Unmarshal([]byte(line), &e) != nil {
			continue
		}
		if s, ok := e.AITitle.(string); ok && e.Type == "ai-title" && jsTrim(s) != "" {
			title = jsTrim(s)
		}
	}
	return title
}

// GenerateTitle asks the cheap model for a title with a toolless `pi -p` (bin "" is
// "pi"; tests pass a fake). "" on any failure; titles are cosmetic. timeout 0 means 30s.
func GenerateTitle(bin, goal, model string, timeout time.Duration) string {
	return generateLine(bin, titleSystem, goal, model, timeout)
}

// GenerateSummary is GenerateTitle's one-line summary, for the panel's subtitle.
func GenerateSummary(bin, goal, model string, timeout time.Duration) string {
	return generateLine(bin, summarySystem, goal, model, timeout)
}

func generateLine(bin, system, goal, model string, timeout time.Duration) string {
	if bin == "" {
		bin = "pi"
	}
	if timeout == 0 {
		timeout = 30 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "-p", "--no-tools", "--no-extensions", "--no-session", "--model", model, "--system-prompt", system, SliceUTF16(goal, 4000))
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = 2 * time.Second
	cmd.Env = os.Environ()
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Start(); err != nil {
		return ""
	}
	// Whatever it printed counts, whatever the exit status (as the TS did).
	_ = cmd.Wait()
	return CleanTitle(out.String())
}
