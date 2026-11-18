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

	"github.com/hanzpo/neopoke/apps/agent/internal/tasks"
)

type fakePane struct {
	mu     sync.Mutex
	screen string
	typed  []string
	size   [2]int
	out    chan []byte
	closed bool
}

func (f *fakePane) OpenTerm(context.Context, string) (tasks.TermStream, error) { return f, nil }
func (f *fakePane) Read(ctx context.Context) ([]byte, error) {
	select {
	case b := <-f.out:
		return b, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
func (f *fakePane) CaptureVT(context.Context) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.screen, nil
}
func (f *fakePane) Type(_ context.Context, text string) error {
	f.mu.Lock()
	f.typed = append(f.typed, text)
	f.mu.Unlock()
	f.out <- []byte(text)
	return nil
}
func (f *fakePane) Resize(_ context.Context, c, r int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.size = [2]int{c, r}
	return nil
}
func (f *fakePane) Close() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed = true
}

func TestTermSendsScreenThenStreamsAndTypes(t *testing.T) {
	pane := &fakePane{screen: "\x1b[1mhello\x1b[0m $ ", out: make(chan []byte, 8)}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { serveTerm(w, r, pane, "b") }))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http"), &websocket.DialOptions{Subprotocols: []string{"bearer", "x"}})
	if err != nil {
		t.Fatal(err)
	}
	typ, b, err := ws.Read(ctx)
	var m map[string]string
	json.Unmarshal(b, &m)
	if err != nil || typ != websocket.MessageText || m["t"] != "screen" || m["vt"] != "\x1b[1mhello\x1b[0m $ " {
		t.Fatalf("%v %v %q", err, typ, b)
	}
	ws.Write(ctx, websocket.MessageText, []byte(`{"t":"resize","cols":120,"rows":40}`))
	ws.Write(ctx, websocket.MessageText, []byte(`{"t":"input","data":"ls\r"}`))
	typ, b, err = ws.Read(ctx)
	if err != nil || typ != websocket.MessageBinary || string(b) != "ls\r" {
		t.Fatalf("%v %v %q", err, typ, b)
	}
	ws.Close(websocket.StatusNormalClosure, "")
	pane.mu.Lock()
	defer pane.mu.Unlock()
	if pane.size != [2]int{120, 40} || len(pane.typed) != 1 {
		t.Fatalf("%v %v", pane.size, pane.typed)
	}
}
