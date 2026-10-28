package sites

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestStatusTracksAttemptsAndSessions(t *testing.T) {
	ok := true
	l, dir := newLogin(t, func(w http.ResponseWriter, r *http.Request) {
		if ok {
			_, _ = w.Write([]byte(`{"ok":true,"elapsed_s":3}`))
			return
		}
		w.WriteHeader(502)
		_, _ = w.Write([]byte(`{"ok":false,"error":"the site rejected the credentials"}`))
	}, nil)
	writeCreds(t, dir, "uwaterloo")
	st := l.Status()
	if len(st) != 2 || st[0].Site != "uwaterloo" || !st[1].Credentials || st[0].Last != nil || st[0].Session != nil || st[0].Running != nil {
		t.Fatalf("%+v", st)
	}
	if _, err := l.Login(context.Background(), "uwaterloo"); err != nil {
		t.Fatal(err)
	}
	s := l.Status()[0]
	if s.Last == nil || !s.Last.OK || !s.Last.Asked || s.Session == nil || !s.Session.LoggedIn || s.Session.How != "login" {
		t.Fatalf("%+v %+v", s.Last, s.Session)
	}

	ok = false
	if _, err := l.AutoLogin(context.Background(), "learn.uwaterloo.ca"); err != nil {
		t.Fatal(err)
	}
	s = l.Status()[1]
	if s.Last == nil || s.Last.OK || s.Last.Asked || s.Last.Message != "login to learn.uwaterloo.ca failed: the site rejected the credentials" {
		t.Fatalf("%+v", s.Last)
	}
	if s.Session == nil || s.Session.LoggedIn || s.PausedUntil == nil || s.PauseReason == "" {
		t.Fatalf("%+v", s)
	}
	b, _ := json.Marshal(s)
	for _, k := range []string{`"site":"uwaterloo-learn"`, `"running":null`, `"waitingForCode":false`, `"pausedUntil":"`} {
		if !strings.Contains(string(b), k) {
			t.Fatalf("%s missing %s", b, k)
		}
	}
}

func TestStatusShowsARunningLoginWaitingForTheCode(t *testing.T) {
	var l *Login
	release := make(chan struct{})
	var mu sync.Mutex
	var notes []string
	l, dir := newLogin(t, func(w http.ResponseWriter, r *http.Request) {
		l.CodeSent("learn.uwaterloo.ca")
		<-release
		_, _ = w.Write([]byte(`{"ok":true}`))
	}, func(s string) error { mu.Lock(); notes = append(notes, s); mu.Unlock(); return nil })
	l.codeLink = "https://agents.test/?view=logins"
	writeCreds(t, dir, "uwaterloo")
	if !l.Start("uwaterloo-learn") || l.Start("nope") {
		t.Fatal("Start")
	}
	deadline := time.Now().Add(5 * time.Second)
	for !l.Status()[1].WaitingForCode {
		if time.Now().After(deadline) {
			t.Fatal("never waited for the code")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if s := l.Status()[1]; s.Running == nil {
		t.Fatalf("%+v", s)
	}
	mu.Lock()
	first := append([]string(nil), notes...)
	mu.Unlock()
	if len(first) != 1 || !strings.Contains(first[0], "[enter it on the board](https://agents.test/?view=logins)") {
		t.Fatal(first)
	}
	close(release)
	for l.Status()[1].Running != nil {
		time.Sleep(5 * time.Millisecond)
	}
	if s := l.Status()[1]; s.WaitingForCode || s.Last == nil || !s.Last.OK {
		t.Fatalf("%+v", s)
	}
}

func TestCheckProbesTheLoginURL(t *testing.T) {
	answer := `{"ok":true}`
	status := 200
	l, _ := newLogin(t, func(w http.ResponseWriter, r *http.Request) {
		var b map[string]string
		_ = json.NewDecoder(r.Body).Decode(&b)
		if r.URL.Path != "/session" || b["url"] != "https://learn.uwaterloo.ca/d2l/login" {
			t.Errorf("%s %v", r.URL.Path, b)
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(answer))
	}, nil)
	s, err := l.Check(context.Background(), "uwaterloo-learn")
	if err != nil || s.Session == nil || !s.Session.LoggedIn || s.Session.How != "check" {
		t.Fatal(s, err)
	}
	answer = `{"ok":false}`
	if s, _ = l.Check(context.Background(), "learn.uwaterloo.ca"); s.Session.LoggedIn {
		t.Fatal(s)
	}
	status, answer = 409, `{"error":"busy"}`
	if _, err := l.Check(context.Background(), "uwaterloo-learn"); !errors.Is(err, ErrBusy) {
		t.Fatal(err)
	}
	if _, err := l.Check(context.Background(), "nope"); err == nil {
		t.Fatal("unknown site")
	}
}

func TestLiveNamesTheSiteAndShotPassesThrough(t *testing.T) {
	shot := []byte{0xff, 0xd8, 0xff}
	haveShot := true
	l, _ := newLogin(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/login/status":
			_, _ = w.Write([]byte(`{"login":{"running":true,"phase":"code","url":"https://uwaterloo.ca/login","steps":[]}}`))
		case "/login/shot":
			if !haveShot {
				w.WriteHeader(404)
				return
			}
			_, _ = w.Write(shot)
		}
	}, nil)
	live, err := l.Live(context.Background())
	if err != nil || live["site"] != "uwaterloo" || live["phase"] != "code" {
		t.Fatal(live, err)
	}
	got, err := l.Shot(context.Background())
	if err != nil || string(got) != string(shot) {
		t.Fatal(got, err)
	}
	haveShot = false
	if got, err := l.Shot(context.Background()); got != nil || err != nil {
		t.Fatal(got, err)
	}
}

func TestLiveBeforeAnyLogin(t *testing.T) {
	l, _ := newLogin(t, func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(`{"login":null}`)) }, nil)
	if live, err := l.Live(context.Background()); live != nil || err != nil {
		t.Fatal(live, err)
	}
}

func TestEnterCodeErrors(t *testing.T) {
	l, _ := newLogin(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(409)
		_, _ = w.Write([]byte(`{"error":"no login is waiting for a passcode"}`))
	}, nil)
	if err := l.EnterCode(context.Background(), "123456"); err == nil || err.Error() != "no login is waiting for a passcode" {
		t.Fatal(err)
	}
}
