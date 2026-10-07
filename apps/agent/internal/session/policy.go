// Package session decides when a room should silently start a fresh pi session, so
// the user never has to type /new. Pure logic here; the daemon supplies Jev answers.
package session

import (
	"time"
	"unicode/utf16"

	"github.com/hanzpo/neopoke/apps/agent/internal/jev"
	"github.com/hanzpo/neopoke/apps/agent/internal/tasks"
)

// Turn is one line of the rolling transcript (Jev state: recent_turns).
type Turn struct {
	Role string `json:"role"` // "user" | "assistant"
	Text string `json:"text"`
}

// Policy holds the thresholds.
type Policy struct {
	// Idle starts fresh after this much silence, regardless of content.
	Idle time.Duration
	// NewTaskMin: Jev P(new task) must be at least this ...
	NewTaskMin float64
	// NeedsContextMax: ... and P(needs prior context) at most this, to reset on topic change.
	NeedsContextMax float64
}

// DefaultPolicy is the TS DEFAULT_POLICY.
var DefaultPolicy = Policy{Idle: time.Hour, NewTaskMin: 0.8, NeedsContextMax: 0.2}

// Questions are the Jev questions behind a topic-change decision.
var Questions = jev.Questions{
	"new_task": jev.Noul(
		"Does `prompt` begin a new topic or task, unrelated to both `recent_turns` and `recent_notices`? "+
			"`recent_notices` are messages neo posted into the chat by itself (reminders, deadline changes, urgent mail).",
		"`prompt` changes subject or goal; it is not a follow-up, correction, or continuation of anything in `recent_turns` or a reply to anything in `recent_notices`.",
		"`prompt` continues, refines, answers, or refers back to something in `recent_turns`, or responds to one of `recent_notices`.",
	),
	"needs_context": jev.Noul(
		"Would a good answer to `prompt` require the content of `recent_turns` or `recent_notices`?",
		"`prompt` uses pronouns, 'that', 'it', 'the same', disputes or corrects something already said, or otherwise depends on what was just discussed or posted.",
		"`prompt` is self-contained and could be answered well by someone who saw neither.",
	),
}

// Reasons a decision can give.
const (
	NoSession      = "no-session"
	Idle           = "idle"
	TopicChange    = "topic-change"
	Continue       = "continue"
	JevUnavailable = "jev-unavailable"
)

// Decision says whether to start fresh, and why.
type Decision struct {
	Fresh  bool   `json:"fresh"`
	Reason string `json:"reason"`
}

// IdleDecision needs no model call; nil means undecided (ask Jev).
//
// lastNotice is when neo last posted into the room by itself (a reminder, a deadline
// change), zero if never. That counts as activity: if neo spoke five minutes ago,
// Hanz's next message is probably a reply to it, and starting a fresh thread there
// loses exactly the context he is talking about.
func IdleDecision(hasSession bool, lastActivity, now time.Time, policy Policy, lastNotice time.Time) *Decision {
	if !hasSession {
		return &Decision{Fresh: false, Reason: NoSession}
	}
	last := lastActivity
	if lastNotice.After(last) {
		last = lastNotice
	}
	if ms(now)-ms(last) > policy.Idle.Milliseconds() {
		return &Decision{Fresh: true, Reason: Idle}
	}
	return nil
}

// ms is milliseconds since the epoch; the zero time counts as the epoch, like the TS's 0.
func ms(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixMilli()
}

// TopicDecision decides from Jev answers. Conservative: both conditions must hold.
func TopicDecision(answers jev.Answers, policy Policy) Decision {
	newTask := answers["new_task"].Noul
	needsCtx := answers["needs_context"].Noul
	if newTask >= policy.NewTaskMin && needsCtx <= policy.NeedsContextMax {
		return Decision{Fresh: true, Reason: TopicChange}
	}
	return Decision{Fresh: false, Reason: Continue}
}

// PushTurn keeps a compact rolling transcript for Jev state (TS defaults: max 6, maxChars 400).
func PushTurn(recent []Turn, turn Turn, max, maxChars int) []Turn {
	text := turn.Text
	if len(utf16.Encode([]rune(text))) > maxChars {
		text = tasks.SliceUTF16(text, maxChars) + "…"
	}
	out := append(append([]Turn{}, recent...), Turn{Role: turn.Role, Text: text})
	if len(out) > max {
		out = out[len(out)-max:]
	}
	return out
}

// Push is PushTurn with the TS defaults.
func Push(recent []Turn, turn Turn) []Turn { return PushTurn(recent, turn, 6, 400) }
