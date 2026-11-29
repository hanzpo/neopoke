package daemon

import (
	"strings"
	"testing"
)

func TestAPIUserPrompt(t *testing.T) {
	f := newAPI(t)
	if res, body := f.c.do("GET", "/user-prompt", bearer, nil); res.StatusCode != 200 || !strings.Contains(string(body), `"text":""`) {
		t.Fatal(string(body))
	}
	if res, body := f.c.do("PUT", "/user-prompt", bearer, map[string]string{"text": " "}); res.StatusCode != 400 {
		t.Fatal(string(body))
	}
	if res, body := f.c.do("PUT", "/user-prompt", bearer, map[string]string{"text": "Sam is a nurse."}); res.StatusCode != 200 || !strings.Contains(string(body), "user.md") {
		t.Fatal(string(body))
	}
	if _, body := f.c.do("GET", "/user-prompt", bearer, nil); !strings.Contains(string(body), `"text":"Sam is a nurse."`) {
		t.Fatal(string(body))
	}
}

func TestUserSectionOnboardsWithoutAUserPrompt(t *testing.T) {
	got := userSection(t.TempDir())
	if !strings.HasPrefix(got, "# Onboarding") || !strings.Contains(got, "save_user_prompt") {
		t.Fatal(got)
	}
}
