package tasks

import (
	"fmt"
	"strings"
	"time"
)

// AttachWindow is the command that opens a window of the agents' Rex session on host in
// the Rex app on Hanz's Mac.
func AttachWindow(host, window string) string {
	return AttachCommand(&Task{Kind: Durable, Host: &host, Window: &window})
}

// OpenLogin opens a window on host running Claude Code at its login, for Hanz to attach
// to and finish himself: the sign-in needs his browser and a pasted code. It returns the
// attach command.
func (d *DurableTasks) OpenLogin(host string) (string, error) {
	if host == "" {
		host = HostEC2
	}
	if _, ok := RexHostLabels[host]; !ok && host != HostMac {
		return "", fmt.Errorf("unknown host %q", host)
	}
	rx := d.rex(host)
	if err := rx.EnsureSession(); err != nil {
		return "", err
	}
	w, err := rx.NewWindow("claude-login")
	if err != nil {
		return "", err
	}
	blocks, err := rx.Blocks(w)
	if err != nil || len(blocks) == 0 {
		return "", fmt.Errorf("the login window has no pane: %v", err)
	}
	b := blocks[0]
	if err := d.run(rx, b, "cd ~ && claude"); err != nil {
		return "", err
	}
	// A signed-out Claude Code opens on its login picker; a half signed-in one opens at
	// the prompt, where /login starts it.
	for i := 0; i < 20; i++ {
		time.Sleep(time.Second)
		screen, _ := rx.Capture(b, 0)
		switch ScreenState(screen) {
		case ScreenTrust:
			rx.Keys(b, "enter")
		case ScreenReady:
			d.run(rx, b, "/login")
			return AttachWindow(host, w), nil
		}
		if loginPicker(screen) {
			break
		}
	}
	return AttachWindow(host, w), nil
}

func loginPicker(screen string) bool {
	for _, s := range []string{"Select login method", "Claude account with subscription", "Paste code here", "Browser didn't open"} {
		if strings.Contains(strings.ToLower(screen), strings.ToLower(s)) {
			return true
		}
	}
	return false
}
