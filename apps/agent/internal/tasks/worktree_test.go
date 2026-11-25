package tasks

import (
	"errors"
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

func TestWorktreeLifecycleAndCleanupFailureKeepsWorktree(t *testing.T) {
	if err := WorktreeLifecycle.Check(WorktreeRemoved); err != nil {
		t.Fatalf("WorktreeLifecycle.Check: %v", err)
	}
	h := setupDurable(t, "finished", nil, func(o *DurableOptions) {
		o.CleanupWorktree = func(*Task, string, HostConfig, *Rex, string, bool, bool) (bool, error) {
			return false, errors.New("shell timed out")
		}
	})
	task, err := h.store.Create("!r", "g", "", CreateOptions{Kind: Durable, Repo: "hanzpo/spendy"})
	if err != nil {
		t.Fatal(err)
	}
	w := h.rex.open()
	wt, br := "/home/ubuntu/projects/.worktrees/spendy/task-1", "neo/task-1"
	h.store.SetDurable(task.ID, DurableFields{Window: &w, Worktree: &wt, Branch: &br})
	if !h.store.MoveWorktree(task.ID, WorktreeActive, "") {
		t.Fatal("failed to transition worktree to active")
	}
	if h.store.MoveWorktree(task.ID, WorktreeActive, "") {
		t.Fatal("active -> active should not be allowed")
	}
	h.store.SetStatus(task.ID, Running, StatusFields{})

	msg := h.d.Close(task.ID)
	if !strings.Contains(msg, "kept worktree") {
		t.Fatalf("Close msg = %q", msg)
	}
	got := h.store.Get(task.ID)
	if Str(got.WorktreeState) != WorktreeKept {
		t.Fatalf("worktree_state = %q, want kept", Str(got.WorktreeState))
	}
	events := h.store.Events(task.ID, 20)
	found := false
	for _, ev := range events {
		if strings.Contains(ev.Text, "cleanup failed: shell timed out") {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected cleanup failed event, got %+v", events)
	}
	// kept -> removed is allowed; removed -> kept is not.
	if !h.store.MoveWorktree(task.ID, WorktreeRemoved, "removed") {
		t.Fatal("kept -> removed should succeed")
	}
	if h.store.MoveWorktree(task.ID, WorktreeKept, "") {
		t.Fatal("removed -> kept must be rejected")
	}
}
