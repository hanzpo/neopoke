package daemon

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/hanzpo/neopoke/apps/agent/internal/cdp"
	"github.com/hanzpo/neopoke/apps/agent/internal/db"
	"github.com/hanzpo/neopoke/apps/agent/internal/jobs"
)

// TestBrowserTakeover drives a real headless Chrome (CHROME=path) through the board:
// open a tab, watch its frames, type into a field and read it back.
func TestBrowserTakeover(t *testing.T) {
	bin := os.Getenv("CHROME")
	if bin == "" {
		t.Skip("set CHROME to a headless Chrome to run")
	}
	dir := t.TempDir()
	cmd := exec.Command(bin, "--headless=new", "--remote-debugging-port=9333", "--user-data-dir="+dir, "--window-size=800,600", "about:blank")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cmd.Process.Kill(); cmd.Wait() })
	chrome := cdp.New("http://127.0.0.1:9333")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	for i := 0; ; i++ {
		if _, err := chrome.Tabs(ctx); err == nil {
			break
		} else if i > 50 {
			t.Fatal(err)
		}
		time.Sleep(100 * time.Millisecond)
	}
	b := NewBrowsers(chrome)
	srv := httptest.NewServer(NewBoard(BoardDeps{
		Store: newTaskStore(t), Runner: &fakeRunner{}, Durable: &fakeDurable{}, Verifier: fakeVerifier{},
		DefaultRoom: func() string { return "!r" }, Audit: func(map[string]any) {}, Browsers: b,
	}))
	defer srv.Close()
	c := client{t, srv.URL}
	auth := map[string]string{"authorization": "Bearer good"}
	page := `data:text/html,<input id=q autofocus style="width:300px;height:40px">`
	res, body := c.do("POST", "/api/browser/tabs", auth, map[string]any{"url": page})
	if res.StatusCode != 200 {
		t.Fatalf("%d %s", res.StatusCode, body)
	}
	var tab cdp.Tab
	json.Unmarshal(body, &tab)

	req, _ := http.NewRequestWithContext(ctx, "GET", srv.URL+"/api/browser/tabs/"+tab.ID+"/live", nil)
	req.Header.Set("authorization", "Bearer good")
	live, err := http.DefaultClient.Do(req)
	if err != nil || live.StatusCode != 200 {
		t.Fatalf("live: %v %v", err, live)
	}
	defer live.Body.Close()
	frames := make(chan frameMsg, 4)
	go func() {
		sc := bufio.NewScanner(live.Body)
		sc.Buffer(make([]byte, 1<<20), 8<<20)
		for sc.Scan() {
			var f frameMsg
			if line, ok := strings.CutPrefix(sc.Text(), "data: "); ok && json.Unmarshal([]byte(line), &f) == nil && f.Type == "frame" {
				frames <- f
			}
		}
	}()
	select {
	case f := <-frames:
		if f.W < 100 || len(f.Data) < 100 {
			t.Fatalf("frame %v x %v, %d bytes", f.W, f.H, len(f.Data))
		}
	case <-ctx.Done():
		t.Fatal("no frame")
	}
	for _, in := range []Input{{Kind: "down", X: 20, Y: 20}, {Kind: "up", X: 20, Y: 20}, {Kind: "text", Text: "hello"}, {Kind: "key", Key: "Backspace", Code: "Backspace"}} {
		if res, body := c.do("POST", "/api/browser/tabs/"+tab.ID+"/input", auth, in); res.StatusCode != 200 {
			t.Fatalf("%v: %d %s", in, res.StatusCode, body)
		}
	}
	conn, err := chrome.Attach(ctx, tab.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	var v string
	var where string
	conn.Eval(ctx, "location.href", &where)
	t.Log("tab at", where)
	if err := conn.Eval(ctx, "document.getElementById('q').value", &v); err != nil || v != "hell" {
		t.Fatalf("value %q, %v", v, err)
	}
	if !b.HanzHas(tab.ID) || b.Hold(tab.ID, "job:1", "") {
		t.Fatal("an agent took a tab Hanz is driving")
	}
	_, body = c.do("GET", "/api/browser/tabs", auth, nil)
	if !strings.Contains(string(body), `"by":"hanz"`) {
		t.Fatalf("tabs %s", body)
	}
	if res, _ := c.do("POST", "/api/browser/tabs/"+tab.ID+"/close", auth, nil); res.StatusCode != 200 {
		t.Fatal("close")
	}
}

func TestWithScheme(t *testing.T) {
	for in, want := range map[string]string{
		"": "about:blank", "example.com": "https://example.com", "localhost:3000": "https://localhost:3000",
		"https://a.b/c": "https://a.b/c", "data:text/html,x": "data:text/html,x", "about:blank": "about:blank",
	} {
		if got := withScheme(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

func TestJobRoutes(t *testing.T) {
	sqlDB, err := db.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sqlDB.Close() })
	st, err := jobs.Open(sqlDB)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(NewBoard(BoardDeps{
		Store: newTaskStore(t), Runner: &fakeRunner{}, Durable: &fakeDurable{}, Verifier: fakeVerifier{},
		DefaultRoom: func() string { return "!r" }, Audit: func(map[string]any) {}, Jobs: st,
	}))
	defer srv.Close()
	c := client{t, srv.URL}
	auth := map[string]string{"authorization": "Bearer good"}
	res, body := c.do("POST", "/api/jobs", auth, map[string]any{"url": "https://jobs.lever.co/stripe/1", "title": "SWE Intern"})
	if res.StatusCode != 200 || !strings.Contains(string(body), `"company":"Stripe"`) {
		t.Fatalf("%d %s", res.StatusCode, body)
	}
	if res, body := c.do("POST", "/api/jobs/1/stage", auth, map[string]any{"stage": "offer"}); res.StatusCode != 409 || !strings.Contains(string(body), `"stage":"saved"`) {
		t.Fatalf("jumped to offer: %d %s", res.StatusCode, body)
	}
	if res, _ := c.do("POST", "/api/jobs/1/stage", auth, map[string]any{"stage": "applied"}); res.StatusCode != 200 {
		t.Fatal("apply")
	}
	if res, _ := c.do("POST", "/api/jobs/1/fill", auth, nil); res.StatusCode != 400 {
		t.Fatal("filled with no browser")
	}
	_, body = c.do("GET", "/api/jobs/1", auth, nil)
	if !strings.Contains(string(body), `"to":"applied"`) || !strings.Contains(string(body), `"applied_at":"20`) {
		t.Fatalf("%s", body)
	}
	res, body = c.do("POST", "/api/jobs/profile", auth, map[string]any{"profile": map[string]string{"email": "h@x.ca"}, "files": map[string]any{"resume": map[string]string{"name": "r.pdf", "type": "application/pdf", "data": "JVBERi0="}}})
	if res.StatusCode != 200 || strings.Contains(string(body), "JVBERi0") {
		t.Fatalf("profile leaked or failed: %d %s", res.StatusCode, body)
	}
	if res, _ := c.do("GET", "/api/jobs/9", auth, nil); res.StatusCode != 404 {
		t.Fatal("missing job")
	}
}
