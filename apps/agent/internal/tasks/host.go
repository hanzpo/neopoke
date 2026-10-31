// The hosts durable tasks run on. On EC2 the daemon (user neo) drives the `ubuntu`
// user's Rex server, and the cloud host is the `cloud` user's on the same box, both
// through one sudoers rule; on the Mac it goes over SSH through
// Tailscale. Everything else (Claude, the shell, a dev server) runs inside Rex's blocks.

package tasks

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"
)

// Hosts a durable task can run on.
const (
	HostEC2   = "ec2"
	HostMac   = "mac"
	HostCloud = "cloud"
)

// Hosts are every host, in the order the board lists them.
var Hosts = []string{HostEC2, HostCloud, HostMac}

// IsHost is whether name is one of Hosts.
func IsHost(name string) bool { return slices.Contains(Hosts, name) }

// HostConfig is how the daemon reaches one host.
type HostConfig struct {
	// Name is the host's name in errors.
	Name string
	// Prefix is how to run a command on the host: argv prefix before "rex ...".
	Prefix []string
	// Rex is the rex binary on the host (rex.go).
	Rex string
	// RexServer is the Rex server's socket, for a host whose server is not the default one.
	RexServer string
	// WorkRoot is the default working directory for new tasks (must be trusted by Claude Code).
	WorkRoot string
	// HookURL is the base URL the host's hooks use to reach the daemon. HookURLFunc,
	// when set, wins (EC2's URL depends on the port the API ends up listening on).
	HookURL     string
	HookURLFunc func() string
	// Repo is a neopoke checkout on the host, for the Claude status-line script.
	Repo string
	// Cat reads transcripts: EC2's sudoers rule allows /usr/bin/cat, and macOS keeps it in /bin.
	Cat string
}

// HookBase is the hooks' base URL.
func (c HostConfig) HookBase() string {
	if c.HookURLFunc != nil {
		return c.HookURLFunc()
	}
	return c.HookURL
}

// ReadFile reads a file on the host as the durable-task user (Claude's transcript lives in its home).
type ReadFile func(path string) (string, error)

var shqSafe = regexp.MustCompile(`^[\w@%+=:,./-]+$`)

// Shq POSIX single-quotes a word for a remote shell.
func Shq(s string) string {
	if shqSafe.MatchString(s) {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// HostRun runs a program on the host as the durable-task user (sudo on EC2, SSH to
// the Mac). timeout 0 means 15s.
func HostRun(cfg HostConfig, bin string, args []string, input []byte, timeout time.Duration) (string, error) {
	if timeout == 0 {
		timeout = 15 * time.Second
	}
	// SSH joins argv into one remote command line, so quote it ourselves.
	remote := len(cfg.Prefix) > 0 && cfg.Prefix[0] == "ssh"
	argv := append([]string{}, cfg.Prefix...)
	if remote {
		words := make([]string, 0, len(args)+1)
		for _, w := range append([]string{bin}, args...) {
			words = append(words, Shq(w))
		}
		argv = append(argv, strings.Join(words, " "))
	} else {
		argv = append(argv, bin)
		argv = append(argv, args...)
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = 2 * time.Second
	var out, stderr bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &stderr
	// A command that exits before reading its input (cat on a missing file) closes the
	// pipe; exec ignores that EPIPE.
	cmd.Stdin = bytes.NewReader(input)
	err := cmd.Run()
	if err == nil {
		return out.String(), nil
	}
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) {
		return "", err
	}
	first := ""
	if len(args) > 0 {
		first = args[0]
	}
	msg := strings.TrimSpace(stderr.String())
	if msg == "" {
		code := "null" // killed by a signal, as node reports it
		if c := exitErr.ExitCode(); c >= 0 {
			code = fmt.Sprint(c)
		}
		msg = "exit " + code
	}
	return "", fmt.Errorf("%s %s on %s: %s", bin[strings.LastIndex(bin, "/")+1:], first, cfg.Name, msg)
}

// HostConfigs are the host settings from the environment (os.LookupEnv in the
// daemon), with defaults for Hanz's two machines.
func HostConfigs(lookup func(string) (string, bool), apiPort func() int) map[string]HostConfig {
	env := func(k, def string) string {
		if v, ok := lookup(k); ok {
			return v
		}
		return def
	}
	words := func(k, def string) []string { return strings.Fields(env(k, def)) }
	hookURL := func() string { return fmt.Sprintf("http://127.0.0.1:%d", apiPort()) }
	return map[string]HostConfig{
		HostEC2: {
			Name:   HostEC2,
			Prefix: words("NEOPOKE_DURABLE_EC2_PREFIX", "sudo -n -u ubuntu -H"),
			Rex:    env("NEOPOKE_DURABLE_EC2_REX", "/usr/bin/rex"),
			// neopoke-rex.service's server (deploy/systemd).
			RexServer:   env("NEOPOKE_DURABLE_EC2_REX_SERVER", "/run/neopoke-rex/server.sock"),
			WorkRoot:    env("NEOPOKE_DURABLE_EC2_ROOT", "/home/ubuntu/projects"),
			Repo:        env("NEOPOKE_REPO", "/opt/neopoke"),
			Cat:         "/usr/bin/cat",
			HookURLFunc: hookURL,
		},
		// The cloud agents' own user and Rex server on the EC2 box
		// (neopoke-rex-cloud.service), apart from neopoke's own work.
		HostCloud: {
			Name:        HostCloud,
			Prefix:      words("NEOPOKE_DURABLE_CLOUD_PREFIX", "sudo -n -u cloud -H"),
			Rex:         env("NEOPOKE_DURABLE_EC2_REX", "/usr/bin/rex"),
			RexServer:   env("NEOPOKE_DURABLE_CLOUD_REX_SERVER", "/run/neopoke-rex-cloud/server.sock"),
			WorkRoot:    env("NEOPOKE_DURABLE_CLOUD_ROOT", "/home/cloud/projects"),
			Repo:        env("NEOPOKE_REPO", "/opt/neopoke"),
			Cat:         "/usr/bin/cat",
			HookURLFunc: hookURL,
		},
		HostMac: {
			Name: HostMac,
			// accept-new: trust the Mac's host key on first contact (over the tailnet), pin it after.
			Prefix: []string{
				"ssh",
				"-o",
				"BatchMode=yes",
				"-o",
				"ConnectTimeout=8",
				"-o",
				"StrictHostKeyChecking=accept-new",
				// The box resolves names through AWS, not MagicDNS, so the Mac's tailnet IP.
				env("NEOPOKE_DURABLE_MAC_SSH", "hanzp@100.127.41.61"),
			},
			WorkRoot: env("NEOPOKE_DURABLE_MAC_ROOT", "~/projects"),
			Repo:     env("NEOPOKE_DURABLE_MAC_REPO", "~/projects/neopoke"),
			Cat:      "/bin/cat",
			// The Mac reaches the daemon over the tailnet (tailscale serve, phase 3).
			HookURL: env("NEOPOKE_TAILNET_URL", "https://neopoke.taila023d5.ts.net"),
			// The CLI the Rex app ships, which follows its updates.
			Rex: env("NEOPOKE_DURABLE_MAC_REX", "/Users/hanzp/Library/Application Support/com.superlogical.rex/RexServer/Versions/Current/Rex Server.app/Contents/MacOS/rex"),
		},
	}
}
