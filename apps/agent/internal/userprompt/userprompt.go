package userprompt

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

const MaxBytes = 16 << 10

func Path(home string) string { return filepath.Join(home, "user.md") }

func Load(home string) string {
	b, err := os.ReadFile(Path(home))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func Save(home, text string) error {
	text = strings.TrimSpace(text)
	if text == "" {
		return errors.New("empty user prompt")
	}
	if len(text) > MaxBytes {
		return errors.New("user prompt too long")
	}
	p := Path(home)
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, []byte(text+"\n"), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

func Section(home, onboarding string) string {
	if u := Load(home); u != "" {
		return "# About the user\n\n" + u
	}
	return strings.TrimSpace(onboarding)
}
