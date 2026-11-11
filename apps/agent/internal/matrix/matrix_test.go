package matrix

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

var ctx = context.Background()

// --- matrix-media.test.ts ---

func TestSendMediaUploadsThenSendsImageEvent(t *testing.T) {
	type hit struct{ url, body, ctype string }
	var mu sync.Mutex
	var seen []hit
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		seen = append(seen, hit{r.URL.RequestURI(), string(b), r.Header.Get("content-type")})
		mu.Unlock()
		w.Header().Set("content-type", "application/json")
		if strings.Contains(r.URL.Path, "/upload") {
			io.WriteString(w, `{"content_uri":"mxc://test/abc"}`)
		} else {
			io.WriteString(w, `{"event_id":"$event"}`)
		}
	}))
	defer srv.Close()
	mx := New(MatrixConfig{Homeserver: srv.URL, UserID: "@neo:test", AccessToken: "token"})
	id, err := mx.SendMedia(ctx, "!room:test", []byte("png"), MediaOptions{Name: "shot.png", Mime: "image/png", Caption: "Source: official"})
	if err != nil || id != "$event" {
		t.Fatalf("got %q %v", id, err)
	}
	if len(seen) != 2 {
		t.Fatalf("seen %d", len(seen))
	}
	if !strings.Contains(seen[0].url, "_matrix/media/v3/upload") || seen[0].ctype != "image/png" {
		t.Fatalf("upload %+v", seen[0])
	}
	var ev map[string]any
	json.Unmarshal([]byte(seen[1].body), &ev)
	if ev["msgtype"] != "m.image" || ev["url"] != "mxc://test/abc" || ev["org.matrix.msc1767.caption"] != "Source: official" {
		t.Fatalf("event %v", ev)
	}
	if !strings.Contains(seen[1].url, "/rooms/!room%3Atest/send/m.room.message/") {
		t.Fatalf("room id must be escaped like encodeURIComponent: %s", seen[1].url)
	}

	if _, err := mx.SendMedia(ctx, "!room:test", []byte("png"), MediaOptions{Name: "picture.png", Mime: "image/png"}); err != nil {
		t.Fatal(err)
	}
	var unc map[string]any
	json.Unmarshal([]byte(seen[3].body), &unc)
	if unc["body"] != "picture.png" {
		t.Fatal("Matrix keeps its required filename fallback")
	}
	if _, ok := unc["org.matrix.msc1767.caption"]; ok {
		t.Fatal("image-only delivery exposes no caption metadata")
	}
}

func TestImageEventsFromElement(t *testing.T) {
	mx := New(MatrixConfig{Homeserver: "http://127.0.0.1:1", UserID: "@neo:test", AccessToken: "token"})
	var got []*RoomMessage
	mx.OnMessage(func(m *RoomMessage) { got = append(got, m) })
	data := `{"rooms":{"join":{"!r":{"timeline":{"events":[
		{"type":"m.room.message","event_id":"$0","sender":"@hanz:test","content":{"msgtype":"m.image","body":"IMG_1.jpg","url":"mxc://hs/a","info":{"mimetype":"image/jpeg","size":1234}}},
		{"type":"m.room.message","event_id":"$1","sender":"@hanz:test","content":{"msgtype":"m.image","body":"what is this?","filename":"IMG_2.jpg","url":"mxc://hs/b"}},
		{"type":"m.room.message","event_id":"$2","sender":"@hanz:test","content":{"msgtype":"m.image","body":"encrypted, no url"}},
		{"type":"m.room.message","event_id":"$3","sender":"@neo:test","content":{"msgtype":"m.image","body":"mine","url":"mxc://hs/c"}},
		{"type":"m.room.message","event_id":"$4","sender":"@hanz:test","content":{"msgtype":"m.file","body":"notes.pdf","url":"mxc://hs/d"}}
	]}}}}}`
	var s syncResponse
	if err := json.Unmarshal([]byte(data), &s); err != nil {
		t.Fatal(err)
	}
	mx.handleJoined(&s)
	if len(got) != 2 {
		t.Fatalf("got %d", len(got))
	}
	if *got[0].Image != (ImageRef{URL: "mxc://hs/a", Mime: "image/jpeg", Size: 1234}) {
		t.Fatalf("image %+v", got[0].Image)
	}
	if got[0].Body != "" {
		t.Fatal("a bare file name is not a caption")
	}
	if got[1].Body != "what is this?" || got[1].Image.Size != 0 || got[1].Image.Mime != "" {
		t.Fatalf("second %+v %+v", got[1], got[1].Image)
	}
	if ImageCaption(map[string]any{"body": "x.png", "filename": "x.png"}) != "" {
		t.Fatal("caption")
	}
}

func TestDownloadFallsBackToLegacy(t *testing.T) {
	var mu sync.Mutex
	var urls []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		urls = append(urls, r.URL.RequestURI())
		mu.Unlock()
		if strings.HasPrefix(r.URL.Path, "/_matrix/client/v1/") {
			w.WriteHeader(404)
			return
		}
		w.Write([]byte("picture bytes"))
	}))
	defer srv.Close()
	mx := New(MatrixConfig{Homeserver: srv.URL, UserID: "@neo:test", AccessToken: "token"})
	b, err := mx.Download(ctx, "mxc://hs/abc", 1024)
	if err != nil || string(b) != "picture bytes" {
		t.Fatalf("%q %v", b, err)
	}
	if strings.Join(urls, " ") != "/_matrix/client/v1/media/download/hs/abc /_matrix/media/v3/download/hs/abc" {
		t.Fatalf("urls %v", urls)
	}
	if _, err := mx.Download(ctx, "mxc://hs/abc", 4); err == nil || !strings.Contains(err.Error(), "too large") {
		t.Fatalf("want too large, got %v", err)
	}
	if _, err := mx.Download(ctx, "https://evil/x", 1024); err == nil || !strings.Contains(err.Error(), "not an mxc url") {
		t.Fatalf("want not an mxc url, got %v", err)
	}
}

// --- matrix-retry.test.ts ---

// fakeHomeserver answers with a scripted sequence of statuses, then 200s.
func fakeHomeserver(t *testing.T, statuses []int) (*Client, func() int) {
	var mu sync.Mutex
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		status := 200
		if hits < len(statuses) {
			status = statuses[hits]
		}
		hits++
		mu.Unlock()
		w.Header().Set("content-type", "application/json")
		w.WriteHeader(status)
		switch {
		case status == 429:
			io.WriteString(w, `{"errcode":"M_LIMIT_EXCEEDED","retry_after_ms":1}`)
		case status >= 400:
			io.WriteString(w, `{"errcode":"M_FORBIDDEN","error":"nope"}`)
		default:
			io.WriteString(w, `{"event_id":"$ok"}`)
		}
	}))
	t.Cleanup(srv.Close)
	c := New(MatrixConfig{Homeserver: srv.URL, UserID: "@neo:test", AccessToken: "t", RetryBaseMs: 1})
	return c, func() int { mu.Lock(); defer mu.Unlock(); return hits }
}

func TestRateLimitIsWaitedOut(t *testing.T) {
	c, hits := fakeHomeserver(t, []int{429, 200})
	if id, err := c.SendText(ctx, "!room:test", "hi"); err != nil || id != "$ok" {
		t.Fatalf("%q %v", id, err)
	}
	if hits() != 2 {
		t.Fatal("should have retried once after the 429")
	}
}

func TestServerErrorIsRetried(t *testing.T) {
	c, hits := fakeHomeserver(t, []int{502, 200})
	if id, err := c.SendText(ctx, "!room:test", "hi"); err != nil || id != "$ok" {
		t.Fatalf("%q %v", id, err)
	}
	if hits() != 2 {
		t.Fatal("hits")
	}
}

func TestClientErrorIsNotRetried(t *testing.T) {
	c, hits := fakeHomeserver(t, []int{403})
	_, err := c.SendText(ctx, "!room:test", "hi")
	if err == nil || !strings.Contains(err.Error(), "403") {
		t.Fatalf("err %v", err)
	}
	if hits() != 1 {
		t.Fatal("4xx other than 429 must not be retried")
	}
}

func TestUnreachableHomeserverFailsAfterRetries(t *testing.T) {
	// Nothing is listening on this port, so every attempt is a connection error.
	c := New(MatrixConfig{Homeserver: "http://127.0.0.1:9", UserID: "@neo:test", AccessToken: "t", RetryBaseMs: 1})
	_, err := c.SendText(ctx, "!room:test", "hi")
	if err == nil || !strings.Contains(err.Error(), "failed after retries") {
		t.Fatalf("err %v", err)
	}
}

// --- added ---

func TestMdToHTMLMatchesTS(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "markdown.json"))
	if err != nil {
		t.Fatal(err)
	}
	var cases [][2]string
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		if got := MdToHTML(c[0]); got != c[1] {
			t.Errorf("MdToHTML(%q)\n got %q\nwant %q", c[0], got, c[1])
		}
	}
}

func TestSendTextBodyAndHTML(t *testing.T) {
	var body map[string]any
	var auth, method string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method, auth = r.Method, r.Header.Get("authorization")
		json.NewDecoder(r.Body).Decode(&body)
		io.WriteString(w, `{"event_id":"$e"}`)
	}))
	defer srv.Close()
	c := New(MatrixConfig{Homeserver: srv.URL + "/", UserID: "@neo:test", AccessToken: "tok"})
	if _, err := c.SendText(ctx, "!r:test", "**hi**"); err != nil {
		t.Fatal(err)
	}
	if method != "PUT" || auth != "Bearer tok" || body["msgtype"] != "m.text" || body["body"] != "**hi**" ||
		body["format"] != "org.matrix.custom.html" || body["formatted_body"] != "<strong>hi</strong>" {
		t.Fatalf("%s %s %v", method, auth, body)
	}
}

func TestRoomCallsAndBestEffort(t *testing.T) {
	type hit struct{ method, path, body string }
	var mu sync.Mutex
	var hits []hit
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		hits = append(hits, hit{r.Method, r.URL.EscapedPath(), string(b)})
		mu.Unlock()
		switch {
		case strings.HasSuffix(r.URL.Path, "/whoami"):
			io.WriteString(w, `{"user_id":"@neo:test"}`)
		case strings.Contains(r.URL.Path, "/join/"), strings.HasSuffix(r.URL.Path, "/createRoom"):
			io.WriteString(w, `{"room_id":"!new:test"}`)
		case strings.Contains(r.URL.Path, "/typing/"):
			w.WriteHeader(403) // best-effort: swallowed
			io.WriteString(w, `{}`)
		default:
			io.WriteString(w, `{}`)
		}
	}))
	defer srv.Close()
	c := New(MatrixConfig{Homeserver: srv.URL, UserID: "@neo:test", AccessToken: "t"})
	if who, err := c.Whoami(ctx); err != nil || who != "@neo:test" {
		t.Fatalf("%q %v", who, err)
	}
	if id, err := c.JoinRoom(ctx, "#room:test"); err != nil || id != "!new:test" {
		t.Fatalf("%q %v", id, err)
	}
	if id, err := c.CreateRoom(ctx, CreateRoomOptions{Name: "Inbox", Topic: "Email"}); err != nil || id != "!new:test" {
		t.Fatalf("%q %v", id, err)
	}
	c.SetTyping(ctx, "!r:test", true)
	c.SetTyping(ctx, "!r:test", false)
	c.MarkRead(ctx, "!r:test", "$ev")
	want := []hit{
		{"GET", "/_matrix/client/v3/account/whoami", ""},
		{"POST", "/_matrix/client/v3/join/%23room%3Atest", ""},
		{"POST", "/_matrix/client/v3/createRoom", `{"name":"Inbox","topic":"Email","invite":[],"is_direct":false,"preset":"trusted_private_chat"}`},
		{"PUT", "/_matrix/client/v3/rooms/!r%3Atest/typing/%40neo%3Atest", `{"timeout":30000,"typing":true}`},
		{"PUT", "/_matrix/client/v3/rooms/!r%3Atest/typing/%40neo%3Atest", `{"typing":false}`},
		{"POST", "/_matrix/client/v3/rooms/!r%3Atest/receipt/m.read/%24ev", `{}`},
	}
	if len(hits) != len(want) {
		t.Fatalf("hits %v", hits)
	}
	for i := range want {
		if hits[i] != want[i] {
			t.Errorf("hit %d: got %+v want %+v", i, hits[i], want[i])
		}
	}
}

func TestSyncLoopInvitesMessagesAndBackoff(t *testing.T) {
	var mu sync.Mutex
	var queries []string
	n := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		n++
		i := n
		queries = append(queries, r.URL.Query().Get("since")+"|"+r.URL.Query().Get("timeout"))
		mu.Unlock()
		if r.URL.Query().Get("filter") != Filter {
			t.Errorf("filter %q", r.URL.Query().Get("filter"))
		}
		switch i {
		case 1:
			w.WriteHeader(403) // first sync fails: back off and retry
			io.WriteString(w, `{}`)
		case 2:
			io.WriteString(w, `{"next_batch":"s1","rooms":{"invite":{"!inv:test":{"invite_state":{"events":[
				{"type":"m.room.member","state_key":"@neo:test","sender":"@hanz:test"}]}}},
				"join":{"!old:test":{"timeline":{"events":[{"type":"m.room.message","sender":"@hanz:test","content":{"msgtype":"m.text","body":"history"}}]}}}}}`)
		case 3:
			io.WriteString(w, `{"next_batch":"s2","rooms":{"join":{
				"!z:test":{"timeline":{"events":[
					{"type":"m.room.message","event_id":"$a","sender":"@hanz:test","origin_server_ts":42,"content":{"msgtype":"m.text","body":"first"}},
					{"type":"m.room.member","sender":"@hanz:test","content":{}},
					{"type":"m.room.message","event_id":"$b","sender":"@hanz:test","content":{"msgtype":"m.notice","body":"second"}}]}},
				"!a:test":{"timeline":{"events":[
					{"type":"m.room.encrypted","sender":"@hanz:test","content":{}},
					{"type":"m.room.message","event_id":"$c","sender":"@hanz:test","content":{"msgtype":"m.text","body":"third"}}]}}},
				"invite":{"!x:test":{"invite_state":{"events":[]}}}}}`)
		default:
			io.WriteString(w, `{"next_batch":"s3"}`)
		}
	}))
	defer srv.Close()
	c := New(MatrixConfig{Homeserver: srv.URL, UserID: "@neo:test", AccessToken: "t", RetryBaseMs: 1})
	c.syncBackoff = time.Millisecond
	var got []string
	var invites []string
	done := make(chan struct{})
	c.OnInvite(func(room, inviter string) { invites = append(invites, room+" "+inviter) })
	c.OnMessage(func(m *RoomMessage) {
		got = append(got, m.RoomID+" "+m.EventID+" "+m.Body)
		if m.EventID == "$a" && m.Ts != 42 {
			t.Errorf("ts %d", m.Ts)
		}
		if m.Encrypted != (m.RoomID == "!a:test") {
			t.Errorf("encrypted %+v", m)
		}
		if m.EventID == "$c" {
			c.Stop()
			close(done)
		}
	})
	go c.Start(ctx)
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("sync loop never delivered")
	}
	// The initial sync never replays history; rooms come in the server's order.
	if strings.Join(got, ",") != "!z:test $a first,!z:test $b second,!a:test $c third" {
		t.Fatalf("got %v", got)
	}
	if strings.Join(invites, ",") != "!inv:test @hanz:test,!x:test unknown" {
		t.Fatalf("invites %v", invites)
	}
	mu.Lock()
	defer mu.Unlock()
	if strings.Join(queries[:3], ",") != "|0,|0,s1|30000" {
		t.Fatalf("queries %v", queries)
	}
}

func TestLoadConfig(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "matrix.json"), []byte(`{"homeserver":"https://hs","userId":"@neo:hs","accessToken":"tok","deviceId":"D"}`), 0o600)
	t.Setenv("NEOPOKE_HOME", dir)
	t.Setenv("NEOPOKE_OWNERS", " @a:hs, ,@b:hs ")
	t.Setenv("NEOPOKE_WORKSPACE", "/ws")
	cfg, err := LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Home != dir || cfg.Matrix.UserID != "@neo:hs" || cfg.Matrix.AccessToken != "tok" || cfg.Matrix.DeviceID != "D" ||
		strings.Join(cfg.Owners, "|") != "@a:hs|@b:hs" || cfg.Workspace != "/ws" {
		t.Fatalf("%+v", cfg)
	}
	os.Unsetenv("NEOPOKE_OWNERS")
	os.Unsetenv("NEOPOKE_WORKSPACE")
	cfg, _ = LoadConfig()
	if strings.Join(cfg.Owners, "|") != "@hanz:hanzpo.com" || cfg.Workspace != filepath.Join(dir, "workspace") {
		t.Fatalf("defaults %+v", cfg)
	}
}

func TestResumedSyncHandlesMessagesSentWhileDownAndSavesPosition(t *testing.T) {
	var mu sync.Mutex
	var queries []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		since := r.URL.Query().Get("since")
		mu.Lock()
		queries = append(queries, since)
		mu.Unlock()
		switch since {
		case "gone":
			w.WriteHeader(400)
			io.WriteString(w, `{"errcode":"M_UNKNOWN"}`)
		case "saved":
			io.WriteString(w, `{"next_batch":"s9","rooms":{"join":{"!z:test":{"timeline":{"events":[
				{"type":"m.room.message","event_id":"$late","sender":"@hanz:test","content":{"msgtype":"m.text","body":"sent during the deploy"}}]}}}}}`)
		case "":
			io.WriteString(w, `{"next_batch":"fresh"}`)
		default:
			time.Sleep(20 * time.Millisecond)
			io.WriteString(w, `{"next_batch":"`+since+`"}`)
		}
	}))
	defer srv.Close()

	c := New(MatrixConfig{Homeserver: srv.URL, UserID: "@neo:test", AccessToken: "t", RetryBaseMs: 1})
	c.syncBackoff = time.Millisecond
	c.Resume("saved")
	saved := make(chan string, 10)
	c.OnSince(func(s string) { saved <- s })
	got := make(chan string, 1)
	c.OnMessage(func(m *RoomMessage) { got <- m.Body })
	go c.Start(ctx)
	select {
	case b := <-got:
		if b != "sent during the deploy" {
			t.Fatal(b)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the message sent while down was dropped")
	}
	if s := <-saved; s != "s9" {
		t.Fatalf("saved %q", s)
	}
	c.Stop()

	// A position the server no longer takes falls back to a fresh start.
	c2 := New(MatrixConfig{Homeserver: srv.URL, UserID: "@neo:test", AccessToken: "t", RetryBaseMs: 1})
	c2.syncBackoff = time.Millisecond
	c2.Resume("gone")
	fresh := make(chan string, 10)
	c2.OnSince(func(s string) { fresh <- s })
	go c2.Start(ctx)
	defer c2.Stop()
	select {
	case s := <-fresh:
		if s != "fresh" {
			t.Fatalf("got %q", s)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("stuck on a dead sync position")
	}
}
