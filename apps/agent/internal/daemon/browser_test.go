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

	"github.com/coder/websocket"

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
	page := `data:text/html,<input id=q style="width:300px;height:40px">`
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
	var list []browserTab
	json.Unmarshal(body, &list)
	for _, x := range list {
		if x.Yours != (x.ID == tab.ID) {
			t.Fatalf("%s (%s) yours=%v", x.ID, x.URL, x.Yours)
		}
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

func TestBrowserLiveSocket(t *testing.T) {
	bin := os.Getenv("CHROME")
	if bin == "" {
		t.Skip("set CHROME to a headless Chrome to run")
	}
	cmd := exec.Command(bin, "--headless=new", "--remote-debugging-port=9336", "--user-data-dir="+t.TempDir(), "about:blank")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cmd.Process.Kill(); cmd.Wait() })
	chrome := cdp.New("http://127.0.0.1:9336")
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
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
	page := `data:text/html,<a href="data:text/html,second">next</a><input id=q style="width:300px;height:40px"><input id=f type=file><button id=al onclick="alert('hi')">a</button>`
	_, body := c.do("POST", "/api/browser/tabs", auth, map[string]any{"url": page})
	var tab cdp.Tab
	json.Unmarshal(body, &tab)
	time.Sleep(500 * time.Millisecond)

	ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http")+"/api/browser/tabs/"+tab.ID+"/ws", &websocket.DialOptions{Subprotocols: []string{"bearer", "good"}})
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	msgs := make(chan map[string]any, 64)
	go func() {
		for {
			_, data, err := ws.Read(ctx)
			if err != nil {
				close(msgs)
				return
			}
			var m map[string]any
			json.Unmarshal(data, &m)
			if m["t"] == "frame" && len(msgs) > 8 {
				continue
			}
			msgs <- m
		}
	}()
	send := func(m map[string]any) {
		b, _ := json.Marshal(m)
		if err := ws.Write(ctx, websocket.MessageText, b); err != nil {
			t.Fatal(err)
		}
	}
	wait := func(kind string) map[string]any {
		for {
			select {
			case m, ok := <-msgs:
				if !ok {
					t.Fatalf("closed waiting for %s", kind)
				}
				if m["t"] == "error" {
					t.Fatalf("error: %v", m["error"])
				}
				if m["t"] == kind {
					return m
				}
				if m["t"] != "frame" {
					t.Logf("skipped %v while waiting for %s", m, kind)
				}
			case <-ctx.Done():
				t.Fatalf("no %s", kind)
			}
		}
	}
	send(map[string]any{"t": "view", "w": 900, "h": 600, "dpr": 2})
	if f := wait("frame"); f["w"].(float64) != 900 {
		t.Fatalf("frame width %v", f["w"])
	}
	conn, _ := chrome.Attach(ctx, tab.ID)
	defer conn.Close()
	var box struct{ X, Y float64 }
	conn.Eval(ctx, `(() => { const r = q.getBoundingClientRect(); return {x: r.x + 10, y: r.y + 10}; })()`, &box)
	send(map[string]any{"t": "mouse", "type": "down", "x": box.X, "y": box.Y, "clicks": 1})
	send(map[string]any{"t": "mouse", "type": "up", "x": box.X, "y": box.Y, "clicks": 1})
	for _, ch := range "hello" {
		s := string(ch)
		send(map[string]any{"t": "key", "type": "down", "key": s, "code": "Key" + strings.ToUpper(s), "keyCode": int(strings.ToUpper(s)[0]), "text": s})
		send(map[string]any{"t": "key", "type": "up", "key": s, "code": "Key" + strings.ToUpper(s), "keyCode": int(strings.ToUpper(s)[0])})
	}
	// Drag across what was typed to select part of it.
	var ends struct{ L, R, Y float64 }
	conn.Eval(ctx, `(() => { const r = q.getBoundingClientRect(); return {l: r.x + 2, r: r.x + 60, y: r.y + r.height / 2}; })()`, &ends)
	send(map[string]any{"t": "mouse", "type": "down", "x": ends.L, "y": ends.Y, "clicks": 1})
	for x := ends.L; x <= ends.R; x += 10 {
		send(map[string]any{"t": "mouse", "type": "move", "x": x, "y": ends.Y, "button": "left"})
	}
	send(map[string]any{"t": "mouse", "type": "up", "x": ends.R, "y": ends.Y, "clicks": 1})
	send(map[string]any{"t": "copy"})
	if got := wait("copied"); got["text"] == "" {
		t.Fatal("dragging selected nothing")
	}
	send(map[string]any{"t": "key", "type": "down", "key": "a", "code": "KeyA", "keyCode": 65, "mods": 4})
	send(map[string]any{"t": "key", "type": "up", "key": "a", "code": "KeyA", "keyCode": 65, "mods": 4})
	send(map[string]any{"t": "copy"})
	if got := wait("copied"); got["text"] != "hello" {
		t.Fatalf("copied %q (typing or ⌘A failed)", got["text"])
	}
	conn.Eval(ctx, `(() => { const r = f.getBoundingClientRect(); return {x: r.x + 5, y: r.y + 5}; })()`, &box)
	send(map[string]any{"t": "mouse", "type": "down", "x": box.X, "y": box.Y, "clicks": 1})
	send(map[string]any{"t": "mouse", "type": "up", "x": box.X, "y": box.Y, "clicks": 1})
	wait("files")
	send(map[string]any{"t": "files", "files": []map[string]string{{"name": "resume.pdf", "data": "JVBERi0="}}})
	var name string
	for i := 0; i < 20 && name == ""; i++ {
		time.Sleep(100 * time.Millisecond)
		conn.Eval(ctx, `f.files.length ? f.files[0].name : ""`, &name)
	}
	if name != "resume.pdf" {
		t.Fatalf("file %q", name)
	}
	conn.Eval(ctx, `(() => { const r = al.getBoundingClientRect(); return {x: r.x + 3, y: r.y + 3}; })()`, &box)
	send(map[string]any{"t": "mouse", "type": "down", "x": box.X, "y": box.Y, "clicks": 1})
	send(map[string]any{"t": "mouse", "type": "up", "x": box.X, "y": box.Y, "clicks": 1})
	if d := wait("dialog"); d["message"] != "hi" {
		t.Fatalf("dialog %v", d)
	}
	send(map[string]any{"t": "dialog", "accept": true})
	send(map[string]any{"t": "nav", "url": "data:text/html,<title>two</title>2"})
	for {
		n := wait("nav")
		t.Logf("nav %v", n)
		if n["title"] == "two" {
			if n["back"] != true {
				t.Fatalf("no back after navigating: %v", n)
			}
			break
		}
	}
	send(map[string]any{"t": "back"})
	for {
		if n := wait("nav"); n["title"] != "two" && n["forward"] == true {
			break
		}
	}
	if !b.HanzHas(tab.ID) {
		t.Fatal("input didn't mark the tab Hanz's")
	}
	send(map[string]any{"t": "nav", "url": "data:text/html,<title>tall</title><div style='height:5000px'>tall</div>"})
	for {
		if n := wait("nav"); n["title"] == "tall" {
			break
		}
	}
	time.Sleep(300 * time.Millisecond)
	for i := 0; i < 5; i++ {
		send(map[string]any{"t": "mouse", "type": "wheel", "x": 200, "y": 200, "dx": 0, "dy": 120})
	}
	var y float64
	for i := 0; i < 30 && y == 0; i++ {
		time.Sleep(100 * time.Millisecond)
		conn.Eval(ctx, "scrollY", &y)
	}
	if y < 100 {
		t.Fatalf("wheel didn't scroll: scrollY %v", y)
	}
}
