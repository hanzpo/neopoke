package tasks

import (
	"fmt"
	"os"
)

// AttachWindow is the command that opens a window of the agents' Rex session on host in
// the Rex app on Hanz's Mac.
func AttachWindow(host, window string) string {
	return AttachCommand(&Task{Kind: Durable, Host: &host, Window: &window})
}

// LoginCommand is what Hanz pastes into a terminal on his Mac to sign Claude Code in
// again as the user host's agents run as. The sign-in needs his browser and a pasted
// code, so he drives it himself.
func LoginCommand(host string) (string, error) {
	switch host {
	case "", HostEC2:
		if os.Getenv("NEOPOKE_CHAT") == "local" {
			return "sudo -iu ubuntu claude /login", nil
		}
		return `ssh -t neopoke 'bash -lc "claude /login"'`, nil
	case HostMac:
		return "claude /login", nil
	}
	return "", fmt.Errorf("unknown host %q", host)
}

// OpenLogin is the command that signs Claude Code in on host.
func (d *DurableTasks) OpenLogin(host string) (string, error) { return LoginCommand(host) }
