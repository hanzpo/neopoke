package tasks

import (
	"strings"
	"testing"
)

func TestTermFilterDropsSnapshotAndRexMessages(t *testing.T) {
	f := newTermFilter(42)
	stream := "GHOSTSNP\x01\x00binary\x1b_rex1;7;fake\x1b\\more" +
		"\x1b_rex1;42;{\"type\":\"resize\",\"cols\":80}\x1b\\" +
		"$ ls\r\n\x1b_rex1;9;{}\x1b\\a\x1b_rex1;42;{\"type\":\"theme\"}\x1b\\b"
	var got strings.Builder
	for i := 0; i < len(stream); i += 3 {
		got.Write(f.feed([]byte(stream[i:min(i+3, len(stream))])))
	}
	if want := "$ ls\r\n\x1b_rex1;9;{}\x1b\\ab"; got.String() != want {
		t.Fatalf("%q", got.String())
	}
}

func TestTermFilterWholeChunks(t *testing.T) {
	f := newTermFilter(5)
	if out := f.feed([]byte("snap\x1b_rex1;5;{}\x1b\\hi")); string(out) != "hi" {
		t.Fatalf("%q", out)
	}
	if out := f.feed([]byte("\x1b")); len(out) != 0 {
		t.Fatalf("%q", out)
	}
	if out := f.feed([]byte("[0m")); string(out) != "\x1b[0m" {
		t.Fatalf("%q", out)
	}
}
