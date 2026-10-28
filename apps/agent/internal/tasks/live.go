package tasks

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

// Claude Code writes a message to its transcript only once the message is finished, but
// its screen shows the reply as it streams. LiveReply reads that half-written reply off
// the screen so the board can show it before the transcript has it.

var (
	toolCallRe = regexp.MustCompile(`^⏺ [A-Za-z_][\w.:-]*\(`)
	listItemRe = regexp.MustCompile(`^(\s*)([-*•]|\d+[.)]|#+)\s`)
)

// Draft is the reply the agent is writing right now, read off its pane ("" when it is not
// writing one, or its screen cannot be read that way).
func (d *DurableTasks) Draft(id int64) (string, error) {
	t := d.d.Store.Get(id)
	if t == nil || t.Status != Running {
		return "", nil
	}
	screen, err := d.Capture(id, 0, 300)
	if err != nil {
		return "", err
	}
	return AgentOf(t).LiveReply(screen), nil
}

// LiveReply is the text of the reply Claude Code is streaming on screen: the last ⏺ block
// above the input box, while the footer still offers "esc to interrupt". Claude Code wraps
// lines to the pane itself, so wrapped lines are joined back up.
func LiveReply(screen string) string {
	lines := strings.Split(strings.TrimRight(screen, "\n"), "\n")
	// The input box is the last two rules; the footer under them says whether Claude is working.
	var rules []int
	for i := len(lines) - 1; i >= 0 && len(rules) < 2; i-- {
		if isRule(lines[i]) {
			rules = append(rules, i)
		}
	}
	if len(rules) < 2 || !strings.Contains(strings.Join(lines[rules[0]:], "\n"), "esc to interrupt") {
		return ""
	}
	top, width := rules[1], utf8.RuneCountInString(strings.TrimSpace(lines[rules[1]]))
	start := -1
	for i := top - 1; i >= 0; i-- {
		if strings.HasPrefix(lines[i], "⏺ ") {
			start = i
			break
		}
		if strings.HasPrefix(lines[i], "❯") {
			break // our own message: nothing written since
		}
	}
	if start < 0 || toolCallRe.MatchString(lines[start]) {
		return ""
	}
	// The block runs until the next line that is not indented: a spinner, a tip, the box.
	block := []string{strings.TrimPrefix(lines[start], "⏺ ")}
	for _, l := range lines[start+1 : top] {
		if l != "" && !strings.HasPrefix(l, "  ") && strings.TrimSpace(l) != "" {
			break
		}
		block = append(block, strings.TrimPrefix(l, "  "))
	}
	return unwrap(block, width)
}

func isRule(l string) bool {
	l = strings.TrimSpace(l)
	return utf8.RuneCountInString(l) >= 20 && strings.Trim(l, "─") == ""
}

// unwrap joins a line to the next when the next one's first word would not have fit on it,
// which is what Claude Code's word wrap does.
func unwrap(block []string, width int) string {
	var out []string
	prev := "" // the previous line as it was on screen
	for _, raw := range block {
		l := strings.TrimRight(raw, " ")
		if n := len(out); n > 0 && width > 0 && l != "" && prev != "" && !listItemRe.MatchString(l) {
			word := strings.TrimSpace(l)
			if i := strings.IndexByte(word, ' '); i > 0 {
				word = word[:i]
			}
			// +2 for the indent the block had on screen.
			if 2+utf8.RuneCountInString(prev)+1+utf8.RuneCountInString(word) > width {
				out[n-1] += " " + strings.TrimLeft(l, " ")
				prev = l
				continue
			}
		}
		out = append(out, l)
		prev = l
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}
