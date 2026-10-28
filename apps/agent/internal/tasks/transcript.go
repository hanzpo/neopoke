package tasks

import (
	"encoding/json"
	"github.com/hanzpo/neopoke/apps/agent/internal/jsjson"
	"regexp"
	"strings"

	"github.com/hanzpo/neopoke/apps/agent/internal/media"
)

// TranscriptEntry is one readable entry of a Claude Code transcript (or a worker's
// log), for the board.
type TranscriptEntry struct {
	TS   *string `json:"ts"`
	Role string  `json:"role"` // user | assistant
	Kind string  `json:"kind"` // text | tool | result | thinking | compact
	Text string  `json:"text"`
	// Model is the model behind an assistant entry (e.g. "claude-opus-5-5"), so the board can show it.
	Model string `json:"model,omitempty"`
	// Images are the chat-media ids of pictures sent with a message.
	Images []string `json:"images,omitempty"`
}

// WithPictures turns a user message's picture markers into Images, so the apps can
// show the pictures.
func WithPictures(e TranscriptEntry) TranscriptEntry {
	if e.Role != "user" || e.Kind != "text" {
		return e
	}
	text, images := media.SplitPictures(e.Text)
	if len(images) > 0 {
		e.Text, e.Images = text, images
	}
	return e
}

// LogWithPictures is a worker's log as the board shows it (store.log(id).map(withPictures)).
func LogWithPictures(entries []LogEntry) []TranscriptEntry {
	out := make([]TranscriptEntry, 0, len(entries))
	for _, e := range entries {
		ts := e.TS
		out = append(out, WithPictures(TranscriptEntry{TS: &ts, Role: e.Role, Kind: e.Kind, Text: e.Text}))
	}
	return out
}

// clipUTF16 cuts s to n UTF-16 units with an ellipsis when longer.
func clipUTF16(s string, n int) string {
	if utf16Len(s) > n {
		return SliceUTF16(s, n) + "…"
	}
	return s
}

// lastUTF16 is JavaScript's s.slice(-n).
func lastUTF16(s string, n int) string {
	extra := utf16Len(s) - n
	if extra <= 0 {
		return s
	}
	units := 0
	for i, r := range s {
		if units >= extra {
			return s[i:]
		}
		if r >= 0x10000 {
			units += 2
		} else {
			units++
		}
	}
	return ""
}

// jsTruthy is JavaScript truthiness of a decoded JSON value.
func jsTruthy(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case bool:
		return x
	case string:
		return x != ""
	case float64:
		return x != 0
	}
	return true
}

func contentText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var arr []map[string]any
	if json.Unmarshal(raw, &arr) != nil {
		return ""
	}
	var b strings.Builder
	for _, x := range arr {
		switch x["type"] {
		case "text":
			t, _ := x["text"].(string)
			b.WriteString(t)
		case "image":
			b.WriteString("[image]")
		}
	}
	return b.String()
}

// Claude Code keeps a bracketed paste (how neo and the board send messages) wrapped in
// these tags; the board shows what was said, not the wrapper.
var pastedRe = regexp.MustCompile(`\n*</?pasted_content id="[^"]*">\n*`)

func unwrapPasted(role, text string) string {
	if role != "user" || !strings.Contains(text, "<pasted_content") {
		return text
	}
	return strings.TrimSpace(pastedRe.ReplaceAllString(text, "\n"))
}

// ParseTranscript turns Claude Code's session JSONL into a flat list of messages,
// tool calls and (clipped) results.
func ParseTranscript(jsonl string) []TranscriptEntry {
	out := []TranscriptEntry{}
	for _, line := range strings.Split(jsonl, "\n") {
		if jsTrim(line) == "" {
			continue
		}
		var e struct {
			Type      any             `json:"type"`
			Message   json.RawMessage `json:"message"`
			IsMeta    any             `json:"isMeta"`
			Compact   any             `json:"isCompactSummary"`
			Timestamp any             `json:"timestamp"`
		}
		if json.Unmarshal([]byte(line), &e) != nil {
			continue
		}
		role, _ := e.Type.(string)
		var msgAny any
		if len(e.Message) > 0 {
			_ = json.Unmarshal(e.Message, &msgAny)
		}
		if (role != "user" && role != "assistant") || !jsTruthy(msgAny) || jsTruthy(e.IsMeta) {
			continue
		}
		var ts *string
		if s, ok := e.Timestamp.(string); ok {
			ts = &s
		}
		var msg struct {
			Content json.RawMessage `json:"content"`
			Model   any             `json:"model"`
		}
		if _, ok := msgAny.(map[string]any); !ok || json.Unmarshal(e.Message, &msg) != nil {
			continue
		}
		// Compaction writes its summary as a user message; the board shows it as a divider.
		if jsTruthy(e.Compact) {
			out = append(out, TranscriptEntry{TS: ts, Role: "user", Kind: "compact", Text: jsTrim(contentText(msg.Content))})
			continue
		}
		// Claude Code marks its own canned replies "<synthetic>"; only real models are worth showing.
		model := ""
		if m, ok := msg.Model.(string); ok && role == "assistant" && !strings.HasPrefix(m, "<") {
			model = m
		}
		var str string
		if json.Unmarshal(msg.Content, &str) == nil {
			if jsTrim(str) != "" {
				out = append(out, WithPictures(TranscriptEntry{TS: ts, Role: role, Kind: "text", Text: unwrapPasted(role, str), Model: model}))
			}
			continue
		}
		var items []json.RawMessage
		_ = json.Unmarshal(msg.Content, &items)
		for _, raw := range items {
			var c struct {
				Type     any             `json:"type"`
				Text     any             `json:"text"`
				Thinking any             `json:"thinking"`
				Name     any             `json:"name"`
				Input    json.RawMessage `json:"input"`
				Content  json.RawMessage `json:"content"`
			}
			if json.Unmarshal(raw, &c) != nil {
				continue
			}
			text, _ := c.Text.(string)
			thinking, _ := c.Thinking.(string)
			switch {
			case c.Type == "text" && jsTrim(text) != "":
				out = append(out, WithPictures(TranscriptEntry{TS: ts, Role: role, Kind: "text", Text: unwrapPasted(role, text), Model: model}))
			case c.Type == "thinking" && jsTrim(thinking) != "":
				out = append(out, TranscriptEntry{TS: ts, Role: "assistant", Kind: "thinking", Text: clipUTF16(thinking, 2000), Model: model})
			case c.Type == "tool_use":
				input := "{}"
				if len(c.Input) > 0 && string(c.Input) != "null" {
					input = jsjson.Stringify(c.Input)
				}
				name, ok := c.Name.(string)
				if !ok {
					name = "undefined"
				}
				out = append(out, TranscriptEntry{TS: ts, Role: "assistant", Kind: "tool", Text: name + " " + clipUTF16(input, 600), Model: model})
			case c.Type == "tool_result":
				out = append(out, TranscriptEntry{TS: ts, Role: "user", Kind: "result", Text: clipUTF16(contentText(c.Content), 1500)})
			}
		}
	}
	return out
}
