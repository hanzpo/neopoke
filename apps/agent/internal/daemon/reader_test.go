package daemon

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestReaderProxiesMiniflux(t *testing.T) {
	var got struct{ method, path, query, user, pw, body string }
	mf := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got.method, got.path, got.query = r.Method, r.URL.Path, r.URL.RawQuery
		got.user, got.pw, _ = r.BasicAuth()
		b, _ := io.ReadAll(r.Body)
		got.body = string(b)
		if r.URL.Path == "/v1/feeds/9" {
			w.WriteHeader(404)
			w.Write([]byte(`{"error_message":"feed not found"}`))
			return
		}
		w.Header().Set("content-type", "application/json")
		w.Write([]byte(`{"total":0,"entries":[]}`))
	}))
	defer mf.Close()
	env := filepath.Join(t.TempDir(), "miniflux.env")
	srv := httptest.NewServer(NewBoard(BoardDeps{
		Store: newTaskStore(t), Runner: &fakeRunner{}, Durable: &fakeDurable{}, Verifier: fakeVerifier{},
		DefaultRoom: func() string { return "!r" }, Audit: func(map[string]any) {},
		Reader: NewReader(mf.URL, env),
	}))
	defer srv.Close()
	c := client{t, srv.URL}
	auth := map[string]string{"authorization": "Bearer good"}

	if res, _ := c.do("GET", "/api/reader/entries", auth, nil); res.StatusCode != 404 {
		t.Fatal("not set up", res.StatusCode)
	}
	os.WriteFile(env, []byte("POSTGRES_PASSWORD=x\nMINIFLUX_PASSWORD=pw\n"), 0o600)
	if res, _ := c.do("GET", "/api/reader/entries?status=unread&limit=5", nil, nil); res.StatusCode != 401 {
		t.Fatal("unauthenticated", res.StatusCode)
	}
	res, body := c.do("GET", "/api/reader/entries?status=unread&limit=5", auth, nil)
	if res.StatusCode != 200 || string(body) != `{"total":0,"entries":[]}` {
		t.Fatalf("%d %s", res.StatusCode, body)
	}
	if got.path != "/v1/entries" || got.query != "status=unread&limit=5" || got.user != "hanz" || got.pw != "pw" {
		t.Fatalf("%+v", got)
	}
	c.do("PUT", "/api/reader/entries", auth, map[string]any{"entry_ids": []int{1}, "status": "read"})
	if got.method != "PUT" || got.body != `{"entry_ids":[1],"status":"read"}` {
		t.Fatalf("%+v", got)
	}
	res, body = c.do("DELETE", "/api/reader/feeds/9", auth, nil)
	if res.StatusCode != 404 || !strings.Contains(string(body), `"error":"feed not found"`) {
		t.Fatalf("%d %s", res.StatusCode, body)
	}
}

func TestReaderStreamsWholeListToSlowBrowser(t *testing.T) {
	defer func(d time.Duration) { readerHeaderTimeout = d }(readerHeaderTimeout)
	readerHeaderTimeout = 200 * time.Millisecond
	list := bytes.Repeat([]byte("x"), 4<<20)
	var zipped bytes.Buffer
	zw := gzip.NewWriter(&zipped)
	zw.Write(list)
	zw.Close()
	mf := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("accept-encoding") == "gzip" {
			w.Header().Set("content-encoding", "gzip")
			w.Write(zipped.Bytes())
			return
		}
		w.Write(list)
	}))
	defer mf.Close()
	env := filepath.Join(t.TempDir(), "miniflux.env")
	os.WriteFile(env, []byte("MINIFLUX_PASSWORD=pw\n"), 0o600)
	srv := httptest.NewServer(NewBoard(BoardDeps{
		Store: newTaskStore(t), Runner: &fakeRunner{}, Durable: &fakeDurable{}, Verifier: fakeVerifier{},
		DefaultRoom: func() string { return "!r" }, Audit: func(map[string]any) {},
		Reader: NewReader(mf.URL, env),
	}))
	defer srv.Close()

	get := func(encoding string) (*http.Response, []byte) {
		req, _ := http.NewRequest("GET", srv.URL+"/api/reader/entries", nil)
		req.Header.Set("authorization", "Bearer good")
		req.Header.Set("accept-encoding", encoding)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var got []byte
		buf := make([]byte, 64<<10)
		for {
			time.Sleep(10 * time.Millisecond)
			n, err := res.Body.Read(buf)
			got = append(got, buf[:n]...)
			if err != nil {
				return res, got
			}
		}
	}
	if res, got := get("identity"); res.StatusCode != 200 || !bytes.Equal(got, list) {
		t.Fatalf("slow browser got %d of %d bytes", len(got), len(list))
	}
	res, got := get("gzip")
	if res.Header.Get("content-encoding") != "gzip" || !bytes.Equal(got, zipped.Bytes()) {
		t.Fatalf("compressed list: %q, %d of %d bytes", res.Header.Get("content-encoding"), len(got), zipped.Len())
	}
}
