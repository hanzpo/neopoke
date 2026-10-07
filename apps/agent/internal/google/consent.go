package google

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/hanzpo/neopoke/apps/agent/internal/envfile"
)

// One-time consent flow, run ON THE LAPTOP (it needs a browser). Reads
// ~/.neopoke/google-client.json (Google Cloud > OAuth client, type "Desktop app"), opens
// the consent page, receives the code on a loopback port (PKCE), and writes
// ~/.neopoke/google-token.json. It then installs both files into the box's secrets dir
// over ssh (host alias NEOPOKE_SSH_HOST, default "neopoke"), checks the copies match, and
// asks the daemon whether Google now answers. The daemon rereads the token on every
// request, so no restart is needed. NoInstall prints the commands instead.

// AuthURL is Google's consent page.
const AuthURL = "https://accounts.google.com/o/oauth2/v2/auth"

// SSHResult is one ssh invocation's outcome (spawnSync's status/stdout/stderr).
type SSHResult struct {
	Status int
	Stdout string
	Stderr string
}

// ConsentOptions configure RunConsent; zero values are the real thing.
type ConsentOptions struct {
	// Dir holds google-client.json and receives google-token.json (default envfile.Home()).
	Dir string
	// Host is the ssh alias of the box (default $NEOPOKE_SSH_HOST or "neopoke").
	Host      string
	NoInstall bool
	Stdout    io.Writer
	Stderr    io.Writer
	AuthURL   string
	TokenURL  string
	Client    *http.Client
	// Open shows the consent URL in a browser (default: `open` on macOS).
	Open func(url string)
	// SSH runs `ssh host cmd` with input on stdin.
	SSH func(host, cmd string, input []byte) SSHResult
	Now func() time.Time
}

func randomBytes(n int) []byte {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return b
}

func defaultSSH(host, cmd string, input []byte) SSHResult {
	c := exec.Command("ssh", host, cmd)
	if input != nil {
		c.Stdin = bytes.NewReader(input)
	}
	var out, errb bytes.Buffer
	c.Stdout, c.Stderr = &out, &errb
	err := c.Run()
	status := 0
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			status = ee.ExitCode()
		} else {
			status = -1
		}
	}
	return SSHResult{Status: status, Stdout: out.String(), Stderr: errb.String()}
}

// RunConsent runs the whole flow. A non-nil error means the script would have exited 1
// (its message has already been printed when it came from the script itself).
func RunConsent(ctx context.Context, o ConsentOptions) error {
	if o.Dir == "" {
		o.Dir = envfile.Home()
	}
	if o.Host == "" {
		o.Host = os.Getenv("NEOPOKE_SSH_HOST")
		if o.Host == "" {
			o.Host = "neopoke"
		}
	}
	if o.Stdout == nil {
		o.Stdout = os.Stdout
	}
	if o.Stderr == nil {
		o.Stderr = os.Stderr
	}
	if o.AuthURL == "" {
		o.AuthURL = AuthURL
	}
	if o.TokenURL == "" {
		o.TokenURL = TokenURL
	}
	if o.Client == nil {
		o.Client = &http.Client{Timeout: 5 * time.Minute}
	}
	if o.Open == nil {
		o.Open = func(u string) {
			if runtime.GOOS == "darwin" {
				_ = exec.Command("open", u).Start()
			}
		}
	}
	if o.SSH == nil {
		o.SSH = defaultSSH
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	clientPath := filepath.Join(o.Dir, "google-client.json")
	tokenPath := filepath.Join(o.Dir, "google-token.json")
	client, err := ReadClientFile(clientPath)
	if err != nil {
		return err
	}

	verifier := base64.RawURLEncoding.EncodeToString(randomBytes(48))
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])
	state := hex.EncodeToString(randomBytes(16))

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	port := ln.Addr().(*net.TCPAddr).Port
	redirect := fmt.Sprintf("http://127.0.0.1:%d/", port)

	authURL := o.AuthURL + "?" + params{
		{"client_id", client.ClientID},
		{"redirect_uri", redirect},
		{"response_type", "code"},
		{"scope", strings.Join(Scopes, " ")},
		{"access_type", "offline"},
		{"prompt", "consent"},
		{"code_challenge", challenge},
		{"code_challenge_method", "S256"},
		{"state", state},
	}.String()

	fmt.Fprintf(o.Stdout, "\nOpen this in your browser (trying to open it for you):\n\n%s\n\n", authURL)
	o.Open(authURL)

	type outcome struct {
		code string
		err  error
	}
	got := make(chan outcome, 1)
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		e, c := q.Get("error"), q.Get("code")
		if e != "" || c == "" || q.Get("state") != state {
			reason := e
			if reason == "" {
				reason = "bad state"
			}
			w.Header().Set("content-type", "text/plain")
			w.WriteHeader(400)
			_, _ = io.WriteString(w, "consent failed: "+reason)
			select {
			case got <- outcome{err: errors.New(reason)}:
			default:
			}
			return
		}
		w.Header().Set("content-type", "text/html")
		w.WriteHeader(200)
		_, _ = io.WriteString(w, "<h2>neo is connected. You can close this tab.</h2>")
		select {
		case got <- outcome{code: c}:
		default:
		}
	})}
	go func() { _ = srv.Serve(ln) }()
	var res outcome
	select {
	case res = <-got:
	case <-ctx.Done():
		res.err = ctx.Err()
	}
	shut, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	_ = srv.Shutdown(shut)
	cancel()
	if res.err != nil {
		return res.err
	}

	form := params{
		{"client_id", client.ClientID},
		{"client_secret", client.ClientSecret},
		{"code", res.code},
		{"code_verifier", verifier},
		{"grant_type", "authorization_code"},
		{"redirect_uri", redirect},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, o.TokenURL, strings.NewReader(form.String()))
	if err != nil {
		return err
	}
	req.Header.Set("content-type", "application/x-www-form-urlencoded")
	resp, err := o.Client.Do(req)
	if err != nil {
		return fetchError(err)
	}
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	var data map[string]any
	if err := json.Unmarshal(raw, &data); err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 || !truthy(data["refresh_token"]) {
		fmt.Fprintf(o.Stderr, "token exchange failed: %s\n", raw)
		return errors.New("token exchange failed")
	}
	expiresIn := 3600.0
	if v, ok := data["expires_in"]; ok && v != nil {
		expiresIn = jsNum(v)
	}
	scopes := []string{}
	if v, ok := data["scope"]; ok && v != nil {
		for _, s := range strings.Split(jsString(v, true), " ") {
			if s != "" {
				scopes = append(scopes, s)
			}
		}
	}
	obj := &orderedObject{vals: map[string]json.RawMessage{}}
	set := func(k string, v any) {
		b, _ := marshalJS(v)
		obj.set(k, b)
	}
	set("refresh_token", jsString(data["refresh_token"], true))
	if v, ok := data["access_token"]; ok {
		set("access_token", v)
	}
	set("expiry", json.RawMessage(jsString(float64(o.Now().UnixMilli())+expiresIn*1000, true)))
	set("scopes", scopes)
	out, err := obj.indent()
	if err != nil {
		return err
	}
	if err := os.WriteFile(tokenPath, out, 0o600); err != nil {
		return err
	}
	fmt.Fprintf(o.Stdout, "wrote %s (scopes: %d)\n\n", tokenPath, len(scopes))

	host := o.Host
	secrets := "/home/neo/.neopoke/secrets"
	files := []string{"google-client.json", "google-token.json"}
	manual := fmt.Sprintf("  for f in %s; do ssh %s \"sudo -u neo sh -c 'umask 077; cat > %s/$f'\" < %s/$f || break; done\n",
		strings.Join(files, " "), host, secrets, o.Dir) +
		fmt.Sprintf("  ssh %s 'sudo sha256sum %s/google-*.json'   # must match: shasum -a 256 %s/google-*.json", host, secrets, o.Dir)
	if o.NoInstall {
		fmt.Fprintf(o.Stdout, "Install on the box (files land in %s, mode 600; the daemon picks them up on its next Google call):\n\n%s\n\n", secrets, manual)
		return nil
	}

	// A one-liner printed for copy-paste once failed without a word: the token never
	// reached the box and neo kept using the revoked one. So install here, and check it landed.
	for _, f := range files {
		body, err := os.ReadFile(filepath.Join(o.Dir, f))
		if err != nil {
			return err
		}
		put := o.SSH(host, fmt.Sprintf("sudo -u neo sh -c 'umask 077; cat > %s/%s'", secrets, f), body)
		gotSum := strings.Split(o.SSH(host, fmt.Sprintf("sudo sha256sum %s/%s", secrets, f), nil).Stdout, " ")[0]
		want := sha256.Sum256(body)
		if put.Status != 0 || gotSum != hex.EncodeToString(want[:]) {
			detail := ""
			if put.Stderr != "" {
				detail = ": " + strings.TrimSpace(put.Stderr)
			}
			fmt.Fprintf(o.Stderr, "installing %s on %s failed%s. Install by hand:\n\n%s\n\n", f, host, detail, manual)
			return fmt.Errorf("installing %s on %s failed", f, host)
		}
	}
	status := o.SSH(host, `curl -s -H "authorization: Bearer $(sudo cat /home/neo/.neopoke/.api-token)" http://127.0.0.1:7331/email/status`, nil).Stdout
	var check struct {
		Connected bool    `json:"connected"`
		Error     *string `json:"error"`
	}
	_ = json.Unmarshal([]byte(status), &check)
	if check.Connected {
		fmt.Fprintf(o.Stdout, "installed on %s; neo can reach Gmail and Calendar.\n", host)
		return nil
	}
	reason := strings.TrimSpace(status)
	if check.Error != nil {
		reason = *check.Error
	} else if reason == "" {
		reason = "no answer from its API"
	}
	fmt.Fprintf(o.Stderr, "installed on %s, but the daemon says: %s\n", host, reason)
	return errors.New("daemon says: " + reason)
}
