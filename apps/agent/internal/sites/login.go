// Package sites is self-login for websites. The daemon holds the credentials (secrets
// dir, neo-only) and drives the browser sidecar's scripted /login. Duo texts Hanz a
// passcode, and he sends it to neo.
package sites

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hanzpo/neopoke/apps/agent/internal/owner"
	"github.com/hanzpo/neopoke/apps/agent/internal/tz"
)

// Spec is one entry of the sites.logins setting.
type Spec struct {
	Site       string   `json:"site"`
	Hosts      []string `json:"hosts"`
	LoginURL   string   `json:"loginUrl"`
	DoneOrigin string   `json:"doneOrigin"`
	// CredentialsSite is the credential file to reuse when one account has separate
	// service-provider sessions.
	CredentialsSite string `json:"credentialsSite"`
}

// ParseSites reads 'SITE|host1,host2|login URL|done origin|optional credential SITE'
// entries, skipping malformed ones.
func ParseSites(entries []string) []Spec {
	out := []Spec{}
	for _, e := range entries {
		p := strings.Split(e, "|")
		for i := range p {
			p[i] = strings.TrimSpace(p[i])
		}
		if (len(p) != 4 && len(p) != 5) || p[0] == "" || !strings.HasPrefix(p[2], "http") {
			continue
		}
		hosts := []string{}
		for _, h := range strings.Split(p[1], ",") {
			if h = strings.TrimSpace(h); h != "" {
				hosts = append(hosts, h)
			}
		}
		cred := p[0]
		if len(p) == 5 && p[4] != "" {
			cred = p[4]
		}
		out = append(out, Spec{Site: p[0], Hosts: hosts, LoginURL: p[2], DoneOrigin: p[3], CredentialsSite: cred})
	}
	return out
}

// firstHost is spec.hosts[0] as a template literal printed it.
func (s Spec) firstHost() string {
	if len(s.Hosts) == 0 {
		return "undefined"
	}
	return s.Hosts[0]
}

// Settings is the slice of the settings store SiteLogin reads.
type Settings interface {
	Strings(key string) []string
}

// Result is a login outcome.
type Result struct {
	OK      bool   `json:"ok"`
	Message string `json:"message"`
	// Paused is set when AutoLogin refused to try because a recent attempt failed.
	Paused bool `json:"paused,omitempty"`
}

// Options build a Login.
type Options struct {
	SecretsDir string
	Settings   Settings
	// Sidecar is the browser sidecar's base URL ($NEOPOKE_BROWSER_URL or http://127.0.0.1:7332).
	Sidecar string
	// Notify tells Hanz something (a Duo hint or a passcode request); errors are ignored.
	Notify func(text string) error
	// CodeLink is where Hanz can also type the Duo passcode (the board), "" for chat only.
	CodeLink string
	// Client defaults to a client that outlasts the sidecar's login timeout.
	Client *http.Client
	// PushHintAfter is how long a login runs before Hanz hears Duo may need him (default 15s).
	PushHintAfter time.Duration
	// AutoPause is how long AutoLogin leaves a site alone after a failed attempt (default 6h).
	AutoPause time.Duration
	Now       func() time.Time
}

type sitePhase int

const (
	siteIdle sitePhase = iota
	siteLoggingIn
	siteWaitingDuo
	sitePaused
)

type siteState struct {
	phase       sitePhase
	inflight    *call
	pausedUntil time.Time
	pauseReason string
	last        *Attempt
	session     *Session
}

// Login logs neo into configured sites.
type Login struct {
	secretsDir    string
	settings      Settings
	sidecar       string
	notify        func(string) error
	codeLink      string
	client        *http.Client
	pushHintAfter time.Duration
	autoPause     time.Duration
	now           func() time.Time

	mu    sync.Mutex
	sites map[string]*siteState
}

type call struct {
	started time.Time
	asked   bool
	done    chan struct{}
	res     Result
	err     error
	reached bool
}

// New is a Login over the given secrets dir and settings.
func New(o Options) *Login {
	l := &Login{
		secretsDir:    o.SecretsDir,
		settings:      o.Settings,
		sidecar:       o.Sidecar,
		notify:        o.Notify,
		codeLink:      o.CodeLink,
		client:        o.Client,
		pushHintAfter: o.PushHintAfter,
		autoPause:     o.AutoPause,
		now:           o.Now,
		sites:         map[string]*siteState{},
	}
	if l.client == nil {
		l.client = &http.Client{Timeout: time.Duration(loginTimeoutS+30) * time.Second}
	}
	if l.pushHintAfter == 0 {
		l.pushHintAfter = 15 * time.Second
	}
	if l.autoPause == 0 {
		l.autoPause = 6 * time.Hour
	}
	if l.now == nil {
		l.now = time.Now
	}
	if l.notify == nil {
		l.notify = func(string) error { return nil }
	}
	return l
}

// loginTimeoutS is how long the sidecar gives one login, mostly time for Hanz to read
// the text and send the code. Callers waiting on a login must outlast it.
const loginTimeoutS = 240

// Sites are the configured login targets.
func (l *Login) Sites() []Spec { return ParseSites(l.settings.Strings("sites.logins")) }

// Find is the target named by site or one of its hosts.
func (l *Login) Find(siteOrHost string) (Spec, bool) {
	for _, s := range l.Sites() {
		if s.Site == siteOrHost {
			return s, true
		}
		for _, h := range s.Hosts {
			if h == siteOrHost {
				return s, true
			}
		}
	}
	return Spec{}, false
}

func (l *Login) credFile(site string) string {
	return filepath.Join(l.secretsDir, "site-"+site+".json")
}

// HasCredentials is whether the target's credential file exists.
func (l *Login) HasCredentials(site string) bool {
	cred := site
	if spec, ok := l.Find(site); ok {
		cred = spec.CredentialsSite
	}
	_, err := os.Stat(l.credFile(cred))
	return err == nil
}

// site returns the per-site state, creating it if absent. Caller holds l.mu.
func (l *Login) site(name string) *siteState {
	st := l.sites[name]
	if st == nil {
		st = &siteState{phase: siteIdle}
		l.sites[name] = st
	}
	return st
}

// Login logs in because Hanz asked (deduplicated: concurrent requests for the same
// site share one attempt). The error is only for an unreadable credential file.
func (l *Login) Login(ctx context.Context, siteOrHost string) (Result, error) {
	spec, ok := l.Find(siteOrHost)
	if !ok {
		return Result{OK: false, Message: fmt.Sprintf("no login configured for %s (sites.logins)", siteOrHost)}, nil
	}
	res, _, err := l.attempt(ctx, spec, true)
	if err == nil && res.OK {
		l.mu.Lock()
		st := l.site(spec.Site)
		st.pausedUntil = time.Time{}
		st.pauseReason = ""
		if st.phase == sitePaused {
			st.phase = siteIdle
		}
		l.mu.Unlock()
	}
	return res, err
}

// AutoLogin is a login nobody asked for: a keepalive, a recipe or a fetch that found
// the session gone. Each attempt can text Hanz a Duo passcode, so after one fails, Hanz hears
// why once and the site is left alone until the pause ends or he asks for a login.
func (l *Login) AutoLogin(ctx context.Context, siteOrHost string) (Result, error) {
	spec, ok := l.Find(siteOrHost)
	if !ok {
		return Result{OK: false, Message: fmt.Sprintf("no login configured for %s (sites.logins)", siteOrHost)}, nil
	}
	l.mu.Lock()
	st := l.site(spec.Site)
	now := l.now()
	// Something found the session gone; that is why an automatic login runs.
	st.session = &Session{LoggedIn: false, At: now, How: "expired"}
	if st.phase == sitePaused {
		if now.Before(st.pausedUntil) {
			until, reason := st.pausedUntil, st.pauseReason
			l.mu.Unlock()
			return Result{OK: false, Paused: true, Message: fmt.Sprintf("automatic login to %s is paused until %s after a failed attempt (%s); ask neo to log in", spec.firstHost(), tz.FmtClock(until), reason)}, nil
		}
		st.phase = siteIdle
		st.pausedUntil = time.Time{}
		st.pauseReason = ""
	}
	l.mu.Unlock()
	res, reachedSite, err := l.attempt(ctx, spec, false)
	if err != nil {
		return res, err
	}
	l.mu.Lock()
	st = l.site(spec.Site)
	if res.OK {
		st.pausedUntil = time.Time{}
		st.pauseReason = ""
		if st.phase == sitePaused {
			st.phase = siteIdle
		}
		l.mu.Unlock()
		return res, nil
	}
	// A sidecar that is down (a deploy restarting it) says nothing about the site.
	if !reachedSite {
		l.mu.Unlock()
		return res, nil
	}
	// Callers that shared this attempt all see it fail; the first one pauses the site and
	// tells Hanz.
	if st.phase == sitePaused && l.now().Before(st.pausedUntil) {
		l.mu.Unlock()
		return res, nil
	}
	until := l.now().Add(l.autoPause)
	st.phase = sitePaused
	st.pausedUntil = until
	st.pauseReason = res.Message
	l.mu.Unlock()
	_ = l.notify(fmt.Sprintf("🔐 %s. neo will not try %s again on its own until %s. Ask neo to log in when you can answer Duo.", res.Message, spec.firstHost(), tz.FmtClock(until)))
	return res, nil
}

// attempt runs one login per site at a time; reachedSite is whether the sidecar
// answered, so the failure is about the site rather than the plumbing.
func (l *Login) attempt(ctx context.Context, spec Spec, asked bool) (Result, bool, error) {
	l.mu.Lock()
	st := l.site(spec.Site)
	c := st.inflight
	if c != nil && asked {
		c.asked = true // Hanz asked for the attempt already running
	}
	if c == nil {
		c = &call{started: l.now(), asked: asked, done: make(chan struct{})}
		st.inflight = c
		st.phase = siteLoggingIn
		go func() {
			// Shared by every waiter, so one caller giving up must not cancel it.
			c.res, c.reached, c.err = l.run(context.WithoutCancel(ctx), spec)
			l.mu.Lock()
			s := l.site(spec.Site)
			s.inflight = nil
			finished := l.now()
			a := Attempt{Started: c.started, Finished: finished, OK: c.res.OK, Message: c.res.Message, Asked: c.asked}
			if c.err != nil {
				a.Message = c.err.Error()
			}
			s.last = &a
			if c.reached {
				se := Session{LoggedIn: c.res.OK, At: a.Finished, How: "login"}
				s.session = &se
			}
			if c.err == nil && c.res.OK {
				s.pausedUntil = time.Time{}
				s.pauseReason = ""
				s.phase = siteIdle
			} else if !s.pausedUntil.IsZero() && finished.Before(s.pausedUntil) {
				s.phase = sitePaused
			} else {
				s.pausedUntil = time.Time{}
				s.pauseReason = ""
				s.phase = siteIdle
			}
			l.mu.Unlock()
			close(c.done)
		}()
	}
	l.mu.Unlock()
	select {
	case <-c.done:
		return c.res, c.reached, c.err
	case <-ctx.Done():
		return Result{}, false, ctx.Err()
	}
}

func (l *Login) run(ctx context.Context, spec Spec) (Result, bool, error) {
	file := l.credFile(spec.CredentialsSite)
	if _, err := os.Stat(file); err != nil {
		return Result{OK: false, Message: fmt.Sprintf("no credentials for %s: %s has to create secrets/site-%s.json", spec.Site, owner.Name(), spec.CredentialsSite)}, false, nil
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return Result{}, false, err
	}
	var creds map[string]any
	if err := json.Unmarshal(data, &creds); err != nil {
		return Result{}, false, err
	}
	username := present(creds, "username")
	// Most logins finish in ~5s with no Duo step at all (Duo remembers the device), so stay
	// quiet unless the flow is still going after a while and no text went out.
	hint := time.AfterFunc(l.pushHintAfter, func() {
		if !l.waitingFor(spec.Site) {
			_ = l.notify(fmt.Sprintf("🔐 logging into %s as %s. Duo may need you.", spec.firstHost(), username))
		}
	})
	defer l.stopWaiting(spec.Site)
	payload := map[string]any{"url": spec.LoginURL, "done_origin": spec.DoneOrigin, "timeout_s": loginTimeoutS}
	for _, k := range []string{"username", "password"} {
		if v, ok := creds[k]; ok {
			payload[k] = v
		}
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(payload)
	body := bytes.TrimRight(buf.Bytes(), "\n")
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, l.sidecar+"/login", bytes.NewReader(body))
	if err != nil {
		hint.Stop()
		return Result{OK: false, Message: fmt.Sprintf("login to %s failed: sidecar unreachable (%s)", spec.firstHost(), err.Error())}, false, nil
	}
	req.Header.Set("content-type", "application/json")
	res, err := l.client.Do(req)
	hint.Stop()
	if err != nil {
		return Result{OK: false, Message: fmt.Sprintf("login to %s failed: sidecar unreachable (%s)", spec.firstHost(), fetchMessage(err))}, false, nil
	}
	raw, _ := io.ReadAll(res.Body)
	res.Body.Close()
	var out map[string]any
	if json.Unmarshal(raw, &out) != nil || out == nil {
		out = map[string]any{}
	}
	var logLines []string
	if arr, ok := out["log"].([]any); ok {
		for _, x := range arr {
			logLines = append(logLines, jsValue(x))
		}
	}
	resOK := res.StatusCode >= 200 && res.StatusCode < 300
	elapsed := present(out, "elapsed_s")
	if resOK && truthy(out["ok"]) {
		log.Printf("[sites] %s: logged in (%ss)", spec.Site, elapsed)
		if l.waitingFor(spec.Site) {
			_ = l.notify(fmt.Sprintf("🔐 logged into %s.", spec.firstHost()))
		}
		return Result{OK: true, Message: fmt.Sprintf("logged into %s (%ss)", spec.firstHost(), elapsed)}, true, nil
	}
	log.Printf("[sites] %s: %s\n  %s", spec.Site, present(out, "error"), strings.Join(logLines, "\n  "))
	reason := strconv.Itoa(res.StatusCode)
	if v, ok := out["error"]; ok && v != nil {
		reason = jsValue(v)
	}
	return Result{OK: false, Message: fmt.Sprintf("login to %s failed: %s", spec.firstHost(), reason)}, true, nil
}

// CodeSent records that Duo texted Hanz a passcode for this host's running login, and
// asks him for it. Only transitions siteLoggingIn -> siteWaitingDuo so out-of-order calls
// cannot leave WaitingForCode stuck true.
func (l *Login) CodeSent(host string) {
	spec, ok := l.Find(host)
	if !ok {
		return
	}
	l.mu.Lock()
	st := l.sites[spec.Site]
	transitioned := st != nil && st.phase == siteLoggingIn
	if transitioned {
		st.phase = siteWaitingDuo
	}
	l.mu.Unlock()
	if !transitioned {
		return
	}
	where := "Send me the code within 4 minutes."
	if l.codeLink != "" {
		where = fmt.Sprintf("Send me the code within 4 minutes, or [enter it on the board](%s).", l.codeLink)
	}
	_ = l.notify(fmt.Sprintf("📱 Duo texted you a passcode to log neo into %s. %s", spec.firstHost(), where))
}

// WaitingForCode is whether a login is waiting for the passcode Duo texted Hanz.
func (l *Login) WaitingForCode() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, st := range l.sites {
		if st.phase == siteWaitingDuo {
			return true
		}
	}
	return false
}

func (l *Login) waitingFor(site string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	st := l.sites[site]
	return st != nil && st.phase == siteWaitingDuo
}

func (l *Login) stopWaiting(site string) {
	l.mu.Lock()
	if st := l.sites[site]; st != nil && st.phase == siteWaitingDuo {
		st.phase = siteLoggingIn
	}
	l.mu.Unlock()
}

var passcodeRe = regexp.MustCompile(`^\d{4,10}$`)

// Passcode is the Duo passcode in a chat message ("123 456" too), or "".
func Passcode(text string) string {
	code := strings.NewReplacer(" ", "", "-", "").Replace(strings.TrimSpace(text))
	if passcodeRe.MatchString(code) {
		return code
	}
	return ""
}

// SubmitCode hands the passcode to the login waiting for it. The message says what
// happened, for Hanz.
func (l *Login) SubmitCode(ctx context.Context, code string) string {
	if err := l.EnterCode(ctx, code); err != nil {
		return "could not pass the code on: " + err.Error()
	}
	return "entering the code"
}

// EnterCode hands the passcode to the login waiting for it; the error is worded for Hanz.
func (l *Login) EnterCode(ctx context.Context, code string) error {
	body, _ := json.Marshal(map[string]string{"code": code})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, l.sidecar+"/login/code", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("content-type", "application/json")
	c := &http.Client{Timeout: 10 * time.Second}
	res, err := c.Do(req)
	if err != nil {
		return errors.New("the browser is unreachable")
	}
	defer res.Body.Close()
	var out struct {
		Error string `json:"error"`
	}
	_ = json.NewDecoder(res.Body).Decode(&out)
	if res.StatusCode >= 300 {
		return errors.New(out.Error)
	}
	return nil
}

// fetchMessage mirrors the message Node's fetch rejects with.
func fetchMessage(err error) string {
	var ue *url.Error
	if errors.As(err, &ue) && ue.Timeout() {
		return "The operation was aborted due to timeout"
	}
	return "fetch failed"
}

// present is String(obj[key]) with absent keys as "undefined".
func present(m map[string]any, key string) string {
	v, ok := m[key]
	if !ok {
		return "undefined"
	}
	return jsValue(v)
}

// jsValue is String(x) for a decoded JSON value.
func jsValue(x any) string {
	switch v := x.(type) {
	case nil:
		return "null"
	case string:
		return v
	case bool:
		return strconv.FormatBool(v)
	case float64:
		if v == math.Trunc(v) && math.Abs(v) < 1e21 {
			return strconv.FormatFloat(v, 'f', -1, 64)
		}
		return strconv.FormatFloat(v, 'g', -1, 64)
	case []any:
		parts := make([]string, len(v))
		for i, e := range v {
			if e != nil {
				parts[i] = jsValue(e)
			}
		}
		return strings.Join(parts, ",")
	case map[string]any:
		return "[object Object]"
	}
	return fmt.Sprint(x)
}

func truthy(x any) bool {
	switch v := x.(type) {
	case nil:
		return false
	case bool:
		return v
	case string:
		return v != ""
	case float64:
		return v != 0 && !math.IsNaN(v)
	}
	return true
}
