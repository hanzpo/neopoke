package tasks

import (
	"github.com/hanzpo/neopoke/apps/agent/internal/jsjson"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hanzpo/neopoke/apps/agent/internal/jev"
)

func TestHostConfigsDefaultsAndEnv(t *testing.T) {
	none := func(string) (string, bool) { return "", false }
	h := HostConfigs(none, func() int { return 7331 })
	ec2, cloud, mac := h[HostEC2], h[HostCloud], h[HostMac]
	if ec2.Name != "ec2" || cloud.Name != "cloud" || mac.Name != "mac" || len(h) != len(Hosts) {
		t.Fatal("names")
	}
	if strings.Join(cloud.Prefix, " ") != "sudo -n -u cloud -H" || cloud.Rex != "/usr/bin/rex" || cloud.RexServer != "/run/neopoke-rex-cloud/server.sock" || cloud.WorkRoot != "/home/cloud/projects" || cloud.HookBase() != "http://127.0.0.1:7331" || cloud.Cat != "/usr/bin/cat" {
		t.Fatalf("cloud = %+v", cloud)
	}
	if strings.Join(ec2.Prefix, " ") != "sudo -n -u ubuntu -H" || ec2.Rex != "/usr/bin/rex" || ec2.RexServer != "/run/neopoke-rex/server.sock" || ec2.WorkRoot != "/home/ubuntu/projects" || ec2.Repo != "/opt/neopoke" {
		t.Fatalf("ec2 = %+v", ec2)
	}
	if ec2.HookBase() != "http://127.0.0.1:7331" {
		t.Fatal(ec2.HookBase())
	}
	if strings.Join(mac.Prefix, " ") != "ssh -o BatchMode=yes -o ConnectTimeout=8 -o StrictHostKeyChecking=accept-new hanzp@100.127.41.61" ||
		!strings.HasSuffix(mac.Rex, "/Rex Server.app/Contents/MacOS/rex") || mac.RexServer != "" || mac.WorkRoot != "~/projects" || mac.Repo != "~/projects/neopoke" || mac.HookBase() != "https://neopoke.taila023d5.ts.net" ||
		ec2.Cat != "/usr/bin/cat" || mac.Cat != "/bin/cat" {
		t.Fatalf("mac = %+v", mac)
	}
	env := map[string]string{
		"NEOPOKE_DURABLE_EC2_PREFIX": "  doas  -u ubuntu ",
		"NEOPOKE_DURABLE_MAC_SSH":    "me@mac",
		"NEOPOKE_TAILNET_URL":        "https://x",
		"NEOPOKE_DURABLE_EC2_ROOT":   "",
	}
	port := 1
	h = HostConfigs(func(k string) (string, bool) { v, ok := env[k]; return v, ok }, func() int { return port })
	if strings.Join(h[HostEC2].Prefix, "|") != "doas|-u|ubuntu" {
		t.Fatalf("prefix = %q", h[HostEC2].Prefix)
	}
	if h[HostEC2].WorkRoot != "" {
		t.Fatal("a set-but-empty variable is used as is (??, not ||)")
	}
	port = 9000
	if h[HostEC2].HookBase() != "http://127.0.0.1:9000" {
		t.Fatal("the port is read when the hook URL is needed")
	}
	if p := h[HostMac].Prefix; p[len(p)-1] != "me@mac" || h[HostMac].HookBase() != "https://x" {
		t.Fatalf("mac = %+v", h[HostMac])
	}
}

func TestShq(t *testing.T) {
	for in, want := range map[string]string{
		"/usr/bin/rex":   "/usr/bin/rex",
		"a b":            "'a b'",
		"it's":           `'it'\''s'`,
		"":               "''",
		"#{window_id}":   "'#{window_id}'",
		"neopoke-agent:": "neopoke-agent:",
	} {
		if got := Shq(in); got != want {
			t.Errorf("Shq(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestHostRunLocalAndErrors(t *testing.T) {
	cfg := HostConfig{Name: "ec2"}
	out, err := HostRun(cfg, "/bin/sh", []string{"-c", "cat; echo done"}, []byte("in "), 0)
	if err != nil || out != "in done\n" {
		t.Fatalf("out = %q %v", out, err)
	}
	_, err = HostRun(cfg, "/bin/sh", []string{"-c", "echo nope >&2; exit 2"}, nil, 0)
	if err == nil || err.Error() != "sh -c on ec2: nope" {
		t.Fatalf("err = %v", err)
	}
	_, err = HostRun(cfg, "/bin/sh", []string{"-c", "exit 4"}, nil, 0)
	if err == nil || err.Error() != "sh -c on ec2: exit 4" {
		t.Fatalf("err = %v", err)
	}
	// A command that never reads its input must not break anything.
	if _, err := HostRun(cfg, "/usr/bin/true", nil, make([]byte, 1<<20), 0); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	_, err = HostRun(cfg, "/bin/sleep", []string{"5"}, nil, 50*time.Millisecond)
	if err == nil || err.Error() != "sleep 5 on ec2: exit null" || time.Since(start) > 3*time.Second {
		t.Fatalf("timeout err = %v", err)
	}
	// Over "ssh" the remote command line is quoted as one word: a fake ssh shows it.
	dir := t.TempDir()
	ssh := filepath.Join(dir, "ssh")
	os.WriteFile(ssh, []byte("#!/bin/sh\nfor a in \"$@\"; do echo \"[$a]\"; done\n"), 0o755)
	out, err = HostRun(HostConfig{Prefix: []string{ssh, "host"}}, "/usr/bin/rex", []string{"window", "new", "-s", Session}, nil, 0)
	if err != nil || out != "[host]\n[/usr/bin/rex]\n[window]\n[new]\n[-s]\n[neopoke-agent]\n" {
		t.Fatalf("a prefix not named ssh passes argv through: %q %v", out, err)
	}
}

func TestHostRunRemoteQuoting(t *testing.T) {
	// The prefix is literally "ssh": put a fake ssh first on PATH.
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "ssh"), []byte("#!/bin/sh\nfor a in \"$@\"; do echo \"[$a]\"; done\n[ -z \"$FAKE_SSH_FAIL\" ] || { echo \"$FAKE_SSH_FAIL\" >&2; exit 255; }\n"), 0o755)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	cfg := HostConfig{Name: "mac", Prefix: []string{"ssh", "-o", "BatchMode=yes", "me@mac"}, Rex: "/Applications/Rex Server.app/rex"}
	out, err := HostRex(cfg, 0).run([]string{"window", "new", "-s", Session, "it's"}, "")
	if err != nil || out != "[-o]\n[BatchMode=yes]\n[me@mac]\n['/Applications/Rex Server.app/rex' window new -s neopoke-agent 'it'\\''s' --autostart=false]\n" {
		t.Fatalf("out = %q %v", out, err)
	}
	t.Setenv("FAKE_SSH_FAIL", "me@mac: Permission denied (publickey).")
	err = HostRex(cfg, 0).EnsureSession()
	if err == nil || err.Error() != "rex new on mac: me@mac: Permission denied (publickey)." || !PermanentHostError(err.Error()) {
		t.Fatalf("err = %v", err)
	}
}

func TestJudgeDecisions(t *testing.T) {
	stop := func(choice string, f, n, c float64) jev.Answers {
		return jev.Answers{"state": {Type: "choice", Choice: choice, Probabilities: map[string]float64{"finished": f, "needs_hanz": n, "continuing": c}}}
	}
	cases := []struct {
		a    jev.Answers
		want string
	}{
		{stop("finished", 0.9, 0.05, 0.05), VerdictFinished},
		{stop("finished", 0.55, 0.4, 0.05), VerdictNeedsHanz}, // finished needs confidence
		{stop("needs_hanz", 0.1, 0.8, 0.1), VerdictNeedsHanz},
		{stop("finished", 0.5, 0, 0.5), VerdictContinuing}, // still working wins at 0.5
		{stop("needs_hanz", 0.2, 0.3, 0.5), VerdictContinuing},
		{stop("continuing", 0.6, 0, 0.4), VerdictNeedsHanz},
		{jev.Answers{}, VerdictNeedsHanz},
	}
	for i, c := range cases {
		if got := StopDecision(c.a); got != c.want {
			t.Errorf("case %d: %s, want %s", i, got, c.want)
		}
	}
	if StopDecisionWith(stop("finished", 0.55, 0.4, 0.05), 0.5, 0.5) != VerdictFinished {
		t.Fatal("thresholds")
	}
	kind := func(d float64) jev.Answers {
		return jev.Answers{"kind": {Type: "choice", Probabilities: map[string]float64{"durable": d, "ephemeral": 1 - d}}}
	}
	if KindDecision(kind(0.55)) != Durable || KindDecision(kind(0.54)) != Ephemeral || KindDecision(jev.Answers{}) != Ephemeral {
		t.Fatal("kind decision")
	}
	if KindDecisionWith(kind(0.3), 0.3) != Durable {
		t.Fatal("kind threshold")
	}
	if KindQuestions["kind"].Type != "choice" || StopQuestions["state"].Type != "choice" || StuckQuestions["waiting"].Type != "noul" {
		t.Fatal("question types")
	}
}

func TestPromptAsTitleAndCleanTitleEdges(t *testing.T) {
	for in, want := range map[string]string{
		"  fix   the\tbuild  ":  "Fix the build",
		"":                      "",
		"   ":                   "",
		strings.Repeat("x", 50): "X" + strings.Repeat("x", 49),
		"élan vital.":           "Élan vital",
		"done..":                "Done.",
		" nbsp spaced ":         "Nbsp spaced",
	} {
		if got := PromptAsTitle(in); got != want {
			t.Errorf("PromptAsTitle(%q) = %q, want %q", in, got, want)
		}
	}
	for in, want := range map[string]string{
		"**Debug the router**":      "Debug the router",
		"`title: x`":                "title: x",
		"TITLE:   “Quoted”.":        "Quoted",
		strings.Repeat("y", 90):     strings.Repeat("y", 80),
		"\n\n  second line first\n": "second line first",
		"<tool_call><function=Bash><parameter=command>ls</parameter>": "",
		"I'll fetch the page directly.<tool_call><function=Bash":      "",
	} {
		if got := CleanTitle(in); got != want {
			t.Errorf("CleanTitle(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestGenerateTitleRunsAToollessPi(t *testing.T) {
	bin, _ := filepath.Abs("testdata/faketitle.sh")
	argsFile := filepath.Join(t.TempDir(), "args")
	t.Setenv("FAKE_TITLE_ARGS", argsFile)
	if got := GenerateTitle(bin, "fix the flaky test", "cheap/title", 0); got != "fix the flaky test" {
		t.Fatalf("title = %q", got)
	}
	raw, _ := os.ReadFile(argsFile)
	args := string(raw)
	if !strings.HasPrefix(args, "-p\n--no-tools\n--no-extensions\n--no-session\n--model\ncheap/title\n--system-prompt\nYou write a title") {
		t.Fatalf("args = %q", args)
	}
	if got := GenerateTitle(filepath.Join(t.TempDir(), "missing"), "x", "m", 0); got != "" {
		t.Fatal("a missing pi gives no title")
	}
	t.Setenv("FAKE_TITLE_SLEEP", "5")
	start := time.Now()
	if got := GenerateTitle(bin, "x", "m", 50*time.Millisecond); got != "" || time.Since(start) > 3*time.Second {
		t.Fatalf("timeout: %q after %v", got, time.Since(start))
	}
}

func TestJSNumbers(t *testing.T) {
	for in, want := range map[float64]string{0: "0", 1.5: "1.5", -2: "-2", 1e21: "1e+21", 1.5e-7: "1.5e-7", 123456789012: "123456789012", 0.000001: "0.000001"} {
		if got := jsjson.Number(in); got != want {
			t.Errorf("jsjson.Number(%v) = %q, want %q", in, got, want)
		}
	}
	if got := jsjson.Stringify([]byte(`{"a":1,"b":2,"a":3,"c":"\u0001\"\\"}`)); got != `{"a":3,"b":2,"c":"\u0001\"\\"}` {
		t.Fatalf("stringify = %s", got)
	}
}
