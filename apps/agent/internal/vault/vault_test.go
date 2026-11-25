package vault

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func newVault(t *testing.T, files map[string]string) *Vault {
	t.Helper()
	root := t.TempDir()
	for p, text := range files {
		full := filepath.Join(root, filepath.FromSlash(p))
		os.MkdirAll(filepath.Dir(full), 0o755)
		if err := os.WriteFile(full, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	bin, _ := filepath.Abs("testdata/fake-nsync.sh")
	return New(root, bin)
}

func TestCleanRejectsEscapesAndHiddenFolders(t *testing.T) {
	for _, bad := range []string{"", "/etc/passwd", "../x.md", "a/../../x.md", ".nsync/state", "a/.git/x", "a//b.md"} {
		if _, err := Clean(bad); !errors.Is(err, ErrBadPath) {
			t.Errorf("Clean(%q) = %v, want ErrBadPath", bad, err)
		}
	}
	if got, err := Clean(`areas\school\cs 241.md`); err != nil || got != "areas/school/cs 241.md" {
		t.Fatalf("Clean = %q, %v", got, err)
	}
}

func TestListSkipsHiddenAndNonMarkdown(t *testing.T) {
	v := newVault(t, map[string]string{"a.md": "a", "b/c.md": "c", ".obsidian/x.md": "x", "pic.png": "p", "b/.hidden.md": "h"})
	list, err := v.List()
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, n := range list {
		paths = append(paths, n.Path)
	}
	if strings.Join(paths, ",") != "a.md,b/c.md" || list[1].Title != "c" {
		t.Fatalf("List = %v", list)
	}
}

func TestSaveWritesWhenUnchangedAndMergesWhenChanged(t *testing.T) {
	ctx := context.Background()
	v := newVault(t, map[string]string{"n.md": "one\ntwo\nthree\n"})
	f, _ := v.Read("n.md")
	s, err := v.Save(ctx, "n.md", f.Text, f.Version, "one\nTWO\nthree\n")
	if err != nil || s.Merged || s.Text != "one\nTWO\nthree\n" {
		t.Fatalf("plain save = %+v, %v", s, err)
	}
	os.WriteFile(filepath.Join(v.Root, "n.md"), []byte("one\nTWO\nTHREE\n"), 0o644)
	s, err = v.Save(ctx, "n.md", "one\nTWO\nthree\n", s.Version, "ONE\nTWO\nthree\n")
	if err != nil || !s.Merged || s.Text != "ONE\nTWO\nTHREE\n" {
		t.Fatalf("merged save = %+v, %v", s, err)
	}
	b, _ := os.ReadFile(filepath.Join(v.Root, "n.md"))
	if string(b) != s.Text || s.Version != Version(b) {
		t.Fatalf("on disk %q, version %s", b, s.Version)
	}
}

func TestSaveCreatesOnlyNewNotes(t *testing.T) {
	ctx := context.Background()
	v := newVault(t, map[string]string{"n.md": "x"})
	if _, err := v.Save(ctx, "n.md", "", "", "y"); err == nil {
		t.Fatal("created over an existing note")
	}
	s, err := v.Save(ctx, "new/folder/m.md", "", "", "hello")
	if err != nil || s.Text != "hello" {
		t.Fatalf("create = %+v, %v", s, err)
	}
	if _, err := v.Save(ctx, "x.txt", "", "", "no"); !errors.Is(err, ErrBadPath) {
		t.Fatalf("non-markdown save = %v", err)
	}
}

func TestSwapRefusesWhenTheFileChangedUnderneath(t *testing.T) {
	v := newVault(t, map[string]string{"n.md": "theirs"})
	full := filepath.Join(v.Root, "n.md")
	ok, err := swap(full, []byte("what I read"), true, []byte("mine"))
	if err != nil || ok {
		t.Fatalf("swap over a changed file = %v, %v", ok, err)
	}
	ok, err = swap(full, []byte("theirs"), true, []byte("mine"))
	b, _ := os.ReadFile(full)
	if err != nil || !ok || string(b) != "mine" {
		t.Fatalf("swap = %v, %v, %q", ok, err, b)
	}
}

func TestSearchAndBacklinks(t *testing.T) {
	v := newVault(t, map[string]string{
		"areas/school/cs 241.md": "# CS 241\nmidterm is Oct 30\n",
		"daily.md":               "study for [[cs 241]] midterm\nnothing\n",
		"links.md":               "see [notes](areas/school/cs%20241.md)\n",
	})
	hits := v.Search("midterm 241", 10)
	if len(hits) != 2 || hits[0].Path != "areas/school/cs 241.md" || hits[0].Line != 2 || hits[1].Path != "daily.md" {
		t.Fatalf("Search = %+v", hits)
	}
	if names := v.Search("school 241", 10); len(names) == 0 || names[0].Line != 0 {
		t.Fatalf("name search = %+v", names)
	}
	if clamped := v.Search("midterm 241", 0); len(clamped) != 1 {
		t.Fatalf("clamped limit=0 -> 1, got %+v", clamped)
	}
	back := v.Backlinks("areas/school/cs 241.md")
	if len(back) != 2 || back[0].Path != "daily.md" || back[0].Line != 1 || back[1].Path != "links.md" {
		t.Fatalf("Backlinks = %+v", back)
	}
}

func TestTodosKeepOnlyTheTodoNoteAndContextTakesTheLinesUnder(t *testing.T) {
	ctx := context.Background()
	v := newVault(t, map[string]string{TodoFile: "# To do\n## now\n- [ ] write the essay ^a1b2\n  - outline first\n  - 1500 words\n- [ ] other\n\n## later\n"})
	list, version, err := v.Todos(ctx)
	if err != nil || len(list) != 2 || list[0].ID != "a1b2" || list[1].Text != "old thing" || !list[1].Done || version == "" {
		t.Fatalf("Todos = %+v, %q, %v", list, version, err)
	}
	if Find(list, "^a1b2") == nil || Find(list, "3") == nil || Find(list, "^zz") != nil {
		t.Fatal("Find")
	}
	c := v.Context(list[0])
	if !strings.Contains(c, "To do › now") || !strings.Contains(c, "outline first") || !strings.Contains(c, "1500 words") || strings.Contains(c, "other") {
		t.Fatalf("Context = %q", c)
	}
	if h := v.Headings(); strings.Join(h, ",") != "now,later" {
		t.Fatalf("Headings = %v", h)
	}
}

func TestEditTodoPassesOpsToNsync(t *testing.T) {
	ctx := context.Background()
	v := newVault(t, map[string]string{TodoFile: "- [ ] x\n"})
	args := filepath.Join(t.TempDir(), "args")
	t.Setenv("NSYNC_ARGS", args)
	text := "new words"
	if _, err := v.EditTodo(ctx, "^a1b2", Edit{Tick: true, Text: &text, Fields: map[string]string{"due": "2026-11-12", "agent": ""}, EnsureID: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := v.EditTodo(ctx, "^a1b2", Edit{}); err == nil {
		t.Fatal("empty edit accepted")
	}
	if _, err := v.AddTodo(ctx, "  buy\nmilk ", "now", map[string]string{"due": "2026-11-11"}, true); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(args)
	got := strings.Split(strings.TrimSpace(string(b)), "\n")
	want := []string{
		"edit to do.md ^a1b2 --json --tick --text new words --field agent= --field due=2026-11-12 --ensure-id",
		"add buy milk --file to do.md --json --under now --field due=2026-11-11 --id",
	}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("nsync calls:\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}
