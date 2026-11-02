// Key names Hanz and neo can send to a durable task's blocks: answering an interactive
// prompt (y, Enter, the arrows), interrupting with Ctrl-C, dismissing with Escape.
// Rex's own syntax is lower-case names with modifiers joined by +: ctrl+c, shift+left.

package tasks

import (
	"fmt"
	"strings"
)

// keyNames maps the spellings people (and tmux) use to Rex's key names. Lower-case lookup.
var keyNames = map[string]string{
	"enter": "enter", "return": "enter", "cr": "enter", "\r": "enter", "\n": "enter",
	"escape": "escape", "esc": "escape",
	"tab": "tab", "backtab": "shift+tab", "btab": "shift+tab",
	"space":     "space",
	"backspace": "backspace", "bspace": "backspace",
	"delete": "delete", "del": "delete", "dc": "delete",
	"insert": "insert", "ic": "insert",
	"up": "up", "down": "down", "left": "left", "right": "right",
	"home": "home", "end": "end",
	"pageup": "pageup", "pgup": "pageup", "ppage": "pageup",
	"pagedown": "pagedown", "pgdn": "pagedown", "npage": "pagedown",
}

var modifiers = []struct {
	spellings []string
	rex       string
}{
	{[]string{"ctrl+", "ctrl-", "control+", "control-", "c-"}, "ctrl+"},
	{[]string{"alt+", "alt-", "meta+", "meta-", "option+", "m-"}, "alt+"},
	{[]string{"shift+", "shift-", "s-"}, "shift+"},
}

// KeyName is the Rex name for one key, or "" when k is not a key name. Accepts Rex's names
// (ctrl+c, enter, f5), tmux's (C-c, M-x, BSpace), ^C, and common spellings (esc, pgdn),
// with any of ctrl, alt and shift in front.
func KeyName(k string) string {
	if n, ok := keyNames[strings.ToLower(k)]; ok {
		return n
	}
	k = strings.TrimSpace(k)
	if k == "" {
		return ""
	}
	if len(k) == 2 && k[0] == '^' {
		return modified("ctrl+", k[1:])
	}
	for _, m := range modifiers {
		for _, p := range m.spellings {
			if rest, ok := cutFold(k, p); ok {
				return modified(m.rex, rest)
			}
		}
	}
	return plainKey(k)
}

// plainKey is a key with no modifier: a named key or a function key.
func plainKey(k string) string {
	if n, ok := keyNames[strings.ToLower(k)]; ok {
		return n
	}
	if len(k) >= 2 && len(k) <= 3 && (k[0] == 'F' || k[0] == 'f') {
		n := 0
		if _, err := fmt.Sscanf(k[1:], "%d", &n); err == nil && n >= 1 && n <= 12 && fmt.Sprint(n) == k[1:] {
			return fmt.Sprintf("f%d", n)
		}
	}
	return ""
}

// modified is a key with modifiers in front: ctrl+c, alt+x, ctrl+shift+up.
func modified(prefix, rest string) string {
	if len(rest) == 1 {
		c := rest[0]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		if c > ' ' && c <= '~' {
			return prefix + string(c)
		}
		return ""
	}
	if n := plainKey(rest); n != "" {
		return prefix + n
	}
	// Another modifier follows: ctrl+shift+up.
	for _, m := range modifiers {
		for _, p := range m.spellings {
			if more, ok := cutFold(rest, p); ok && m.rex != prefix && !strings.Contains(prefix, m.rex) {
				if n := modified(m.rex, more); n != "" {
					return prefix + n
				}
				return ""
			}
		}
	}
	return ""
}

func cutFold(s, prefix string) (string, bool) {
	if len(s) > len(prefix) && strings.EqualFold(s[:len(prefix)], prefix) {
		return s[len(prefix):], true
	}
	return "", false
}

// Keystroke is one thing to send: a named key, or text typed as it is (no Enter).
type Keystroke struct {
	Key  string
	Text string
}

// ParseKeys turns what was asked for into keystrokes. Each item is a key name or literal
// text. Anything that is not a key name is typed as it is, so "y" or "my-branch" reach
// the prompt without an Enter.
func ParseKeys(items []string) ([]Keystroke, error) {
	var out []Keystroke
	for _, it := range items {
		if it == "" {
			continue
		}
		if n := KeyName(it); n != "" {
			out = append(out, Keystroke{Key: n})
			continue
		}
		if strings.ContainsAny(it, "\r\n") {
			return nil, fmt.Errorf("%q: text with line breaks is a message, not keys", it)
		}
		out = append(out, Keystroke{Text: it})
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no keys")
	}
	return out, nil
}

// Describe is the keystrokes as a person would write them, for the event log.
func Describe(ks []Keystroke) string {
	parts := make([]string, len(ks))
	for i, k := range ks {
		if k.Key != "" {
			parts[i] = k.Key
		} else {
			parts[i] = fmt.Sprintf("%q", k.Text)
		}
	}
	return strings.Join(parts, " ")
}
