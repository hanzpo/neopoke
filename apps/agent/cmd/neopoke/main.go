// Command neopoke is the daemon, the text shim, the recipes and the docker
// placeholder in one binary:
//
//	neopoke daemon                   the Matrix <-> pi bridge (neopoke.service)
//	neopoke textshim                 OpenAI-compatible text helper (neopoke-textshim.service)
//	neopoke recipe <name> [args...]  a scheduled recipe: d2l-deadlines, proactive, swejobs, cycle, memory-consolidate
//	neopoke google-consent [flags]   the Google OAuth consent flow (run on the laptop)
//	neopoke placeholder [--check]    the docker image's health server
package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"

	"github.com/hanzpo/neopoke/apps/agent/internal/daemon"
	"github.com/hanzpo/neopoke/apps/agent/internal/envfile"
	"github.com/hanzpo/neopoke/apps/agent/internal/google"
	"github.com/hanzpo/neopoke/apps/agent/internal/matrix"
	"github.com/hanzpo/neopoke/apps/agent/internal/recipes"
	"github.com/hanzpo/neopoke/apps/agent/internal/textshim"
)

// sha is set at build time (-ldflags "-X main.sha=...").
var sha = "dev"

const usage = "usage: neopoke daemon | textshim | recipe <d2l-deadlines|proactive|swejobs|cycle|memory-consolidate> [args] | google-consent [--no-install] | placeholder [--check]"

func main() {
	log.SetFlags(log.LstdFlags)
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(2)
	}
	cmd, args := os.Args[1], os.Args[2:]
	var err error
	switch cmd {
	case "daemon":
		err = runDaemon()
	case "textshim":
		envfile.Load("")
		err = textshim.Run()
	case "recipe":
		if len(args) == 0 {
			fmt.Fprintln(os.Stderr, usage)
			os.Exit(2)
		}
		err = runRecipe(args[0], args[1:])
	case "google-consent":
		err = google.RunConsent(context.Background(), google.ConsentOptions{NoInstall: hasFlag(args, "--no-install")})
	case "placeholder":
		err = placeholder(args)
	case "version":
		fmt.Println(sha)
	default:
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(2)
	}
	if err != nil {
		var reported *recipes.ReportedError
		if !errors.As(err, &reported) {
			if cmd == "recipe" {
				fmt.Fprintln(os.Stderr, err)
			} else {
				log.Printf("[neopoke] fatal: %v", err)
			}
		}
		os.Exit(1)
	}
}

func hasFlag(args []string, flag string) bool {
	for _, a := range args {
		if a == flag {
			return true
		}
	}
	return false
}

func runRecipe(name string, args []string) error {
	switch name {
	case "d2l-deadlines":
		return recipes.RunD2L(args)
	case "proactive":
		return recipes.RunProactive(args)
	case "swejobs":
		return recipes.RunSwejobs(args)
	case "cycle":
		return recipes.RunCycle(args)
	case "memory-consolidate":
		return recipes.RunMemoryConsolidate(args)
	}
	return fmt.Errorf("unknown recipe %q", name)
}

func runDaemon() error {
	log.SetPrefix("")
	envfile.Load("")
	cfg, err := matrix.LoadConfig()
	if err != nil {
		return err
	}
	d, err := daemon.New(cfg)
	if err != nil {
		return err
	}
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	stopped := make(chan struct{})
	go func() {
		<-sig
		d.Shutdown()
		close(stopped)
	}()
	log.Printf("[neopoke] daemon %s starting", sha)
	if err := d.Run(); err != nil {
		return err
	}
	// Run returns once Shutdown has stopped the sync loop; let Shutdown finish (workers
	// closed, database closed) before the process exits.
	<-stopped
	return nil
}
