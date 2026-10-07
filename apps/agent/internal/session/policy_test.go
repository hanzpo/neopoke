package session

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/hanzpo/neopoke/apps/agent/internal/jev"
)

func answers(newTask, needsCtx float64) jev.Answers {
	return jev.Answers{
		"new_task":      {Type: "noul", Noul: newTask},
		"needs_context": {Type: "noul", Noul: needsCtx},
	}
}

func TestNoSession(t *testing.T) {
	d := IdleDecision(false, time.Time{}, time.UnixMilli(1000), DefaultPolicy, time.Time{})
	if d == nil || *d != (Decision{false, "no-session"}) {
		t.Fatal(d)
	}
}

func TestIdlePastWindow(t *testing.T) {
	now := time.UnixMilli(10_000_000)
	d := IdleDecision(true, now.Add(-DefaultPolicy.Idle-time.Millisecond), now, DefaultPolicy, time.Time{})
	if d == nil || *d != (Decision{true, "idle"}) {
		t.Fatal(d)
	}
	if IdleDecision(true, now.Add(-time.Second), now, DefaultPolicy, time.Time{}) != nil {
		t.Fatal("want undecided")
	}
	// exactly at the window is not idle (strictly greater)
	if IdleDecision(true, now.Add(-DefaultPolicy.Idle), now, DefaultPolicy, time.Time{}) != nil {
		t.Fatal("boundary")
	}
}

func TestTopicChange(t *testing.T) {
	cases := []struct {
		a, b  float64
		fresh bool
	}{{0.95, 0.05, true}, {0.95, 0.6, false}, {0.5, 0.05, false}, {0.8, 0.2, true}}
	for _, c := range cases {
		if d := TopicDecision(answers(c.a, c.b), DefaultPolicy); d.Fresh != c.fresh {
			t.Errorf("%v %v -> %v", c.a, c.b, d)
		}
	}
	if TopicDecision(answers(0.1, 0.1), DefaultPolicy).Reason != "continue" {
		t.Fatal("reason")
	}
}

func TestPushTurnTruncatesAndCaps(t *testing.T) {
	r := Push(nil, Turn{Role: "user", Text: strings.Repeat("x", 1000)})
	if len([]rune(r[0].Text)) != 401 {
		t.Fatal(len(r[0].Text))
	}
	for i := 0; i < 10; i++ {
		r = Push(r, Turn{Role: "assistant", Text: fmt.Sprintf("t%d", i)})
	}
	if len(r) != 6 || r[5].Text != "t9" {
		t.Fatal(r)
	}
	// 400 code units exactly is not truncated
	if got := Push(nil, Turn{Text: strings.Repeat("é", 400)})[0].Text; got != strings.Repeat("é", 400) {
		t.Fatal("400")
	}
}

func TestNoticeKeepsThreadAlive(t *testing.T) {
	now := time.Now()
	longAgo := now.Add(-3 * time.Hour) // Hanz last spoke three hours ago
	if d := IdleDecision(true, longAgo, now, DefaultPolicy, time.Time{}); d == nil || !d.Fresh {
		t.Fatal("without the notice this is plainly idle")
	}
	if IdleDecision(true, longAgo, now, DefaultPolicy, now.Add(-4*time.Minute)) != nil {
		t.Fatal("neo posted a reminder four minutes ago, so his reply belongs to that")
	}
}

func TestOldNoticeDoesNotKeepAlive(t *testing.T) {
	now := time.Now()
	stale := now.Add(-5 * time.Hour)
	if d := IdleDecision(true, stale, now, DefaultPolicy, stale); d == nil || *d != (Decision{true, "idle"}) {
		t.Fatal(d)
	}
}

func TestQuestionsShape(t *testing.T) {
	q := Questions["new_task"]
	c := q.Criteria.(map[string]string)
	if q.Type != "noul" || !strings.HasPrefix(c["true"], "`prompt` changes subject") || len(Questions) != 2 {
		t.Fatal(q)
	}
}
