package notices

import (
	"regexp"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

const room = "!r:test"

func TestEmptyRoomAddsNothing(t *testing.T) {
	if NewDefault().Take(room) != "" {
		t.Fatal("want empty")
	}
}

func TestHandedOverOnceThenForgotten(t *testing.T) {
	q := NewDefault()
	q.Push(room, "⏰ in 25 min: CS 240: Assignment 1 due")
	block := q.Take(room)
	if !strings.Contains(block, "Assignment 1 due") || !strings.Contains(block, "If they refer to one") {
		t.Fatal(block)
	}
	if q.Take(room) != "" {
		t.Fatal("a second turn must not repeat them")
	}
}

func TestRoomsAreSeparate(t *testing.T) {
	q := NewDefault()
	q.Push(room, "for this room")
	q.Push("!other:test", "for the other room")
	if !strings.Contains(q.Take(room), "for this room") {
		t.Fatal("own")
	}
	if strings.Contains(q.Take("!other:test"), "for this room") {
		t.Fatal("leak")
	}
}

func noticeLines(block string) []string {
	var out []string
	for _, l := range strings.Split(block, "\n") {
		if strings.HasPrefix(l, "- ") {
			out = append(out, l)
		}
	}
	return out
}

func TestOnlyMostRecentKept(t *testing.T) {
	q := New(3)
	for _, n := range []string{"first one", "two", "three", "four"} {
		q.Push(room, n)
	}
	lines := noticeLines(q.Take(room))
	if len(lines) != 3 {
		t.Fatal(lines)
	}
	for _, l := range lines {
		if strings.HasSuffix(l, "first one") {
			t.Fatal("the oldest notice should have been dropped")
		}
	}
	if !strings.HasSuffix(lines[2], "four") {
		t.Fatal(lines)
	}
}

func TestLongMultilineFlattenedAndTruncated(t *testing.T) {
	q := NewDefault()
	q.Push(room, "line one\n\nline two "+strings.Repeat("x", 500))
	line := noticeLines(q.Take(room))[0]
	if strings.Contains(line[2:], "\n") {
		t.Fatal("newline")
	}
	if utf8.RuneCountInString(line) >= 330 {
		t.Fatalf("expected truncation, got %d", len(line))
	}
}

func TestFormatAndLastAt(t *testing.T) {
	q := NewDefault()
	if !q.LastAt(room).IsZero() {
		t.Fatal("zero")
	}
	at := time.Date(2026, 1, 5, 17, 9, 0, 0, time.UTC) // 12:09 PM Toronto
	q.PushAt(room, "a  b", at)
	if !q.LastAt(room).Equal(at) || len(q.Pending(room)) != 1 {
		t.Fatal("lastAt")
	}
	block := q.Take(room)
	want := "[neo posted these into this room since your last message. They came from scheduled jobs, not from you,\n" +
		"but Hanz sees them as coming from you. If they refer to one, this is what they mean.]\n" +
		"- 12:09 PM: a b\n[/posted]"
	if block != want {
		t.Fatalf("%q", block)
	}
	if !regexp.MustCompile(`^$`).MatchString(q.Take(room)) {
		t.Fatal("not cleared")
	}
}
