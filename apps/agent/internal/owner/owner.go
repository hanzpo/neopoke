// Package owner is the person this cell belongs to: their first name and an
// optional profile for neo's persona.
package owner

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/hanzpo/neopoke/apps/agent/internal/envfile"
)

const defaultName = "Hanz"

const hanzProfile = `Hanz (Hanz Po, @hanz:hanzpo.com) is a software engineer and student at the
University of Waterloo. He builds things constantly: side projects, trading and
prediction-market tooling, bots, and this assistant. He is job hunting and
applies to software roles. He is technical, terse, swears casually, and hates
filler. He would rather you do the thing than ask if you should. He's building
you out over time.`

// Name is $NEOPOKE_OWNER_NAME, else "Hanz".
func Name() string {
	if n := strings.TrimSpace(os.Getenv("NEOPOKE_OWNER_NAME")); n != "" {
		return n
	}
	return defaultName
}

// Profile is $NEOPOKE_HOME/owner.md. Without one, Hanz's box gets his built-in
// profile and any other owner gets "".
func Profile() string {
	if b, err := os.ReadFile(filepath.Join(envfile.Home(), "owner.md")); err == nil {
		return strings.TrimSpace(string(b))
	}
	if strings.TrimSpace(os.Getenv("NEOPOKE_OWNER_NAME")) == "" {
		return hanzProfile
	}
	return ""
}

// Render fills {{owner}} and {{owner_profile}} in a prompt.
func Render(s string) string {
	if p := Profile(); p != "" {
		s = strings.ReplaceAll(s, "{{owner_profile}}", "## Who you're talking to\n\n"+p)
	} else {
		s = strings.ReplaceAll(strings.ReplaceAll(s, "{{owner_profile}}\n\n", ""), "{{owner_profile}}", "")
	}
	return Fill(s)
}

// Fill puts the owner's name in place of {{owner}}, and how they chat in place of
// {{chat}} and {{chat_sources}}: Matrix, or only the HQ board on a cell.
func Fill(s string) string {
	chat, sources := "Matrix chat", "the board, the app or Matrix"
	if os.Getenv("NEOPOKE_CHAT") == "local" {
		chat, sources = "the chat on HQ, their board", "the board"
	}
	return strings.NewReplacer("{{owner}}", Name(), "{{chat}}", chat, "{{chat_sources}}", sources).Replace(s)
}

// Prompt reads a prompt file and renders it. On a read error it returns path, so pi
// still gets the file.
func Prompt(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return path
	}
	return Render(string(b))
}
