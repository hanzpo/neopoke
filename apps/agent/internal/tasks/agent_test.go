package tasks

import (
	"os"
	"strings"
	"testing"

	"github.com/hanzpo/neopoke/apps/agent/internal/usage"
)

const codexReady = "› Ask Codex to do anything\n  gpt-5.6-luna high · /work\n  ? for shortcuts"

func startAgent(t *testing.T, h *harness, agent, host string) *Task {
	t.Helper()
	task, err := h.store.Create("!r", "fix it", "", CreateOptions{Kind: Durable, Host: host, Agent: agent})
	if err != nil {
		t.Fatal(err)
	}
	h.d.Pump()
	want := AgentByID(agent).Name() + " is working"
	waitFor(func() bool { return Str(h.store.Get(task.ID).Progress) == want })
	if p := Str(h.store.Get(task.ID).Progress); p != want {
		t.Fatalf("task did not start: %q", p)
	}
	return h.store.Get(task.ID)
}

func launched(h *harness) string {
	if typed := h.rex.typed(agent1); len(typed) > 0 {
		return typed[0]
	}
	return ""
}

func TestCodexStartsTrustsFolderAndTakesTheModel(t *testing.T) {
	h := setupDurable(t, "finished", []string{"loading", "Trust this folder? Codex can read, edit, and run files here\n› 1. Trust and continue", codexReady}, func(o *DurableOptions) {
		o.Model = func(a string) string {
			if a == AgentCodex {
				return "gpt-5.6-luna"
			}
			return ""
		}
	})
	task := startAgent(t, h, AgentCodex, "")
	cmd := launched(h)
	for _, want := range []string{
		"mkdir -p /home/ubuntu/projects && cd /home/ubuntu/projects && codex --dangerously-bypass-approvals-and-sandbox --dangerously-bypass-hook-trust --enable hooks -c check_for_update_on_startup=false -m gpt-5.6-luna ",
		`-c 'hooks.Stop=[{hooks=[{type="command",command="curl -s -m 10 -o /dev/null -X POST -H content-type:application/json -H x-neopoke-hook:` + Str(task.HookToken) + ` --data-binary @- http://127.0.0.1:7331/durable/` + itoa(task.ID) + `/hook",timeout=15}]}]'`,
		"'hooks.PermissionRequest=",
	} {
		if !strings.Contains(cmd, want) {
			t.Fatalf("missing %q in\n%s", want, cmd)
		}
	}
	// After the command line, the trust question and the paste.
	if n := len(h.rex.find("send-key -s neopoke-agent -b " + agent1 + " enter")); n != 3 {
		t.Fatalf("trust answered with enter: %d enters", n)
	}

	h.d.Hook(task.ID, Str(task.HookToken), HookBody{HookEventName: "PermissionRequest", ToolName: "shell"})
	waitFor(func() bool { _, b := h.counts(); return b == 1 })
	if _, b := h.counts(); b != 1 || h.blocked[0].question != "Codex is asking for permission to use shell" {
		t.Fatalf("blocked = %+v", h.blocked)
	}
	if msg, _ := h.d.Stop(task.ID); msg != "interrupted Codex in task #"+itoa(task.ID)+"; the window is still open (close_task to remove it)" {
		t.Fatal(msg)
	}
}

func TestOpenCodeLaunchAndDoubleEscape(t *testing.T) {
	h := setupDurable(t, "finished", []string{"┃  Ask anything… \"Fix a TODO in the codebase\""}, nil)
	task := startAgent(t, h, AgentOpenCode, HostMac)
	cmd := launched(h)
	want := "mkdir -p /home/ubuntu/projects && cd /home/ubuntu/projects && NEOPOKE_HOOK_URL=http://127.0.0.1:7331/durable/" + itoa(task.ID) + "/hook NEOPOKE_HOOK_TOKEN=" + Str(task.HookToken) +
		" NEOPOKE_TASK=" + itoa(task.ID) + ` OPENCODE_CONFIG_DIR=/opt/neopoke/apps/agent/opencode OPENCODE_CONFIG_CONTENT='{"autoupdate":false}' opencode --standalone --auto`
	if cmd != want {
		t.Fatalf("command =\n%s\nwant\n%s", cmd, want)
	}
	if _, err := os.Stat("../../opencode/plugins/neopoke.js"); err != nil {
		t.Fatal("the plugin the command points at", err)
	}
	h.d.Stop(task.ID)
	calls := h.rex.snapshot()
	n := len(calls)
	if strings.Join(calls[n-2].args, " ") != "send-key -s neopoke-agent -b "+agent1+" escape" || strings.Join(calls[n-1].args, " ") != "send-key -s neopoke-agent -b "+agent1+" escape" {
		t.Fatalf("interrupt = %v %v", calls[n-2].args, calls[n-1].args)
	}
}

func TestMissingAgentFailsFast(t *testing.T) {
	h := setupDurable(t, "finished", []string{"zsh: command not found: codex"}, nil)
	task, _ := h.store.Create("!r", "g", "", CreateOptions{Kind: Durable, Agent: AgentCodex})
	h.d.Pump()
	waitFor(func() bool { return h.store.Get(task.ID).Status == Failed })
	if e := Str(h.store.Get(task.ID).Error); e != "could not start Codex: codex is not installed on ec2" {
		t.Fatal(e)
	}
	if missingCommand("bash: codex: command not found") != "codex" || missingCommand("❯ ") != "" {
		t.Fatal("bash")
	}
}

func TestCodexTranscriptTitleAndLimits(t *testing.T) {
	raw, err := os.ReadFile("testdata/codex-rollout.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	a := AgentByID(AgentCodex)
	out := a.Transcript(string(raw))
	if out[0].Role != "user" || out[0].Text != "Run `echo hi` in the shell, then reply with just the word pong." {
		t.Fatalf("first = %+v (environment context is skipped)", out[0])
	}
	if out[1].Kind != "thinking" || out[1].Text != "Checking the shell first." || out[1].Model != "gpt-5.6-luna" {
		t.Fatalf("thinking = %+v", out[1])
	}
	if out[2].Kind != "tool" || !strings.HasPrefix(out[2].Text, "exec const r = await tools.exec_command") {
		t.Fatalf("tool = %+v", out[2])
	}
	if out[3].Kind != "result" || out[3].Role != "user" || !strings.HasPrefix(out[3].Text, "Script completed") {
		t.Fatalf("result = %+v", out[3])
	}
	reply, compact := out[len(out)-2], out[len(out)-1]
	if reply.Role != "assistant" || reply.Kind != "text" || reply.Text != "pong" || reply.Model != "gpt-5.6-luna" || *reply.TS != "2026-10-28T01:42:54.395Z" {
		t.Fatalf("reply = %+v", reply)
	}
	if compact.Kind != "compact" || compact.Text != "Summary of the earlier work." {
		t.Fatalf("compact = %+v", compact)
	}

	l := a.Limits(string(raw))
	if l == nil || l.Windows["primary"].UsedPercentage != 1 || l.Windows["primary"].Minutes != 43200 || l.Windows["primary"].ResetsAt != 1795743608 {
		t.Fatalf("limits = %+v", l)
	}
	if _, ok := l.Windows["secondary"]; ok {
		t.Fatal("a null window is left out")
	}

	path := "/Users/h/.codex/sessions/2026/10/27/rollout-x.jsonl"
	var asked string
	read := func(p string) (string, error) {
		asked = p
		return `{"id":"other","thread_name":"Not this one"}
{"id":"01a1802c-4c8b-72e2-b442-a8a02abd4e2d","thread_name":"Run echo"}
{"id":"01a1802c-4c8b-72e2-b442-a8a02abd4e2d","thread_name":"Run echo hi"}`, nil
	}
	if got := a.Title(string(raw), path, read); got != "Run echo hi" || asked != "/Users/h/.codex/session_index.jsonl" {
		t.Fatal(got, asked)
	}
}

func TestOpenCodeTranscriptFromThePlugin(t *testing.T) {
	raw := `{"ts":"2026-10-28T01:45:00Z","role":"user","kind":"text","text":"Run echo hi"}
{"ts":"2026-10-28T01:45:01Z","kind":"title","text":"Shell command request"}
{"ts":"2026-10-28T01:45:02Z","role":"assistant","kind":"thinking","text":"Simple task.","model":"opencode-go/glm-5.3-flash"}
{"ts":"2026-10-28T01:45:03Z","role":"assistant","kind":"tool","text":"shell {\"command\":\"echo hi\"}","model":"opencode-go/glm-5.3-flash"}
{"ts":"2026-10-28T01:45:04Z","role":"user","kind":"result","text":"hi\n"}
{"ts":"2026-10-28T01:45:05Z","role":"assistant","kind":"text","text":"   ","model":"opencode-go/glm-5.3-flash"}
{"ts":"2026-10-28T01:45:06Z","role":"assistant","kind":"text","text":"pong","model":"opencode-go/glm-5.3-flash"}
{"ts":"2026-10-28T01:46:00Z","kind":"title","text":"Echo and pong"}
not json`
	a := AgentByID(AgentOpenCode)
	out := a.Transcript(raw)
	if len(out) != 5 || out[0].Text != "Run echo hi" || *out[0].TS != "2026-10-28T01:45:00Z" || out[2].Text != `shell {"command":"echo hi"}` || out[4].Text != "pong" || out[4].Model != "opencode-go/glm-5.3-flash" {
		t.Fatalf("%+v", out)
	}
	if a.Title(raw, "", nil) != "Echo and pong" {
		t.Fatal("title")
	}
}

func TestClaudeStatusLimits(t *testing.T) {
	l := ClaudeStatusLimits([]byte(`{"rate_limits":{"five_hour":{"used_percentage":40,"resets_at":1},"seven_day":{"used_percentage":"bad"}}}`))
	if l == nil || l.Windows["five_hour"] != (usage.Window{UsedPercentage: 40, ResetsAt: 1, Minutes: 300}) || len(l.Windows) != 1 {
		t.Fatalf("%+v", l)
	}
	if ClaudeStatusLimits([]byte(`{"rate_limits":{}}`)) != nil || ClaudeStatusLimits([]byte(`not json`)) != nil {
		t.Fatal("nothing to report")
	}

	// Milliseconds normalized to seconds, RFC3339 string parsed to epoch seconds.
	l = ClaudeStatusLimits([]byte(`{"rate_limits":{"five_hour":{"used_percentage":55,"resets_at":1795743608000},"seven_day":{"used_percentage":22,"resets_at":"2026-11-25T05:00:00Z"}}}`))
	if l == nil || len(l.Windows) != 2 {
		t.Fatalf("expected 2 windows, got %+v", l)
	}
	if w := l.Windows["five_hour"]; w.UsedPercentage != 55 || w.ResetsAt != 1795743608 || w.Minutes != 300 {
		t.Fatalf("five_hour ms normalization: %+v", w)
	}
	if w := l.Windows["seven_day"]; w.UsedPercentage != 22 || w.ResetsAt != 1795582800 || w.Minutes != 10080 {
		t.Fatalf("seven_day rfc3339: %+v", w)
	}

	// Null and missing resets_at default to 0 instead of dropping the window.
	l = ClaudeStatusLimits([]byte(`{"rate_limits":{"five_hour":{"used_percentage":15,"resets_at":null},"seven_day":{"used_percentage":8}}}`))
	if l == nil || len(l.Windows) != 2 {
		t.Fatalf("expected null/missing resets_at to keep windows, got %+v", l)
	}
	if l.Windows["five_hour"].ResetsAt != 0 || l.Windows["seven_day"].ResetsAt != 0 {
		t.Fatalf("expected 0 resets_at, got %+v", l.Windows)
	}

	// Partial window (only seven_day present).
	l = ClaudeStatusLimits([]byte(`{"rate_limits":{"seven_day":{"used_percentage":90,"resets_at":1795743608}}}`))
	if l == nil || len(l.Windows) != 1 || l.Windows["seven_day"].UsedPercentage != 90 {
		t.Fatalf("partial window: %+v", l)
	}
}

func TestUsageReportedFromCodexTranscript(t *testing.T) {
	raw, _ := os.ReadFile("testdata/codex-rollout.jsonl")
	var got string
	h := setupDurable(t, "finished", []string{codexReady}, func(o *DurableOptions) {
		o.ReadFile = func(string) ReadFile { return func(string) (string, error) { return string(raw), nil } }
		o.OnUsage = func(agent string, l *usage.Limits) { got = agent }
	})
	task := startAgent(t, h, AgentCodex, "")
	h.d.Hook(task.ID, Str(task.HookToken), HookBody{HookEventName: "SessionStart", SessionID: "s", TranscriptPath: "/home/ubuntu/.codex/sessions/x.jsonl"})
	entries, err := h.d.Transcript(task.ID, 0)
	if err != nil || len(entries) == 0 || got != AgentCodex {
		t.Fatal(err, len(entries), got)
	}
}

func TestLoginCommandPerHost(t *testing.T) {
	for host, want := range map[string]string{
		"ec2": `ssh -t neopoke 'bash -lc "claude /login"'`, "mac": "claude /login",
	} {
		if got, err := LoginCommand(host); err != nil || got != want {
			t.Errorf("%s: %q %v", host, got, err)
		}
	}
	if _, err := LoginCommand("moon"); err == nil {
		t.Error("unknown host accepted")
	}
}
