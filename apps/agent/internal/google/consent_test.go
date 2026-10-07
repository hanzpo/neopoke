package google

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// consentFixture fakes Google's token endpoint and a browser that approves.
func consentFixture(t *testing.T, approve func(redirect, state string) string) (ConsentOptions, *bytes.Buffer, *bytes.Buffer) {
	t.Helper()
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "google-client.json"), []byte(`{"installed":{"client_id":"cid","client_secret":"csec"}}`), 0o600)
	var challenge string
	tokenSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		sum := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
		if r.PostForm.Get("code") != "the-code" || base64.RawURLEncoding.EncodeToString(sum[:]) != challenge ||
			r.PostForm.Get("grant_type") != "authorization_code" || r.PostForm.Get("client_secret") != "csec" {
			w.WriteHeader(400)
			_, _ = io.WriteString(w, `{"error":"invalid_grant"}`)
			return
		}
		_, _ = io.WriteString(w, `{"access_token":"at","refresh_token":"rt","expires_in":3599,"scope":"a b c"}`)
	}))
	t.Cleanup(tokenSrv.Close)
	var stdout, stderr bytes.Buffer
	o := ConsentOptions{
		Dir: dir, Host: "box", Stdout: &stdout, Stderr: &stderr,
		AuthURL: "https://consent.test/auth", TokenURL: tokenSrv.URL, Client: tokenSrv.Client(),
		Now: func() time.Time { return time.UnixMilli(1000) },
		Open: func(u string) {
			pu, _ := url.Parse(u)
			q := pu.Query()
			challenge = q.Get("code_challenge")
			if q.Get("scope") != strings.Join(Scopes, " ") || q.Get("code_challenge_method") != "S256" || q.Get("access_type") != "offline" {
				t.Errorf("auth url %s", u)
			}
			go func() {
				res, err := http.Get(approve(q.Get("redirect_uri"), q.Get("state")))
				if err == nil {
					res.Body.Close()
				}
			}()
		},
	}
	return o, &stdout, &stderr
}

func TestConsentWritesTokenAndPrintsManualInstall(t *testing.T) {
	o, stdout, _ := consentFixture(t, func(redirect, state string) string {
		return redirect + "?code=the-code&state=" + state
	})
	o.NoInstall = true
	if err := RunConsent(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(filepath.Join(o.Dir, "google-token.json"))
	want := "{\n  \"refresh_token\": \"rt\",\n  \"access_token\": \"at\",\n  \"expiry\": 3600000,\n  \"scopes\": [\n    \"a\",\n    \"b\",\n    \"c\"\n  ]\n}"
	if string(got) != want {
		t.Fatalf("%s", got)
	}
	out := stdout.String()
	if !strings.HasPrefix(out, "\nOpen this in your browser (trying to open it for you):\n\nhttps://consent.test/auth?client_id=cid&redirect_uri=http%3A%2F%2F127.0.0.1%3A") {
		t.Fatal(out)
	}
	if !strings.Contains(out, "wrote "+filepath.Join(o.Dir, "google-token.json")+" (scopes: 3)\n\n") ||
		!strings.Contains(out, "  for f in google-client.json google-token.json; do ssh box \"sudo -u neo sh -c 'umask 077; cat > /home/neo/.neopoke/secrets/$f'\" < "+o.Dir+"/$f || break; done\n") {
		t.Fatal(out)
	}
}

func TestConsentRejectsBadState(t *testing.T) {
	o, _, _ := consentFixture(t, func(redirect, _ string) string { return redirect + "?code=the-code&state=wrong" })
	if err := RunConsent(context.Background(), o); err == nil || err.Error() != "bad state" {
		t.Fatal(err)
	}
	o, _, _ = consentFixture(t, func(redirect, _ string) string { return redirect + "?error=access_denied" })
	if err := RunConsent(context.Background(), o); err == nil || err.Error() != "access_denied" {
		t.Fatal(err)
	}
}

func TestConsentInstallsOverSSHAndChecksTheDaemon(t *testing.T) {
	o, stdout, stderr := consentFixture(t, func(redirect, state string) string {
		return redirect + "?code=the-code&state=" + state
	})
	remote := map[string][]byte{}
	var cmds []string
	o.SSH = func(host, cmd string, input []byte) SSHResult {
		cmds = append(cmds, host+": "+cmd)
		switch {
		case strings.HasPrefix(cmd, "sudo -u neo sh -c 'umask 077; cat > "):
			name := strings.TrimSuffix(strings.TrimPrefix(cmd, "sudo -u neo sh -c 'umask 077; cat > /home/neo/.neopoke/secrets/"), "'")
			remote[name] = input
		case strings.HasPrefix(cmd, "sudo sha256sum "):
			name := strings.TrimPrefix(cmd, "sudo sha256sum /home/neo/.neopoke/secrets/")
			sum := sha256.Sum256(remote[name])
			return SSHResult{Stdout: hex.EncodeToString(sum[:]) + "  /home/neo/.neopoke/secrets/" + name + "\n"}
		case strings.HasPrefix(cmd, "curl "):
			return SSHResult{Stdout: `{"connected":true,"scopes":[]}`}
		}
		return SSHResult{}
	}
	if err := RunConsent(context.Background(), o); err != nil {
		t.Fatal(err, stderr.String())
	}
	if len(remote) != 2 || len(cmds) != 5 {
		t.Fatal(cmds)
	}
	if !strings.HasSuffix(stdout.String(), "installed on box; neo can reach Gmail and Calendar.\n") {
		t.Fatal(stdout.String())
	}

	// The daemon answering with an error fails the run and says why.
	o2, _, stderr2 := consentFixture(t, func(redirect, state string) string { return redirect + "?code=the-code&state=" + state })
	o2.SSH = func(host, cmd string, input []byte) SSHResult {
		r := o.SSH(host, cmd, input)
		if strings.HasPrefix(cmd, "curl ") {
			return SSHResult{Stdout: `{"connected":false,"error":"google token refresh failed"}`}
		}
		return r
	}
	if err := RunConsent(context.Background(), o2); err == nil {
		t.Fatal("expected failure")
	}
	if stderr2.String() != "installed on box, but the daemon says: google token refresh failed\n" {
		t.Fatalf("%q", stderr2.String())
	}

	// A copy that did not land prints the manual commands.
	o3, _, stderr3 := consentFixture(t, func(redirect, state string) string { return redirect + "?code=the-code&state=" + state })
	o3.SSH = func(host, cmd string, input []byte) SSHResult {
		return SSHResult{Status: 255, Stderr: "ssh: connect refused\n"}
	}
	if err := RunConsent(context.Background(), o3); err == nil ||
		!strings.HasPrefix(stderr3.String(), "installing google-client.json on box failed: ssh: connect refused. Install by hand:\n\n  for f in") {
		t.Fatalf("%v %q", err, stderr3.String())
	}
}
