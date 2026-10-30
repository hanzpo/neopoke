package tasks

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestFindPRTakesOnlyAPRClaudeOpened(t *testing.T) {
	tool := func(s string) TranscriptEntry { return TranscriptEntry{Role: "assistant", Kind: "tool", Text: s} }
	result := func(s string) TranscriptEntry { return TranscriptEntry{Role: "user", Kind: "result", Text: s} }
	say := func(s string) TranscriptEntry { return TranscriptEntry{Role: "assistant", Kind: "text", Text: s} }
	cases := []struct {
		name    string
		entries []TranscriptEntry
		want    string
	}{
		{"none", []TranscriptEntry{say("hi")}, ""},
		{"mentioned only", []TranscriptEntry{say("Like https://github.com/a/b/pull/3 did."), tool(`Bash {"command":"gh pr view 3"}`), result("https://github.com/a/b/pull/3")}, ""},
		{"push hint is not a PR", []TranscriptEntry{tool(`Bash {"command":"git push -u origin x"}`), result("Create a pull request for 'x' on GitHub by visiting:\n https://github.com/a/b/pull/new/x")}, ""},
		{"gh pr create", []TranscriptEntry{tool(`Bash {"command":"git push && gh pr create --fill"}`), result("https://github.com/hanzpo/neopoke/pull/12\n")}, "https://github.com/hanzpo/neopoke/pull/12"},
		{"already exists", []TranscriptEntry{tool(`Bash {"command":"gh pr create --fill"}`), result("a pull request for branch \"x\" into branch \"main\" already exists:\nhttps://github.com/a/b/pull/7")}, "https://github.com/a/b/pull/7"},
		{"mcp", []TranscriptEntry{tool(`mcp__github__create_pull_request {"owner":"a"}`), result(`{"url":"https://api.github.com/repos/a/b/pulls/9","html_url":"https://github.com/a/b/pull/9"}`)}, "https://github.com/a/b/pull/9"},
		{"parallel calls keep their order", []TranscriptEntry{tool(`Bash {"command":"gh pr create"}`), tool(`Bash {"command":"gh pr view 3"}`), result("https://github.com/a/b/pull/8"), result("https://github.com/a/b/pull/3")}, "https://github.com/a/b/pull/8"},
		{"the latest wins", []TranscriptEntry{tool(`Bash {"command":"gh pr create"}`), result("https://github.com/a/b/pull/8"), say("Opened."), tool(`Bash {"command":"gh pr create"}`), result("https://github.com/a/b/pull/10")}, "https://github.com/a/b/pull/10"},
	}
	for _, c := range cases {
		if got := FindPR(c.entries); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
	if repo, n, ok := ParsePRURL("https://github.com/hanzpo/neopoke/pull/12"); !ok || repo != "hanzpo/neopoke" || n != 12 {
		t.Fatalf("parse = %q %d %v", repo, n, ok)
	}
}

func TestChecksAndState(t *testing.T) {
	view := func(js string) prView {
		var v prView
		if err := json.Unmarshal([]byte(js), &v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	for js, want := range map[string]string{
		`{"statusCheckRollup":[]}`: "",
		`{"statusCheckRollup":[{"status":"COMPLETED","conclusion":"SUCCESS"},{"status":"COMPLETED","conclusion":"SKIPPED"},{"state":"SUCCESS"}]}`: "passing",
		`{"statusCheckRollup":[{"status":"IN_PROGRESS","conclusion":""},{"status":"COMPLETED","conclusion":"SUCCESS"}]}`:                          "pending",
		`{"statusCheckRollup":[{"status":"IN_PROGRESS"},{"status":"COMPLETED","conclusion":"FAILURE"}]}`:                                          "failing",
		`{"statusCheckRollup":[{"state":"PENDING"}]}`: "pending",
		`{"statusCheckRollup":[{"state":"ERROR"}]}`:   "failing",
	} {
		if got := checksOf(view(js)); got != want {
			t.Errorf("checks(%s) = %q, want %q", js, got, want)
		}
	}
	for js, want := range map[string]string{
		`{"state":"OPEN"}`:                PROpen,
		`{"state":"OPEN","isDraft":true}`: PRDraft,
		`{"state":"MERGED"}`:              PRMerged,
		`{"state":"CLOSED"}`:              PRClosed,
	} {
		if got := stateOf(view(js)); got != want {
			t.Errorf("state(%s) = %q, want %q", js, got, want)
		}
	}
}

// fakeGH answers `gh pr view` with whatever state is set.
type fakeGH struct {
	mu    sync.Mutex
	state string
	calls int
}

func (g *fakeGH) run(_ context.Context, args ...string) ([]byte, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.calls++
	return []byte(`{"number":12,"title":"Link tasks to PRs","state":"` + g.state + `","isDraft":false,"headRefName":"pr-links","statusCheckRollup":[{"status":"COMPLETED","conclusion":"SUCCESS"}]}`), nil
}

func (g *fakeGH) set(state string) {
	g.mu.Lock()
	g.state = state
	g.mu.Unlock()
}

const prTranscript = `{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Bash","input":{"command":"gh pr create --fill"}}]}}
{"type":"user","message":{"content":[{"type":"tool_result","content":"https://github.com/hanzpo/neopoke/pull/12"}]}}
`

func TestPRIsTakenLookedUpAndAMergeClosesTheTask(t *testing.T) {
	gh := &fakeGH{state: "OPEN"}
	h := setupDurable(t, "finished", nil, func(o *DurableOptions) {
		o.GH = gh.run
		o.ReadFile = func(string) ReadFile { return func(string) (string, error) { return prTranscript, nil } }
	})
	task := h.startDurable(t, "g", "", "")
	path := "/t.jsonl"
	h.store.SetDurable(task.ID, DurableFields{Transcript: &path})
	h.d.Hook(task.ID, Str(task.HookToken), HookBody{HookEventName: "Stop", LastAssistantMessage: "Opened a PR."})
	waitFor(func() bool { p := h.store.Get(task.ID).PR; return p != nil && p.State == PROpen })
	got := h.store.Get(task.ID)
	if got.PR == nil || got.PR.URL != "https://github.com/hanzpo/neopoke/pull/12" || got.PR.Number != 12 || got.PR.Repo != "hanzpo/neopoke" ||
		got.PR.Title != "Link tasks to PRs" || got.PR.Checks != "passing" || got.PR.Branch != "pr-links" {
		t.Fatalf("pr = %+v", got.PR)
	}
	waitFor(func() bool { return h.store.Get(task.ID).Status == Awaiting })

	// Still open: the task stays as it is.
	h.d.checkPRs(time.Now())
	if s := h.store.Get(task.ID).Status; s != Awaiting {
		t.Fatalf("status = %s", s)
	}
	gh.set("MERGED")
	h.d.checkPRs(time.Now())
	got = h.store.Get(task.ID)
	if got.Status != Done || got.Window != nil || !strings.Contains(Str(got.Progress), "#12 merged") {
		t.Fatalf("after merge: %s %v %q", got.Status, got.Window, Str(got.Progress))
	}
	before := gh.calls
	h.d.checkPRs(time.Now())
	if gh.calls != before {
		t.Fatal("a merged PR is not looked up again")
	}
}

func TestAPRMergedWhileClaudeWorksClosesOnceItStops(t *testing.T) {
	gh := &fakeGH{state: "MERGED"}
	h := setupDurable(t, "finished", nil, func(o *DurableOptions) { o.GH = gh.run })
	task := h.startDurable(t, "g", "", "")
	h.store.SetPR(task.ID, PR{URL: "https://github.com/a/b/pull/12", Repo: "a/b", Number: 12})
	h.d.checkPRs(time.Now())
	if got := h.store.Get(task.ID); got.Status != Running || got.PR.State != PRMerged {
		t.Fatalf("running task: %s %+v", got.Status, got.PR)
	}
	h.d.Hook(task.ID, Str(task.HookToken), HookBody{HookEventName: "Stop", LastAssistantMessage: "Merged it."})
	waitFor(func() bool { return h.store.Get(task.ID).Status == Awaiting })
	h.d.checkPRs(time.Now())
	if got := h.store.Get(task.ID); got.Status != Done {
		t.Fatalf("status = %s", got.Status)
	}
}

func TestAClosedPRLeavesTheTaskOpen(t *testing.T) {
	gh := &fakeGH{state: "CLOSED"}
	h := setupDurable(t, "finished", nil, func(o *DurableOptions) { o.GH = gh.run })
	task := h.startDurable(t, "g", "", "")
	h.d.Hook(task.ID, Str(task.HookToken), HookBody{HookEventName: "Stop", LastAssistantMessage: "Done."})
	waitFor(func() bool { return h.store.Get(task.ID).Status == Awaiting })
	h.store.SetPR(task.ID, PR{URL: "https://github.com/a/b/pull/12", Repo: "a/b", Number: 12})
	h.d.checkPRs(time.Now())
	if got := h.store.Get(task.ID); got.Status != Awaiting || got.PR.State != PRClosed {
		t.Fatalf("got %s %+v", got.Status, got.PR)
	}
}
