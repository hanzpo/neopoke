package owner

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestHanzByDefault(t *testing.T) {
	t.Setenv("NEOPOKE_OWNER_NAME", "")
	t.Setenv("NEOPOKE_HOME", t.TempDir())
	got := Render("You help {{owner}}.\n\n{{owner_profile}}\n\n## Next")
	if !strings.HasPrefix(got, "You help Hanz.\n\n## Who you're talking to\n\nHanz (Hanz Po") || !strings.HasSuffix(got, "over time.\n\n## Next") {
		t.Fatalf("got %q", got)
	}
}

func TestOtherOwner(t *testing.T) {
	home := t.TempDir()
	t.Setenv("NEOPOKE_OWNER_NAME", "Alex")
	t.Setenv("NEOPOKE_HOME", home)
	if got := Render("You help {{owner}}.\n\n{{owner_profile}}\n\n## Next"); got != "You help Alex.\n\n## Next" {
		t.Fatalf("got %q", got)
	}
	os.WriteFile(filepath.Join(home, "owner.md"), []byte("{{owner}} likes tea.\n"), 0o644)
	if got := Render("{{owner_profile}}\n\n## Next"); got != "## Who you're talking to\n\nAlex likes tea.\n\n## Next" {
		t.Fatalf("got %q", got)
	}
}
