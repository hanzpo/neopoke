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
