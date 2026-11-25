package pirpc

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

func fake(t *testing.T, o Options) (*Pi, string) {
	bin, _ := filepath.Abs("testdata/fakepi.py")
	argsFile := filepath.Join(t.TempDir(), "args.json")
	o.Bin = bin
	o.Cwd = t.TempDir()
	if o.Env == nil {
		o.Env = map[string]string{}
	}
	o.Env["FAKEPI_ARGS"] = argsFile
	p, err := Start(o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	return p, argsFile
}

func TestPromptReplyAndEntries(t *testing.T) {
	var mu sync.Mutex
	var entries []Entry
	var tools, deltas []string
	p, argsFile := fake(t, Options{
		SessionName: "s", SystemPromptFile: "/p.md", ContextText: "ctx", Extensions: []string{"/x.ts"}, Args: []string{"--no-builtin-tools"},
		OnEntry: func(e Entry) { mu.Lock(); entries = append(entries, e); mu.Unlock() },
		OnTool:  func(n string) { tools = append(tools, n) },
		OnDelta: func(d string) { deltas = append(deltas, d) },
	})
	reply, err := p.Prompt("hi", 5*time.Second, []Image{{Type: "image", Data: "AA==", MimeType: "image/png"}})
	if err != nil || reply != "echo: hi +1 images" {
		t.Fatal(reply, err)
	}
	var args []string
	b, _ := os.ReadFile(argsFile)
	json.Unmarshal(b, &args)
	want := []string{"--mode", "rpc", "--name", "s", "--append-system-prompt", "/p.md", "--append-system-prompt", "ctx", "-e", "/x.ts", "--no-builtin-tools"}
	if !reflect.DeepEqual(args, want) {
		t.Fatal(args)
	}
	mu.Lock()
	defer mu.Unlock()
	got := []string{}
	for _, e := range entries {
		got = append(got, e.Role+"/"+e.Kind+"/"+e.Text)
	}
	if strings.Join(got, "|") != `assistant/thinking/hmm|assistant/tool/bash {"cmd":"ls","a":"<b>&"}|user/result/a.txt[image]|assistant/text/echo: hi +1 images` {
		t.Fatal(got)
	}
	if !reflect.DeepEqual(tools, []string{"bash"}) || !reflect.DeepEqual(deltas, []string{"echo"}) {
		t.Fatal(tools, deltas)
	}
}

func TestSerializedAndPlaceholders(t *testing.T) {
	p, _ := fake(t, Options{})
	var wg sync.WaitGroup
	replies := make([]string, 3)
	for i, m := range []string{"a", "b", "silent"} {
		wg.Add(1)
		go func(i int, m string) { defer wg.Done(); replies[i], _ = p.Prompt(m, 5*time.Second, nil) }(i, m)
		time.Sleep(20 * time.Millisecond)
	}
	wg.Wait()
	if !reflect.DeepEqual(replies, []string{"echo: a", "echo: b", "(no response)"}) {
		t.Fatal(replies)
	}
}

func TestModelErrorFailsTheTurn(t *testing.T) {
	p, _ := fake(t, Options{})
	if _, err := p.Prompt("badkey", 5*time.Second, nil); err == nil || err.Error() != "model call failed (401): This API key has expired." {
		t.Fatal(err)
	}
	if r, err := p.Prompt("flaky", 5*time.Second, nil); err != nil || r != "echo: flaky" {
		t.Fatal(r, err)
	}
}

func TestAbortTimeoutAndExit(t *testing.T) {
	p, _ := fake(t, Options{})
	done := make(chan string)
	go func() { r, _ := p.Prompt("hang", 5*time.Second, nil); done <- r }()
	for !p.Busy() {
		time.Sleep(5 * time.Millisecond)
	}
	if !p.Abort() {
		t.Fatal("abort refused")
	}
	if r := <-done; r != "(stopped)" {
		t.Fatal(r)
	}
	if _, err := p.Prompt("hang", 50*time.Millisecond, nil); err == nil || err.Error() != "pi prompt timed out" {
		t.Fatal(err)
	}
	if _, err := p.Prompt("die", 5*time.Second, nil); err == nil || err.Error() != "pi exited with code 3" {
		t.Fatal(err)
	}
	<-p.Exited()
	if _, err := p.Prompt("x", time.Second, nil); err != ErrClosed {
		t.Fatal(err)
	}
	if p.Steer("x", nil) || p.Abort() {
		t.Fatal("steer/abort on closed")
	}
}

func collect() (func(string), func() []string) {
	var mu sync.Mutex
	var got []string
	return func(s string) { mu.Lock(); got = append(got, s); mu.Unlock() },
		func() []string { mu.Lock(); defer mu.Unlock(); return append([]string(nil), got...) }
}

func TestSteerJoinsTheRunningTurn(t *testing.T) {
	p, _ := fake(t, Options{})
	onReply, got := collect()
	turn, err := p.Start("wait", 5*time.Second, nil, onReply)
	if err != nil {
		t.Fatal(err)
	}
	for !p.Busy() {
		time.Sleep(5 * time.Millisecond)
	}
	if !turn.Steer("for 4 ppl", nil) {
		t.Fatal("steer refused")
	}
	last, err := turn.Wait()
	if err != nil || last != "echo: wait + for 4 ppl" {
		t.Fatal(last, err)
	}
	// One answer for both messages; the narration beside the tool call is not one.
	if r := got(); !reflect.DeepEqual(r, []string{"echo: wait + for 4 ppl"}) {
		t.Fatal(r)
	}
	if turn.Steer("late", nil) {
		t.Fatal("steered a finished turn")
	}
}

func TestSteerThatMissesTheRunIsStillAnswered(t *testing.T) {
	p, _ := fake(t, Options{})
	onReply, got := collect()
	turn, _ := p.Start("racy", 5*time.Second, nil, onReply)
	for len(got()) == 0 {
		time.Sleep(5 * time.Millisecond)
	}
	// pi has answered and is about to go idle; this steer reaches it after the run.
	if !turn.Steer("one more thing", nil) {
		t.Fatal("steer refused")
	}
	if _, err := turn.Wait(); err != nil {
		t.Fatal(err)
	}
	if r := got(); !reflect.DeepEqual(r, []string{"echo: racy", "echo: one more thing"}) {
		t.Fatal(r)
	}
	if p.Busy() {
		t.Fatal("still busy")
	}
}

func TestSteerOnlyReachesItsOwnTurn(t *testing.T) {
	p, _ := fake(t, Options{})
	first, _ := p.Start("wait", 5*time.Second, nil, nil)
	second, _ := p.Start("b", 5*time.Second, nil, nil)
	for !p.Busy() {
		time.Sleep(5 * time.Millisecond)
	}
	if second.Steer("x", nil) {
		t.Fatal("steered a queued turn")
	}
	first.Steer("go", nil)
	if r, _ := second.Wait(); r != "echo: b" {
		t.Fatal(r)
	}
}

func TestTimedOutTurnsAnswerIsNotTheNextOnes(t *testing.T) {
	p, _ := fake(t, Options{})
	if _, err := p.Prompt("slow", 50*time.Millisecond, nil); err == nil || err.Error() != "pi prompt timed out" {
		t.Fatal(err)
	}
	if r, err := p.Prompt("next", 5*time.Second, nil); err != nil || r != "echo: next" {
		t.Fatalf("next turn got %q, %v", r, err)
	}
}

func TestAbortDoesNotLeakIntoTheNextTurn(t *testing.T) {
	p, _ := fake(t, Options{StopWait: 50 * time.Millisecond})
	done := make(chan error)
	go func() { _, err := p.Prompt("deaf", 100*time.Millisecond, nil); done <- err }()
	for !p.Busy() {
		time.Sleep(5 * time.Millisecond)
	}
	p.Abort()
	if err := <-done; err == nil {
		t.Fatal("a deaf turn should time out")
	}
	if _, err := p.Prompt("badkey", 5*time.Second, nil); err == nil {
		t.Fatal("an earlier abort hid the next turn's model error")
	}
}

func TestStaleStopTimerDoesNotClearSecondAbort(t *testing.T) {
	p, _ := fake(t, Options{StopWait: 120 * time.Millisecond})
	// First turn times out and settles immediately via abort -> cancels its stopTimer.
	if _, err := p.Prompt("hang", 30*time.Millisecond, nil); err == nil {
		t.Fatal("expected timeout")
	}
	// Second turn is deaf and times out right after: must remain in piDrainingAbort for its own StopWait.
	if _, err := p.Prompt("deaf", 30*time.Millisecond, nil); err == nil {
		t.Fatal("expected second timeout")
	}
	// Fire a stale generation manually against p.onStopTimeout; it must not clear the active drain.
	p.mu.Lock()
	staleGen := p.stopGen - 1
	p.mu.Unlock()
	p.onStopTimeout(staleGen)
	p.mu.Lock()
	st := p.state
	p.mu.Unlock()
	if st != piDrainingAbort {
		t.Fatalf("stale timer cleared active drain: state=%v", st)
	}
}
