package sites

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestSiteLoginTargetsCanShareCredentials(t *testing.T) {
	specs := ParseSites([]string{
		"uwaterloo|uwaterloo.ca|https://uwaterloo.ca/final-examination-schedule/saml_login|https://uwaterloo.ca",
		"uwaterloo-learn|learn.uwaterloo.ca|https://learn.uwaterloo.ca/login|https://learn.uwaterloo.ca|uwaterloo",
	})
	if len(specs) != 2 {
		t.Fatal(specs)
	}
	schedule, learn := specs[0], specs[1]
	if schedule.CredentialsSite != "uwaterloo" || learn.CredentialsSite != "uwaterloo" {
		t.Fatal(specs)
	}
	if !reflect.DeepEqual(learn.Hosts, []string{"learn.uwaterloo.ca"}) {
		t.Fatal(learn.Hosts)
	}
}

func TestMalformedSiteLoginTargetsAreIgnored(t *testing.T) {
	got := ParseSites([]string{"missing|fields", "x|x.test|not-a-url|https://x.test"})
	if got == nil || len(got) != 0 {
		t.Fatal(got)
	}
}

func TestParseSitesTrimsAndSplitsHosts(t *testing.T) {
	got := ParseSites([]string{" s | a.test, ,b.test | http://a.test/login | https://a.test | "})
	want := []Spec{{Site: "s", Hosts: []string{"a.test", "b.test"}, LoginURL: "http://a.test/login", DoneOrigin: "https://a.test", CredentialsSite: "s"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%+v", got)
	}
	b, _ := json.Marshal(got[0])
	if string(b) != `{"site":"s","hosts":["a.test","b.test"],"loginUrl":"http://a.test/login","doneOrigin":"https://a.test","credentialsSite":"s"}` {
		t.Fatal(string(b))
	}
}

type fakeSettings []string

func (f fakeSettings) Strings(key string) []string {
	if key != "sites.logins" {
		return nil
	}
	return f
}

var testSites = fakeSettings{
	"uwaterloo|uwaterloo.ca|https://uwaterloo.ca/login|https://uwaterloo.ca",
	"uwaterloo-learn|learn.uwaterloo.ca,outline.uwaterloo.ca|https://learn.uwaterloo.ca/d2l/login|https://learn.uwaterloo.ca|uwaterloo",
}

func newLogin(t *testing.T, h http.HandlerFunc, notify func(string) error) (*Login, string) {
	t.Helper()
	dir := t.TempDir()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return New(Options{SecretsDir: dir, Settings: testSites, Sidecar: srv.URL, Notify: notify, Client: srv.Client()}), dir
}

func writeCreds(t *testing.T, dir, site string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, "site-"+site+".json"), []byte(`{"username":"hpo","password":"pw"}`), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestFindAndHasCredentials(t *testing.T) {
	l, dir := newLogin(t, nil, nil)
	if s, ok := l.Find("outline.uwaterloo.ca"); !ok || s.Site != "uwaterloo-learn" {
		t.Fatal(s, ok)
	}
	if _, ok := l.Find("nope"); ok {
		t.Fatal("found nope")
	}
	if l.HasCredentials("uwaterloo-learn") {
		t.Fatal("no file yet")
	}
	writeCreds(t, dir, "uwaterloo")
	if !l.HasCredentials("uwaterloo-learn") || !l.HasCredentials("uwaterloo") {
		t.Fatal("shared credentials should count")
	}
}

func TestLoginUnknownAndMissingCredentials(t *testing.T) {
	l, _ := newLogin(t, func(w http.ResponseWriter, r *http.Request) { t.Error("sidecar should not be called") }, nil)
	r, err := l.Login(context.Background(), "example.com")
	if err != nil || r != (Result{OK: false, Message: "no login configured for example.com (sites.logins)"}) {
		t.Fatal(r, err)
	}
	r, _ = l.Login(context.Background(), "learn.uwaterloo.ca")
	if r.Message != "no credentials for uwaterloo-learn: Hanz has to create secrets/site-uwaterloo.json" {
		t.Fatal(r)
	}
}

func TestLoginSuccessSendsCredentials(t *testing.T) {
	var got map[string]any
	l, dir := newLogin(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/login" || r.Method != "POST" || r.Header.Get("content-type") != "application/json" {
			t.Errorf("%s %s", r.Method, r.URL)
		}
		_ = json.NewDecoder(r.Body).Decode(&got)
		_, _ = w.Write([]byte(`{"ok":true,"elapsed_s":4.2}`))
	}, nil)
	writeCreds(t, dir, "uwaterloo")
	r, err := l.Login(context.Background(), "uwaterloo-learn")
	if err != nil || r != (Result{OK: true, Message: "logged into learn.uwaterloo.ca (4.2s)"}) {
		t.Fatal(r, err)
	}
	want := map[string]any{"url": "https://learn.uwaterloo.ca/d2l/login", "username": "hpo", "password": "pw", "done_origin": "https://learn.uwaterloo.ca", "timeout_s": float64(240)}
	if !reflect.DeepEqual(got, want) {
		t.Fatal(got)
	}
}

func TestLoginFailures(t *testing.T) {
	status := 500
	body := `{"ok":false,"error":"duo timed out","log":["a","b"]}`
	l, dir := newLogin(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}, nil)
	writeCreds(t, dir, "uwaterloo")
	if r, _ := l.Login(context.Background(), "uwaterloo"); r.Message != "login to uwaterloo.ca failed: duo timed out" || r.OK {
		t.Fatal(r)
	}
	status, body = 502, "not json"
	if r, _ := l.Login(context.Background(), "uwaterloo"); r.Message != "login to uwaterloo.ca failed: 502" {
		t.Fatal(r)
	}
	// ok:true on an error status is still a failure.
	status, body = 500, `{"ok":true}`
	if r, _ := l.Login(context.Background(), "uwaterloo"); r.Message != "login to uwaterloo.ca failed: 500" {
		t.Fatal(r)
	}
}

func TestLoginSidecarUnreachable(t *testing.T) {
	dir := t.TempDir()
	writeCreds(t, dir, "uwaterloo")
	l := New(Options{SecretsDir: dir, Settings: testSites, Sidecar: "http://127.0.0.1:1"})
	r, err := l.Login(context.Background(), "uwaterloo.ca")
	if err != nil || r.Message != "login to uwaterloo.ca failed: sidecar unreachable (fetch failed)" {
		t.Fatal(r, err)
	}
}

func TestLoginBadCredentialFileIsAnError(t *testing.T) {
	l, dir := newLogin(t, nil, nil)
	_ = os.WriteFile(filepath.Join(dir, "site-uwaterloo.json"), []byte("{"), 0o600)
	if _, err := l.Login(context.Background(), "uwaterloo"); err == nil {
		t.Fatal("expected a parse error")
	}
}

func TestConcurrentLoginsShareOneAttemptAndHintAboutDuo(t *testing.T) {
	var calls atomic.Int32
	release := make(chan struct{})
	var mu sync.Mutex
	var notes []string
	hinted := make(chan struct{}, 1)
	dir := t.TempDir()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		<-release
		_, _ = w.Write([]byte(`{"ok":true,"elapsed_s":20}`))
	}))
	defer srv.Close()
	l := New(Options{SecretsDir: dir, Settings: testSites, Sidecar: srv.URL, Client: srv.Client(), PushHintAfter: 10 * time.Millisecond,
		Notify: func(s string) error {
			mu.Lock()
			notes = append(notes, s)
			mu.Unlock()
			hinted <- struct{}{}
			return nil
		}})
	writeCreds(t, dir, "uwaterloo")
	var wg sync.WaitGroup
	results := make([]Result, 3)
	for i, key := range []string{"uwaterloo-learn", "learn.uwaterloo.ca", "outline.uwaterloo.ca"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[i], _ = l.Login(context.Background(), key)
		}()
	}
	<-hinted
	close(release)
	wg.Wait()
	if calls.Load() != 1 {
		t.Fatalf("expected one sidecar call, saw %d", calls.Load())
	}
	for _, r := range results {
		if r != (Result{OK: true, Message: "logged into learn.uwaterloo.ca (20s)"}) {
			t.Fatal(results)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(notes) != 1 || notes[0] != "🔐 logging into learn.uwaterloo.ca as hpo. Duo may need you." {
		t.Fatal(notes)
	}
}

func TestQuickLoginStaysQuiet(t *testing.T) {
	var notified atomic.Bool
	l, dir := newLogin(t, func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(`{"ok":true,"elapsed_s":1}`)) },
		func(string) error { notified.Store(true); return nil })
	writeCreds(t, dir, "uwaterloo")
	if r, _ := l.Login(context.Background(), "uwaterloo"); !r.OK {
		t.Fatal(r)
	}
	if notified.Load() {
		t.Fatal("no Duo hint for a quick login")
	}
}

func TestFailedAutoLoginPausesUntilHanzAsks(t *testing.T) {
	var calls atomic.Int32
	ok := false
	var notes []string
	dir := t.TempDir()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if ok {
			_, _ = w.Write([]byte(`{"ok":true,"elapsed_s":3}`))
			return
		}
		w.WriteHeader(500)
		_, _ = w.Write([]byte(`{"ok":false,"error":"Duo offers no push"}`))
	}))
	defer srv.Close()
	now := time.Date(2026, 10, 22, 11, 0, 0, 0, time.UTC)
	l := New(Options{SecretsDir: dir, Settings: testSites, Sidecar: srv.URL, Client: srv.Client(), AutoPause: time.Hour,
		Now:    func() time.Time { return now },
		Notify: func(s string) error { notes = append(notes, s); return nil }})
	writeCreds(t, dir, "uwaterloo")

	if r, _ := l.AutoLogin(context.Background(), "learn.uwaterloo.ca"); r.OK || r.Paused {
		t.Fatal(r)
	}
	if len(notes) != 1 || notes[0] != "🔐 login to learn.uwaterloo.ca failed: Duo offers no push. neo will not try learn.uwaterloo.ca again on its own until 8:00 AM. Ask neo to log in when you can answer Duo." {
		t.Fatal(notes)
	}
	r, _ := l.AutoLogin(context.Background(), "uwaterloo-learn")
	if !r.Paused || calls.Load() != 1 || len(notes) != 1 {
		t.Fatal(r, calls.Load(), notes)
	}
	// Other sites are not affected.
	if r, _ := l.AutoLogin(context.Background(), "uwaterloo"); r.Paused {
		t.Fatal(r)
	}

	ok = true
	if r, _ := l.Login(context.Background(), "learn.uwaterloo.ca"); !r.OK {
		t.Fatal(r)
	}
	if r, _ := l.AutoLogin(context.Background(), "learn.uwaterloo.ca"); !r.OK {
		t.Fatal("a login Hanz asked for should lift the pause", r)
	}
}

func TestAutoLoginPauseEnds(t *testing.T) {
	l, dir := newLogin(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(500)
		_, _ = w.Write([]byte(`{"ok":false,"error":"timed out"}`))
	}, nil)
	now := time.Now()
	l.now = func() time.Time { return now }
	writeCreds(t, dir, "uwaterloo")
	_, _ = l.AutoLogin(context.Background(), "uwaterloo")
	if r, _ := l.AutoLogin(context.Background(), "uwaterloo"); !r.Paused {
		t.Fatal(r)
	}
	now = now.Add(l.autoPause + time.Second)
	if r, _ := l.AutoLogin(context.Background(), "uwaterloo"); r.Paused {
		t.Fatal(r)
	}
}

func TestAutoLoginIsNotPausedBySidecarOutage(t *testing.T) {
	dir := t.TempDir()
	writeCreds(t, dir, "uwaterloo")
	l := New(Options{SecretsDir: dir, Settings: testSites, Sidecar: "http://127.0.0.1:1"})
	_, _ = l.AutoLogin(context.Background(), "uwaterloo")
	if r, _ := l.AutoLogin(context.Background(), "uwaterloo"); r.Paused {
		t.Fatal(r)
	}
}

func TestPasscode(t *testing.T) {
	for in, want := range map[string]string{"123456": "123456", " 123 456 ": "123456", "123-456": "123456", "12": "", "code 123456": "", "": ""} {
		if got := Passcode(in); got != want {
			t.Errorf("Passcode(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestTextedPasscodeReachesTheWaitingLogin(t *testing.T) {
	var mu sync.Mutex
	var notes []string
	var l *Login
	gotCode := make(chan string, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/login":
			l.CodeSent("learn.uwaterloo.ca")
			if !l.WaitingForCode() {
				t.Error("login should be waiting for the code")
			}
			<-gotCode
			_, _ = w.Write([]byte(`{"ok":true,"elapsed_s":30}`))
		case "/login/code":
			var b map[string]string
			_ = json.NewDecoder(r.Body).Decode(&b)
			gotCode <- b["code"]
			_, _ = w.Write([]byte(`{"ok":true}`))
		}
	}))
	defer srv.Close()
	dir := t.TempDir()
	l = New(Options{SecretsDir: dir, Settings: testSites, Sidecar: srv.URL, Client: srv.Client(), PushHintAfter: time.Hour,
		Notify: func(s string) error { mu.Lock(); notes = append(notes, s); mu.Unlock(); return nil }})
	writeCreds(t, dir, "uwaterloo")
	done := make(chan Result)
	go func() { r, _ := l.Login(context.Background(), "uwaterloo-learn"); done <- r }()
	for !l.WaitingForCode() {
		time.Sleep(time.Millisecond)
	}
	if msg := l.SubmitCode(context.Background(), "123456"); msg != "entering the code" {
		t.Fatal(msg)
	}
	if r := <-done; !r.OK {
		t.Fatal(r)
	}
	if l.WaitingForCode() {
		t.Fatal("a finished login is not waiting for a code")
	}
	mu.Lock()
	defer mu.Unlock()
	want := []string{"📱 Duo texted you a passcode to log neo into learn.uwaterloo.ca. Send me the code within 4 minutes.", "🔐 logged into learn.uwaterloo.ca."}
	if !reflect.DeepEqual(notes, want) {
		t.Fatal(notes)
	}
}

func TestCodeWithNoLoginWaiting(t *testing.T) {
	l, _ := newLogin(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(409)
		_, _ = w.Write([]byte(`{"error":"no login is waiting for a passcode"}`))
	}, nil)
	if msg := l.SubmitCode(context.Background(), "123456"); msg != "could not pass the code on: no login is waiting for a passcode" {
		t.Fatal(msg)
	}
}

func TestAutoLoginsSharingAFailedAttemptTellHanzOnce(t *testing.T) {
	release := make(chan struct{})
	var mu sync.Mutex
	var notes []string
	l, dir := newLogin(t, func(w http.ResponseWriter, r *http.Request) {
		<-release
		w.WriteHeader(500)
		_, _ = w.Write([]byte(`{"ok":false,"error":"timed out"}`))
	}, func(s string) error { mu.Lock(); notes = append(notes, s); mu.Unlock(); return nil })
	writeCreds(t, dir, "uwaterloo")
	var wg sync.WaitGroup
	for range 3 {
		wg.Add(1)
		go func() { defer wg.Done(); _, _ = l.AutoLogin(context.Background(), "uwaterloo") }()
	}
	time.Sleep(50 * time.Millisecond)
	close(release)
	wg.Wait()
	mu.Lock()
	defer mu.Unlock()
	if len(notes) != 1 {
		t.Fatalf("notices = %q", notes)
	}
}

func TestOutOfOrderCodeSentDoesNotLeakWaitingForCode(t *testing.T) {
	var notes []string
	l, dir := newLogin(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"ok":true,"elapsed_s":1}`))
	}, func(s string) error { notes = append(notes, s); return nil })
	writeCreds(t, dir, "uwaterloo")

	// Before any login starts (siteIdle): CodeSent must be ignored.
	l.CodeSent("learn.uwaterloo.ca")
	if l.WaitingForCode() || len(notes) != 0 {
		t.Fatalf("idle CodeSent leaked: waiting=%v notes=%v", l.WaitingForCode(), notes)
	}

	// After a login finishes (back in siteIdle): late CodeSent must be ignored.
	if r, err := l.Login(context.Background(), "uwaterloo-learn"); err != nil || !r.OK {
		t.Fatal(r, err)
	}
	l.CodeSent("learn.uwaterloo.ca")
	if l.WaitingForCode() || len(notes) != 0 {
		t.Fatalf("post-login CodeSent leaked: waiting=%v notes=%v", l.WaitingForCode(), notes)
	}
}
