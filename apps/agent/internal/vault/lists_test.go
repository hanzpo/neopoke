package vault

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

const listsNote = "---\ntags: [personal]\n---\n# To do\n\n## now\n- [ ] essay ^a1\n  - outline\n- [ ] gym ^b2\n\n## this term\n- [ ] ddia ^c3\n\n## later\n- [ ] leetcode\n"

func listsVault(t *testing.T) *Vault {
	t.Helper()
	return newVault(t, map[string]string{TodoFile: listsNote})
}

func todoText(t *testing.T, v *Vault) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(v.Root, TodoFile))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestMoveTodoCarriesItsSubItemsAcrossLists(t *testing.T) {
	ctx := context.Background()
	v := listsVault(t)
	if err := v.MoveTodo(ctx, "^a1", "this term", "", ""); err != nil {
		t.Fatal(err)
	}
	want := "---\ntags: [personal]\n---\n# To do\n\n## now\n- [ ] gym ^b2\n\n## this term\n- [ ] ddia ^c3\n- [ ] essay ^a1\n  - outline\n\n## later\n- [ ] leetcode\n"
	if got := todoText(t, v); got != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}
	if err := v.MoveTodo(ctx, "^a1", "", "^c3", ""); err != nil {
		t.Fatal(err)
	}
	if got := todoText(t, v); got != "---\ntags: [personal]\n---\n# To do\n\n## now\n- [ ] gym ^b2\n\n## this term\n- [ ] essay ^a1\n  - outline\n- [ ] ddia ^c3\n\n## later\n- [ ] leetcode\n" {
		t.Fatalf("reorder:\n%s", got)
	}
}

func TestMoveTodoByLineNeedsTheSameVersion(t *testing.T) {
	ctx := context.Background()
	v := listsVault(t)
	if err := v.MoveTodo(ctx, "15", "now", "", "old"); !errors.Is(err, ErrStale) {
		t.Fatalf("stale line target = %v", err)
	}
	f, _ := v.Read(TodoFile)
	if err := v.MoveTodo(ctx, "15", "now", "^a1", f.Version); err != nil {
		t.Fatal(err)
	}
	if got := todoText(t, v); got != "---\ntags: [personal]\n---\n# To do\n\n## now\n- [ ] leetcode\n- [ ] essay ^a1\n  - outline\n- [ ] gym ^b2\n\n## this term\n- [ ] ddia ^c3\n\n## later\n" {
		t.Fatalf("got\n%s", got)
	}
}

func TestListsAddRenameMoveDelete(t *testing.T) {
	ctx := context.Background()
	v := listsVault(t)
	if err := v.AddList(ctx, "to buy", "this term"); err != nil {
		t.Fatal(err)
	}
	if err := v.AddList(ctx, "NOW", ""); err == nil {
		t.Fatal("duplicate list allowed")
	}
	if err := v.AddList(ctx, "someday", ""); err != nil {
		t.Fatal(err)
	}
	if err := v.RenameList(ctx, "later", "career"); err != nil {
		t.Fatal(err)
	}
	if err := v.MoveList(ctx, "career", "now"); err != nil {
		t.Fatal(err)
	}
	if err := v.DeleteList(ctx, "this term"); err != nil {
		t.Fatal(err)
	}
	if err := v.RenameList(ctx, "nope", "x"); !errors.Is(err, ErrNoList) {
		t.Fatalf("rename missing = %v", err)
	}
	want := "---\ntags: [personal]\n---\n# To do\n\n## career\n- [ ] leetcode\n\n## now\n- [ ] essay ^a1\n  - outline\n- [ ] gym ^b2\n\n## to buy\n\n## someday\n"
	if got := todoText(t, v); got != want {
		t.Fatalf("got\n%q\nwant\n%q", got, want)
	}
	if h := v.Headings(); len(h) != 4 || h[0] != "career" || h[3] != "someday" {
		t.Fatalf("Headings = %v", h)
	}
}

func TestListsStartTheNoteWhenThereIsNone(t *testing.T) {
	v := newVault(t, nil)
	if err := v.AddList(context.Background(), "now", ""); err != nil {
		t.Fatal(err)
	}
	if got := todoText(t, v); got != "## now\n" {
		t.Fatalf("%q", got)
	}
}
