package tasks

import (
	"fmt"
	"path"
	"strings"
	"time"

	"github.com/hanzpo/neopoke/apps/agent/internal/fsm"
)

const (
	WorktreeActive  = "active"
	WorktreeRemoved = "removed"
	WorktreeKept    = "kept"

	wtOK      = "__NEOPOKE_WT_OK__"
	wtErr     = "__NEOPOKE_WT_ERR__"
	wtRemoved = "__NEOPOKE_WT_REMOVED__"
	wtKept    = "__NEOPOKE_WT_KEPT__"
)

// WorktreeLifecycle are the allowed worktree_state transitions.
var WorktreeLifecycle = fsm.Machine{
	Table:  "tasks",
	Column: "worktree_state",
	Moves: map[string][]string{
		"":             {WorktreeActive},
		WorktreeActive: {WorktreeRemoved, WorktreeKept},
		WorktreeKept:   {WorktreeRemoved},
	},
}

// RepoShortName returns the repo name without owner ("hanzpo/spendy" -> "spendy").
func RepoShortName(repo string) string {
	repo = strings.TrimSpace(repo)
	if _, name, ok := strings.Cut(repo, "/"); ok {
		return name
	}
	return repo
}

// JoinWorkRoot joins a relative suffix onto workRoot, preserving a leading ~/.
func JoinWorkRoot(workRoot, sub string) string {
	workRoot = strings.TrimRight(workRoot, "/")
	sub = strings.TrimLeft(sub, "/")
	if workRoot == "" {
		return sub
	}
	if sub == "" {
		return workRoot
	}
	return workRoot + "/" + sub
}

// RepoCheckoutPath is the base git clone directory for repo on a host.
func RepoCheckoutPath(workRoot, repo string) string {
	return JoinWorkRoot(workRoot, RepoShortName(repo))
}

// WorktreePath is the isolated worktree directory for a durable task on a host.
func WorktreePath(workRoot, repo string, taskID int64) string {
	return JoinWorkRoot(workRoot, path.Join(".worktrees", RepoShortName(repo), fmt.Sprintf("task-%d", taskID)))
}

// WorktreeBranch is the git branch name for a durable task's worktree.
func WorktreeBranch(taskID int64) string {
	return fmt.Sprintf("neo/task-%d", taskID)
}

// WorktreeSetupCommand builds a POSIX shell command that ensures repo is cloned on the host,
// creates (or reuses) an isolated worktree on branch from origin/<defaultBranch>, copies
// top-level .env* files from the base checkout, and prints a sentinel on completion.
func WorktreeSetupCommand(workRoot, repo, defaultBranch string, taskID int64) string {
	if defaultBranch == "" {
		defaultBranch = "main"
	}
	base := RepoCheckoutPath(workRoot, repo)
	wt := WorktreePath(workRoot, repo, taskID)
	wtParent := JoinWorkRoot(workRoot, path.Join(".worktrees", RepoShortName(repo)))
	branch := WorktreeBranch(taskID)
	return fmt.Sprintf(
		`(set -e; BASE=%s; WT=%s; WTP=%s; BR=%s; DEF=%s; REPO=%s; `+
			`if [ ! -d "$BASE/.git" ]; then mkdir -p %s; gh repo clone "$REPO" "$BASE"; fi; `+
			`git -C "$BASE" fetch origin "$DEF" 2>/dev/null || true; `+
			`if [ ! -d "$WT" ]; then `+
			`mkdir -p "$WTP"; `+
			`if git -C "$BASE" rev-parse --verify "origin/$DEF" >/dev/null 2>&1; then REF="origin/$DEF"; `+
			`elif git -C "$BASE" rev-parse --verify HEAD >/dev/null 2>&1; then REF="HEAD"; else REF=""; fi; `+
			`if [ -n "$REF" ]; then git -C "$BASE" worktree add -B "$BR" "$WT" "$REF"; `+
			`else git -C "$BASE" worktree add --orphan -b "$BR" "$WT"; fi; `+
			`fi; `+
			`for f in "$BASE"/.env "$BASE"/.env.*; do `+
			`[ -f "$f" ] || continue; bn=$(basename "$f"); `+
			`case "$bn" in .env.example|.env.sample|.env.template) continue ;; esac; `+
			`[ -e "$WT/$bn" ] || cp -p "$f" "$WT/$bn"; `+
			`done; `+
			`echo %s) || echo %s`,
		ShPath(base), ShPath(wt), ShPath(wtParent), Shq(branch), Shq(defaultBranch), Shq(repo),
		ShPath(workRoot), wtOK, wtErr,
	)
}

// MainCheckoutSetupCommand ensures repo is cloned at its base checkout when the user opted
// out of worktree isolation.
func MainCheckoutSetupCommand(workRoot, repo string) string {
	base := RepoCheckoutPath(workRoot, repo)
	return fmt.Sprintf(
		`(set -e; BASE=%s; REPO=%s; if [ ! -d "$BASE/.git" ]; then mkdir -p %s; gh repo clone "$REPO" "$BASE"; fi; echo %s) || echo %s`,
		ShPath(base), Shq(repo), ShPath(workRoot), wtOK, wtErr,
	)
}

// WorktreeCleanupCommand removes a task's worktree and branch when safe (clean working tree
// and either merged or zero commits ahead of origin/<defaultBranch>), or unconditionally when
// force is true. Prints wtRemoved or wtKept.
func WorktreeCleanupCommand(workRoot, repo, wt, branch, defaultBranch string, merged, force bool) string {
	if defaultBranch == "" {
		defaultBranch = "main"
	}
	base := RepoCheckoutPath(workRoot, repo)
	check := ""
	if !force {
		aheadCheck := fmt.Sprintf(`AHEAD=$(git -C "$WT" rev-list --count "origin/$DEF..HEAD" 2>/dev/null || echo 1); if [ "$AHEAD" != "0" ]; then echo %s; exit 0; fi; `, wtKept)
		if merged {
			aheadCheck = ""
		}
		check = fmt.Sprintf(`if [ -n "$(git -C "$WT" status --porcelain 2>/dev/null)" ]; then echo %s; exit 0; fi; %s`, wtKept, aheadCheck)
	}
	return fmt.Sprintf(
		`(BASE=%s; WT=%s; BR=%s; DEF=%s; `+
			`if [ ! -d "$WT" ]; then echo %s; exit 0; fi; `+
			`cd "$BASE" 2>/dev/null || cd /; `+
			`%s`+
			`git -C "$BASE" worktree remove --force "$WT" >/dev/null 2>&1 || rm -rf "$WT"; `+
			`git -C "$BASE" worktree prune >/dev/null 2>&1 || true; `+
			`if [ -n "$BR" ]; then git -C "$BASE" branch -D "$BR" >/dev/null 2>&1 || true; fi; `+
			`echo %s)`,
		ShPath(base), ShPath(wt), Shq(branch), Shq(defaultBranch), wtRemoved, check, wtRemoved,
	)
}

// waitSentinel polls a Rex shell block until one of sentinels appears on screen or timeout elapses.
func waitSentinel(rx *Rex, block string, poll, timeout time.Duration, sentinels ...string) (string, string, error) {
	if poll <= 0 {
		poll = 500 * time.Millisecond
	}
	if timeout <= 0 {
		timeout = 90 * time.Second
	}
	deadline := time.Now().Add(timeout)
	for {
		screen, err := rx.Capture(block, 80)
		if err != nil {
			return "", "", err
		}
		// Match a sentinel that stands on its own line (the echoed output, not the typed command).
		for _, line := range strings.Split(screen, "\n") {
			trimmed := strings.TrimSpace(line)
			for _, s := range sentinels {
				if trimmed == s {
					return s, screen, nil
				}
			}
		}
		if time.Now().After(deadline) {
			return "", screen, fmt.Errorf("timed out waiting for shell setup")
		}
		time.Sleep(poll)
	}
}
