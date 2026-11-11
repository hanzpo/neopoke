package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
)

type fakePane struct {
	mu      sync.Mutex
	screen  string
	typed   []string
	size    [2]int
	samples int
}

func (f *fakePane) CaptureVT(string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.samples++
	return f.screen, nil
}
func (f *fakePane) Type(_, text string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.typed = append(f.typed, text)
	f.screen += text
	return nil
}
func (f *fakePane) Resize(_ string, c, r int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.size = [2]int{c, r}
	return nil
}

func TestTermStreamsChangesAndTypes(t *testing.T) {
	pane := &fakePane{screen: "\x1b[1mhello\x1b[0m $ "}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { serveTerm(w, r, pane, "b") }))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http"), &websocket.DialOptions{Subprotocols: []string{"bearer", "x"}})
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	read := func() map[string]string {
		_, b, err := ws.Read(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]string
		json.Unmarshal(b, &m)
		return m
	}
	if m := read(); m["vt"] != "\x1b[1mhello\x1b[0m $ " {
		t.Fatalf("%v", m)
	}
	ws.Write(ctx, websocket.MessageText, []byte(`{"t":"resize","cols":120,"rows":40}`))
	ws.Write(ctx, websocket.MessageText, []byte(`{"t":"input","data":"ls\r"}`))
	if m := read(); !strings.HasSuffix(m["vt"], "ls\r") {
		t.Fatalf("%v", m)
	}
	pane.mu.Lock()
	defer pane.mu.Unlock()
	if pane.size != [2]int{120, 40} || len(pane.typed) != 1 {
		t.Fatalf("%v %v", pane.size, pane.typed)
	}
}
