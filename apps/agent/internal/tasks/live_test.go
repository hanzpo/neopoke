package tasks

import (
	"os"
	"strings"
	"testing"
)

func TestLiveReply(t *testing.T) {
	read := func(name string) string {
		b, err := os.ReadFile("testdata/" + name)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	got := LiveReply(read("live-streaming.txt"))
	if !strings.HasPrefix(got, "Five fruits\n\n- Apple\n- Banana") && !strings.HasPrefix(got, "Five fruits\n- Apple\n- Banana") {
		t.Fatalf("start: %q", got[:min(len(got), 80)])
	}
	if !strings.Contains(got, "sixteen, seventeen, eighteen") || !strings.HasSuffix(got, "fifty-five,") {
		t.Fatalf("wrapped lines not joined: %q", got)
	}
	if strings.Contains(got, "─") || strings.Contains(got, "❯") {
		t.Fatalf("kept the input box: %q", got)
	}
	if got := LiveReply(read("live-done.txt")); got != "" {
		t.Fatalf("finished turn should have no draft, got %q", got[:min(len(got), 80)])
	}
	tool := "⏺ Bash(ls)\n  ⎿  Running…\n" + strings.Repeat("─", 40) + "\n❯ \n" + strings.Repeat("─", 40) + "\n  esc to interrupt\n"
	if got := LiveReply(tool); got != "" {
		t.Fatalf("tool call is not a reply: %q", got)
	}
}

func TestParseTranscriptUnwrapsPastes(t *testing.T) {
	line := `{"type":"user","timestamp":"2026-10-20T23:13:06Z","message":{"role":"user","content":"\n\n<pasted_content id=\"e246\">\nline one\nline two\n</pasted_content id=\"e246\">\n"}}`
	got := ParseTranscript(line)
	if len(got) != 1 || got[0].Text != "line one\nline two" {
		t.Fatalf("got %+v", got)
	}
}
