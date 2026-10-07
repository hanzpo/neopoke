// Package models reads the role -> model registry (packages/router/models.yaml).
// Every call site that picks a model asks for a role here instead of hardcoding one.
package models

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/hanzpo/neopoke/apps/agent/internal/envfile"
	"github.com/hanzpo/neopoke/apps/agent/internal/paths"
)

// Roles are the known roles.
var Roles = []string{"gatekeeper", "ephemeral", "extract", "text_shim", "title"}

// Models is the merged registry.
type Models struct {
	Roles     map[string]string
	Fallbacks map[string]string
	Sources   []string
}

var modelRe = regexp.MustCompile(`^[^/]+/.+$`)

// RepoPath is the repo's models.yaml.
func RepoPath() string { return paths.Join("packages", "router", "models.yaml") }

// UserPath is $NEOPOKE_MODELS, else $NEOPOKE_HOME/models.yaml.
func UserPath() string {
	if p := os.Getenv("NEOPOKE_MODELS"); p != "" {
		return p
	}
	return filepath.Join(envfile.Home(), "models.yaml")
}

type raw struct {
	Roles     map[string]any `yaml:"roles"`
	Fallbacks map[string]any `yaml:"fallbacks"`
}

func parse(text, source string) (map[string]string, map[string]string, error) {
	var r raw
	if err := yaml.Unmarshal([]byte(text), &r); err != nil {
		return nil, nil, fmt.Errorf("%s: %w", source, err)
	}
	out := [2]map[string]string{{}, {}}
	for i, sec := range []struct {
		name string
		m    map[string]any
	}{{"roles", r.Roles}, {"fallbacks", r.Fallbacks}} {
		for role, v := range sec.m {
			if !known(role) {
				return nil, nil, fmt.Errorf("%s: unknown role %q (known: %s)", source, role, strings.Join(Roles, ", "))
			}
			s, ok := v.(string)
			if !ok || !modelRe.MatchString(s) {
				return nil, nil, fmt.Errorf("%s: %s.%s must be \"provider/model\"", source, sec.name, role)
			}
			out[i][role] = s
		}
	}
	return out[0], out[1], nil
}

func known(role string) bool {
	for _, r := range Roles {
		if r == role {
			return true
		}
	}
	return false
}

// Parse merges an optional override over base, key by key.
func Parse(base, baseSource string, override *Override) (*Models, error) {
	if baseSource == "" {
		baseSource = "models.yaml"
	}
	br, bf, err := parse(base, baseSource)
	if err != nil {
		return nil, err
	}
	m := &Models{Roles: br, Fallbacks: bf, Sources: []string{baseSource}}
	if override != nil {
		or, of, err := parse(override.Text, override.Source)
		if err != nil {
			return nil, err
		}
		for k, v := range or {
			m.Roles[k] = v
		}
		for k, v := range of {
			m.Fallbacks[k] = v
		}
		m.Sources = append(m.Sources, override.Source)
	}
	for _, r := range Roles {
		if m.Roles[r] == "" {
			return nil, fmt.Errorf("%s: no model for role %q", baseSource, r)
		}
	}
	return m, nil
}

// Override is a per-machine models.yaml.
type Override struct{ Text, Source string }

// Load reads the repo file and the per-machine override.
func Load() (*Models, error) {
	base := RepoPath()
	b, err := os.ReadFile(base)
	if err != nil {
		return nil, err
	}
	var o *Override
	if u, err := os.ReadFile(UserPath()); err == nil {
		o = &Override{Text: string(u), Source: UserPath()}
	}
	return Parse(string(b), base, o)
}

// For is the model for a role, read fresh so an edited file applies to the next spawn.
func For(role string) (string, error) {
	m, err := Load()
	if err != nil {
		return "", err
	}
	return m.Roles[role], nil
}

// MustFor is For, panicking on a broken registry (a deploy-time error).
func MustFor(role string) string {
	m, err := For(role)
	if err != nil {
		panic(err)
	}
	return m
}
