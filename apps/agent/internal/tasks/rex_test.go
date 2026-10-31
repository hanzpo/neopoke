package tasks

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func TestRexCaptureIsTheScreenNotTheScrollback(t *testing.T) {
	// The trust question is only in the scrollback: the screen is the last rows, so it is
	// never answered again.
	h := setupDurable(t, "finished", []string{"Yes, I trust this folder\n" + readyScreen + "\n"}, nil)
	h.rex.rows = 2
	task := h.startDurable(t, "g", "", "")
	if len(h.rex.find("send-key -s neopoke-agent -b "+agent1+" down")) != 0 {
		t.Fatal("scrollback read as the screen")
	}
	h.rex.mu.Lock()
	h.rex.screens = []string{"a\nb\nc\nd\ne\n"}
	h.rex.mu.Unlock()
	if s, _ := h.d.Capture(task.ID, 0, 2); s != "b\nc\nd\ne\n" {
		t.Fatalf("capture keeps the asked-for history plus the screen: %q", s)
	}
	if len(h.rex.find("capture -s neopoke-agent -b "+agent1+" --unwrap")) == 0 {
		t.Fatal("wrapped lines are joined")
	}
}

func TestRexSessionIsMadeOnceUnderRaces(t *testing.T) {
	rex := newFakeRex(nil)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = NewRex(rex.run).EnsureSession()
		}()
	}
	wg.Wait()
	if n := len(rex.find("new neopoke-agent")); n != 1 {
		t.Fatalf("made %d sessions", n)
	}
}

func TestHostRexRunsTheCLIAndAStoppedServerIsTransient(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "rex")
	os.WriteFile(bin, []byte("#!/bin/sh\nif [ -n \"$FAKE_REX_DOWN\" ]; then\n"+
		"echo 'Error: rex server is not running' >&2\n"+
		"echo 'connecting to Rex server unix:///x.sock: dial unix /x.sock: connect: no such file or directory' >&2\nexit 4\nfi\n"+
		"echo \"$@\"\n"), 0o755)
	out, err := HostRex(HostConfig{Rex: bin}, 0).run([]string{"session", "inspect", Session, "--json"}, "")
	if err != nil || out != "session inspect neopoke-agent --json --autostart=false\n" {
		t.Fatalf("never starts a server of its own: %q %v", out, err)
	}
	out, err = HostRex(HostConfig{Rex: bin, RexServer: "/run/neopoke-rex/server.sock"}, 0).run([]string{"window", "ls"}, "")
	if err != nil || out != "window ls --autostart=false -S /run/neopoke-rex/server.sock\n" {
		t.Fatalf("a host's own server: %q %v", out, err)
	}
	t.Setenv("FAKE_REX_DOWN", "1")
	err = HostRex(HostConfig{Name: "ec2", Rex: bin}, 0).EnsureSession()
	if err == nil || err.Error() != "rex new on ec2: the Rex server is not running" || PermanentHostError(err.Error()) || !TransientHostError(err.Error()) {
		t.Fatalf("a Rex that is not running is like a Mac asleep: %v", err)
	}
}
