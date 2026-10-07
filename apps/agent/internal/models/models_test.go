package models

import (
	"os"
	"strings"
	"testing"
)

const base = `
roles:
  gatekeeper: go/a
  ephemeral: go/b
  extract: go/c
  text_shim: go/d
  title: go/e
fallbacks:
  gatekeeper: go/z
`

func TestRepoFileNamesEveryRole(t *testing.T) {
	b, err := os.ReadFile(RepoPath())
	if err != nil {
		t.Fatal(err)
	}
	m, err := Parse(string(b), "", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range Roles {
		if !modelRe.MatchString(m.Roles[r]) {
			t.Fatal(r)
		}
	}
}

func TestOverrideReplacesOnlyItsKeys(t *testing.T) {
	m, err := Parse(base, "", &Override{Text: "roles:\n  ephemeral: go/x\n", Source: "user"})
	if err != nil {
		t.Fatal(err)
	}
	if m.Roles["ephemeral"] != "go/x" || m.Roles["gatekeeper"] != "go/a" || m.Fallbacks["gatekeeper"] != "go/z" {
		t.Fatalf("%+v", m)
	}
}

func TestRejects(t *testing.T) {
	for in, want := range map[string]string{
		base + "\n  bogus: go/q\n":     "unknown role",
		"roles:\n  gatekeeper: nope\n": "provider/model",
		"roles:\n  gatekeeper: go/a\n": `no model for role "ephemeral"`,
	} {
		if _, err := Parse(in, "", nil); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v", want, err)
		}
	}
}
