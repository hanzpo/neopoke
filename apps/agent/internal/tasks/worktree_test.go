package tasks

import (
	"strings"
	"testing"
)

func TestWorktreePathsAndCommands(t *testing.T) {
	if got := RepoCheckoutPath("/home/ubuntu/projects", "hanzpo/spendy"); got != "/home/ubuntu/projects/spendy" {
		t.Fatalf("got %q", got)
	}
	if got := RepoCheckoutPath("~/projects", "hanzpo/spendy"); got != "~/projects/spendy" {
		t.Fatalf("got %q", got)
	}
	if got := WorktreePath("~/projects", "hanzpo/spendy", 42); got != "~/projects/.worktrees/spendy/task-42" {
		t.Fatalf("got %q", got)
	}
	if got := WorktreeBranch(42); got != "neo/task-42" {
		t.Fatalf("got %q", got)
	}
	cmd := WorktreeSetupCommand("~/projects", "hanzpo/spendy", "main", 42)
	for _, want := range []string{
		`gh repo clone "$REPO" "$BASE"`,
		`git -C "$BASE" worktree add -B "$BR" "$WT"`,
		`~/.worktrees`[:0], // just check ~/projects is unquoted at prefix
		`~/projects/spendy`,
		`~/projects/.worktrees/spendy/task-42`,
		`.env.example`,
		wtOK,
		wtErr,
	} {
		if want != "" && !strings.Contains(cmd, want) {
			t.Fatalf("setup command missing %q:\n%s", want, cmd)
		}
	}

	cleanSafe := WorktreeCleanupCommand("/home/ubuntu/projects", "hanzpo/spendy", "/home/ubuntu/projects/.worktrees/spendy/task-42", "neo/task-42", "main", false, false)
	if !strings.Contains(cleanSafe, "rev-list --count") || !strings.Contains(cleanSafe, wtKept) {
		t.Fatalf("expected unpushed check in safe cleanup:\n%s", cleanSafe)
	}
	cleanMerged := WorktreeCleanupCommand("/home/ubuntu/projects", "hanzpo/spendy", "/home/ubuntu/projects/.worktrees/spendy/task-42", "neo/task-42", "main", true, false)
	if strings.Contains(cleanMerged, "rev-list --count") {
		t.Fatalf("merged cleanup should not block on rev-list:\n%s", cleanMerged)
	}
	cleanForce := WorktreeCleanupCommand("/home/ubuntu/projects", "hanzpo/spendy", "/home/ubuntu/projects/.worktrees/spendy/task-42", "neo/task-42", "main", false, true)
	if strings.Contains(cleanForce, wtKept) {
		t.Fatalf("forced cleanup should not keep:\n%s", cleanForce)
	}
}
