package daemon

// The error sources that are not a single call site: scheduled jobs that keep
// failing, CI runs on main that fail, and tasks that fail. Each becomes an incident
// (internal/incidents), which opens a fix task.

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"github.com/hanzpo/neopoke/apps/agent/internal/incidents"
	"github.com/hanzpo/neopoke/apps/agent/internal/scheduler"
	"github.com/hanzpo/neopoke/apps/agent/internal/tasks"
)

// scheduleGrace is how long a job must have been failing, with no success since,
// before it counts: long enough to ride out a deploy's restart.
const scheduleGrace = 10 * time.Minute

// checkSchedules reports every enabled job whose latest runs have failed for longer
// than scheduleGrace. Runs from before the job's last change (such as being paused
// and turned back on) do not count: they say nothing about the job as it is now.
func (d *Daemon) checkSchedules() {
	now := time.Now()
	for _, j := range d.sched.Store.List() {
		if j.Enabled == 0 {
			continue
		}
		since, _ := time.Parse(time.RFC3339Nano, j.UpdatedAt)
		streak, first, last := failingStreak(d.sched.Store.History(j.ID, 30), since)
		if streak == 0 || now.Sub(first) < scheduleGrace {
			continue
		}
		detail := fmt.Sprintf("Job #%d %q (%s, %s %s) has failed %d run(s) in a row since %s.", j.ID, j.Name, j.Kind, j.Expression, j.Timezone, streak, first.UTC().Format(time.RFC3339))
		detail += fmt.Sprintf("\nPayload: %s\n\nLatest run (#%d): %s", j.Payload, last.ID, scheduler.FormatScheduleHistory([]*scheduler.Run{last}))
		d.reportCause("schedule:"+j.Name, fmt.Sprintf("the scheduled job %q keeps failing", j.Name), detail, runCause(last))
	}
}

// failingStreak counts the failed runs since the last success and since since (runs
// newest first; running and skipped runs are passed over, and so are runs a restart
// cut off, which say nothing about the job). first is when the streak began.
func failingStreak(runs []*scheduler.Run, since time.Time) (n int, first time.Time, latest *scheduler.Run) {
	for _, r := range runs {
		started, err := time.Parse(time.RFC3339Nano, r.StartedAt)
		if err == nil && started.Before(since) {
			break
		}
		switch r.Status {
		case "failed":
			if e := tasks.Str(r.Error); e == "daemon restarted" || e == "daemon stopped before it finished" {
				continue
			}
			n++
			if latest == nil {
				latest = r
			}
			if err == nil {
				first = started
			}
		case "succeeded":
			return n, first, latest
		}
	}
	return n, first, latest
}

// runCause is what a failed run died of: the last line of its output that is not the
// exit status, so jobs that fail on the same dependency share a fix task.
func runCause(r *scheduler.Run) string {
	if r == nil {
		return ""
	}
	text := tasks.Str(r.Output) + "\n" + tasks.Str(r.Error)
	lines := strings.Split(text, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		l := strings.TrimSpace(lines[i])
		if l == "" || exitLine.MatchString(l) || strings.HasPrefix(l, "output (stdout/stderr)") {
			continue
		}
		return l
	}
	return ""
}

var exitLine = regexp.MustCompile(`^(exited \d+|exit status \d+|timed out.*)$`)

// ciRun is the part of `gh run list --json` we read.
type ciRun struct {
	DatabaseID   int64  `json:"databaseId"`
	HeadSha      string `json:"headSha"`
	Status       string `json:"status"`
	Conclusion   string `json:"conclusion"`
	DisplayTitle string `json:"displayTitle"`
	URL          string `json:"url"`
}

// ghCommand runs gh (swapped in tests).
var ghCommand = func(ctx context.Context, args ...string) ([]byte, error) {
	return exec.CommandContext(ctx, "gh", args...).Output()
}

// checkCI reports the latest deploy run on main when it failed: a failed check means
// nothing was deployed, and nobody else is watching GitHub.
func (d *Daemon) checkCI() {
	repo := getenv("NEOPOKE_GITHUB_REPO", "hanzpo/neopoke")
	ctx, cancel := context.WithTimeout(d.ctx, time.Minute)
	defer cancel()
	out, err := ghCommand(ctx, "run", "list", "--repo", repo, "--branch", "main", "--workflow", "deploy", "--limit", "1",
		"--json", "databaseId,headSha,status,conclusion,displayTitle,url")
	if err != nil {
		log.Printf("[incidents] gh run list: %v", err)
		return
	}
	var runs []ciRun
	if json.Unmarshal(out, &runs) != nil || len(runs) == 0 {
		return
	}
	r := runs[0]
	if r.Status != "completed" || (r.Conclusion != "failure" && r.Conclusion != "timed_out") {
		if r.Status == "completed" && r.Conclusion == "success" {
			d.ciMu.Lock()
			d.lastFailedCI.runID = 0
			d.lastFailedCI.sha = ""
			d.ciMu.Unlock()
		}
		return
	}
	d.ciMu.Lock()
	alreadySeen := d.lastFailedCI.runID == r.DatabaseID && d.lastFailedCI.sha == r.HeadSha
	d.ciMu.Unlock()
	if alreadySeen {
		return
	}
	logs, _ := ghCommand(ctx, "run", "view", fmt.Sprint(r.DatabaseID), "--repo", repo, "--log-failed")
	d.ciMu.Lock()
	d.lastFailedCI.runID = r.DatabaseID
	d.lastFailedCI.sha = r.HeadSha
	d.ciMu.Unlock()
	sha := r.HeadSha
	if len(sha) > 7 {
		sha = sha[:7]
	}
	detail := fmt.Sprintf("The deploy workflow for %s (%q) ended %s, so it was not deployed.\n%s\n\nFailed steps' log tail:\n%s",
		sha, r.DisplayTitle, r.Conclusion, r.URL, tailLines(string(logs), 80))
	// Every red run on main shares one cause: a fix task already on it sees the next
	// failure, rather than each commit opening its own.
	d.reportCause("ci:"+sha, fmt.Sprintf("CI failed on main at %s (%s)", sha, r.DisplayTitle), detail, "ci:main")
}

func tailLines(s string, n int) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

var digits = regexp.MustCompile(`\d+`)

// reportTaskFailure turns a failed task into an incident. Worker failures recur
// before they count (one can be the job's own fault); a durable task that fails failed
// to even start. A fix task that fails goes straight to Hanz, so fixes never loop.
func (d *Daemon) reportTaskFailure(t *tasks.Task) {
	if t.Status != tasks.Failed {
		return
	}
	errText := tasks.Str(t.Error)
	if errText == "daemon restarted" {
		return
	}
	if d.incidents.IsFixTask(t.ID) {
		d.incidents.Escalate(fmt.Sprintf("⚠️ Fix task #%d failed (%s), so its error is still unhandled and needs you.", t.ID, tasks.SliceUTF16(errText, 300)))
		return
	}
	kind := "worker"
	threshold, window := 2, 6*time.Hour
	if t.Kind == tasks.Durable {
		kind, threshold, window = tasks.AgentName(t)+" task", 1, 0
	}
	key := "task:" + t.Kind + ":" + tasks.SliceUTF16(digits.ReplaceAllString(errText, "N"), 80)
	detail := fmt.Sprintf("Task #%d (%s) failed: %s\nGoal: %s", t.ID, t.Kind, errText, tasks.SliceUTF16(t.Goal, 500))
	d.incidents.Report(incidents.Report{Key: key, Summary: fmt.Sprintf("a %s failed: %s", kind, tasks.SliceUTF16(errText, 100)),
		Detail: detail, Cause: errText, Threshold: threshold, Window: window})
}
