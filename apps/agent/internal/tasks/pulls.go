// Pull requests: a durable task's PR is the one the agent opened from its session, found
// in the transcript (the result of `gh pr create` or GitHub's create_pull_request). The
// watchdog asks gh for its state each minute until it is merged or closed, and a merge
// while the agent waits for instructions closes the task: merging is Hanz saying it's done.

package tasks

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"regexp"
	"strconv"
	"time"

	"github.com/hanzpo/neopoke/apps/agent/internal/db"
)

// PR states.
const (
	PROpen   = "open"
	PRDraft  = "draft"
	PRMerged = "merged"
	PRClosed = "closed"
)

// PR is a task's pull request as GitHub last reported it.
type PR struct {
	URL    string `json:"url"`
	Repo   string `json:"repo"`
	Number int    `json:"number"`
	Title  string `json:"title,omitempty"`
	// State is open, draft, merged or closed; "" until gh has answered.
	State string `json:"state,omitempty"`
	// Checks is passing, failing or pending; "" when the PR has none.
	Checks    string `json:"checks,omitempty"`
	Branch    string `json:"branch,omitempty"`
	CheckedAt string `json:"checked_at,omitempty"`
}

// Final reports whether the PR can no longer change (merged or closed).
func (p *PR) Final() bool { return p.State == PRMerged || p.State == PRClosed }

var (
	prURLRe   = regexp.MustCompile(`https://github\.com/([\w.-]+/[\w.-]+)/pull/(\d+)`)
	createsPR = regexp.MustCompile(`gh pr create|create_pull_request`)
)

// ParsePRURL is a GitHub pull request URL's repo and number; ok false if it is not one.
func ParsePRURL(url string) (repo string, number int, ok bool) {
	m := prURLRe.FindStringSubmatch(url)
	if m == nil {
		return "", 0, false
	}
	n, _ := strconv.Atoi(m[2])
	return m[1], n, true
}

// FindPR is the URL of the last pull request the agent opened in a transcript, "" if none.
// Only a PR-creating call's result counts (gh also prints the URL when one already
// exists for the branch); PRs it merely mentions are not the task's.
func FindPR(entries []TranscriptEntry) string {
	url := ""
	// Calls made together come back as results in the same order.
	var pending []bool
	for _, e := range entries {
		switch e.Kind {
		case "tool":
			pending = append(pending, createsPR.MatchString(e.Text))
		case "result":
			if len(pending) == 0 {
				continue
			}
			if pending[0] {
				if m := prURLRe.FindAllString(e.Text, -1); len(m) > 0 {
					url = m[len(m)-1]
				}
			}
			pending = pending[1:]
		case "text", "compact":
			pending = nil
		}
	}
	return url
}

// prView is the part of `gh pr view --json` read here.
type prView struct {
	Number      int    `json:"number"`
	Title       string `json:"title"`
	State       string `json:"state"`
	IsDraft     bool   `json:"isDraft"`
	HeadRefName string `json:"headRefName"`
	Checks      []struct {
		Status     string `json:"status"`
		Conclusion string `json:"conclusion"`
		State      string `json:"state"`
	} `json:"statusCheckRollup"`
}

// checksOf sums up a PR's check runs and commit statuses.
func checksOf(v prView) string {
	if len(v.Checks) == 0 {
		return ""
	}
	pending := false
	for _, c := range v.Checks {
		// Check runs have a status and conclusion; commit statuses only a state.
		switch {
		case c.State == "FAILURE" || c.State == "ERROR":
			return "failing"
		case c.State == "PENDING" || c.State == "EXPECTED":
			pending = true
		case c.State != "":
		case c.Status != "COMPLETED":
			pending = true
		case c.Conclusion != "SUCCESS" && c.Conclusion != "NEUTRAL" && c.Conclusion != "SKIPPED":
			return "failing"
		}
	}
	if pending {
		return "pending"
	}
	return "passing"
}

func stateOf(v prView) string {
	switch {
	case v.State == "MERGED":
		return PRMerged
	case v.State == "CLOSED":
		return PRClosed
	case v.IsDraft:
		return PRDraft
	}
	return PROpen
}

// GHCommand runs gh as the daemon's user (the board's PR states come from its login).
func GHCommand(ctx context.Context, args ...string) ([]byte, error) {
	return exec.CommandContext(ctx, "gh", args...).Output()
}

func (d *DurableTasks) gh(ctx context.Context, args ...string) ([]byte, error) {
	if d.d.GH != nil {
		return d.d.GH(ctx, args...)
	}
	return GHCommand(ctx, args...)
}

// takePR records the PR the agent opened, when it is new, and looks it up.
func (d *DurableTasks) takePR(t *Task, entries []TranscriptEntry) {
	url := FindPR(entries)
	if url == "" || (t.PR != nil && t.PR.URL == url) {
		return
	}
	repo, n, _ := ParsePRURL(url)
	pr := PR{URL: url, Repo: repo, Number: n}
	d.d.Store.SetPR(t.ID, pr)
	d.d.Store.Event(t.ID, "message", "pull request: "+url)
	go d.refreshPR(t.ID)
}

// refreshPR asks gh for a task's PR, records it, and closes the task when the PR merged
// while the agent waits for instructions.
func (d *DurableTasks) refreshPR(id int64) {
	t := d.d.Store.Get(id)
	if t == nil || t.PR == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out, err := d.gh(ctx, "pr", "view", t.PR.URL, "--json", "number,title,state,isDraft,headRefName,statusCheckRollup")
	if err != nil {
		return
	}
	var v prView
	if json.Unmarshal(out, &v) != nil {
		return
	}
	pr := *t.PR
	was := pr.State
	pr.Title, pr.State, pr.Checks, pr.Branch, pr.CheckedAt = v.Title, stateOf(v), checksOf(v), v.HeadRefName, db.Now()
	// Another PR may have been taken from the transcript meanwhile.
	if cur := d.d.Store.Get(id); cur == nil || cur.PR == nil || cur.PR.URL != pr.URL {
		return
	}
	d.d.Store.SetPR(id, pr)
	if was != "" && was != pr.State {
		d.d.Store.Event(id, "status", fmt.Sprintf("pull request #%d %s", pr.Number, pr.State))
	}
	d.closeIfMerged(id)
}

// closeIfMerged closes a task whose PR merged while the agent waits for instructions. Running
// or blocked, the agent is still on it; it closes once it finishes its turn.
func (d *DurableTasks) closeIfMerged(id int64) {
	t := d.d.Store.Get(id)
	if t == nil || t.PR == nil || t.PR.State != PRMerged || t.Status != Awaiting || Str(t.Window) == "" {
		return
	}
	d.Close(id)
	d.d.Store.Progress(id, fmt.Sprintf("Closed: pull request #%d merged", t.PR.Number))
}

// prWindow is how long after a task finished its PR is still looked up.
const prWindow = 7 * 24 * time.Hour

// checkPRs looks up every PR that can still change, of tasks live or recently finished,
// and closes tasks whose PR merged while the agent was still working once it is done.
func (d *DurableTasks) checkPRs(now time.Time) {
	for _, t := range d.d.Store.WithPRs(100) {
		if t.PR.Final() {
			d.closeIfMerged(t.ID)
			continue
		}
		if at, ok := parseTime(t.FinishedAt); ok && now.Sub(at) > prWindow {
			continue
		}
		d.refreshPR(t.ID)
	}
}
