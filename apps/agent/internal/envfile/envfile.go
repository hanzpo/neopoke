// Package envfile loads KEY=value lines from ~/.neopoke/.env.
package envfile

import (
	"os"
	"path/filepath"
	"strings"
)

// Home is the state dir: $NEOPOKE_HOME, else ~/.neopoke.
func Home() string {
	if h := os.Getenv("NEOPOKE_HOME"); h != "" {
		return h
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".neopoke")
}

// Load sets each KEY=value from path into the environment; variables already set
// win. Returns the keys it set. path "" means Home()/.env.
func Load(path string) []string {
	if path == "" {
		path = filepath.Join(Home(), ".env")
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var loaded []string
	for _, raw := range strings.Split(string(b), "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		eq := strings.Index(line, "=")
		if eq <= 0 {
			continue
		}
		key := strings.TrimSpace(line[:eq])
		if rest, ok := strings.CutPrefix(key, "export"); ok && len(rest) > 0 && (rest[0] == ' ' || rest[0] == '\t') {
			key = strings.TrimLeft(rest, " \t")
		}
		val := strings.TrimSpace(line[eq+1:])
		if len(val) >= 2 && ((val[0] == '"' && val[len(val)-1] == '"') || (val[0] == '\'' && val[len(val)-1] == '\'')) {
			val = val[1 : len(val)-1]
		}
		if _, set := os.LookupEnv(key); !set {
			os.Setenv(key, val)
			loaded = append(loaded, key)
		}
	}
	return loaded
}
