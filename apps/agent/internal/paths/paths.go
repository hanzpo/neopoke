// Package paths finds files that live in the repo checkout rather than in the
// binary: prompts, the pi extensions, models.yaml.
package paths

import (
	"os"
	"path/filepath"
	"sync"
)

var (
	once sync.Once
	root string
)

// Repo is the checkout root: $NEOPOKE_REPO when set, else the first directory
// above the working directory or the executable that has packages/router/models.yaml,
// else /opt/neopoke.
func Repo() string {
	once.Do(func() {
		if r := os.Getenv("NEOPOKE_REPO"); r != "" {
			root = r
			return
		}
		var starts []string
		if wd, err := os.Getwd(); err == nil {
			starts = append(starts, wd)
		}
		if exe, err := os.Executable(); err == nil {
			starts = append(starts, filepath.Dir(exe))
		}
		for _, s := range starts {
			for dir := s; ; dir = filepath.Dir(dir) {
				if _, err := os.Stat(filepath.Join(dir, "packages", "router", "models.yaml")); err == nil {
					root = dir
					return
				}
				if filepath.Dir(dir) == dir {
					break
				}
			}
		}
		root = "/opt/neopoke"
	})
	return root
}

// Agent is apps/agent in the checkout.
func Agent() string { return filepath.Join(Repo(), "apps", "agent") }

// Join is a path under the repo root.
func Join(elem ...string) string { return filepath.Join(append([]string{Repo()}, elem...)...) }
