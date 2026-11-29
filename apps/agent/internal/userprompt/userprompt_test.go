package userprompt

import (
	"os"
	"strings"
	"testing"
)

func TestSectionOnboardsUntilSaved(t *testing.T) {
	home := t.TempDir()
	if got := Section(home, "\n# Onboarding\n"); got != "# Onboarding" {
		t.Fatalf("no user prompt: %q", got)
	}
	if err := Save(home, "  Sam is a nurse in Leeds.\n"); err != nil {
		t.Fatal(err)
	}
	if got := Section(home, "# Onboarding"); got != "# About the user\n\nSam is a nurse in Leeds." {
		t.Fatalf("saved: %q", got)
	}
	info, _ := os.Stat(Path(home))
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", info.Mode())
	}
}

func TestSaveRejectsEmptyAndHuge(t *testing.T) {
	home := t.TempDir()
	if Save(home, "  \n") == nil {
		t.Fatal("empty saved")
	}
	if Save(home, strings.Repeat("x", MaxBytes+1)) == nil {
		t.Fatal("huge saved")
	}
	if Load(home) != "" {
		t.Fatal("left a file")
	}
}
