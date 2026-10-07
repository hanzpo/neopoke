package textshim

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func setup(t *testing.T, mode string) (*httptest.Server, string) {
	bin, _ := filepath.Abs(filepath.Join("testdata", "fakepi.sh"))
	args := filepath.Join(t.TempDir(), "args")
	t.Setenv("FAKEPI_ARGS", args)
	t.Setenv("FAKEPI_MODE", mode)
	srv := httptest.NewServer(&Server{Model: "opencode-go/test", Bin: bin, Timeout: 200 * time.Millisecond})
	t.Cleanup(srv.Close)
	return srv, args
}

func post(t *testing.T, url, body string) (int, map[string]any) {
	res, err := http.Post(url, "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var out map[string]any
	json.NewDecoder(res.Body).Decode(&out)
	return res.StatusCode, out
}

func argv(t *testing.T, path string) []string {
	b, _ := os.ReadFile(path)
	parts := strings.Split(strings.TrimSuffix(string(b), "\n---\n"), "\n---\n")
	return parts
}

func TestHealthAndNotFound(t *testing.T) {
	srv, _ := setup(t, "")
	res, _ := http.Get(srv.URL + "/health")
	var h map[string]any
	json.NewDecoder(res.Body).Decode(&h)
	res.Body.Close()
	if res.StatusCode != 200 || h["ok"] != true || h["model"] != "opencode-go/test" || res.Header.Get("content-type") != "application/json" {
		t.Fatal(res.StatusCode, h)
	}
	for _, u := range []string{"/health?x=1", "/v1/models"} {
		if r, _ := http.Get(srv.URL + u); r.StatusCode != 404 {
			t.Fatal(u, r.StatusCode)
		}
	}
	if r, _ := http.Post(srv.URL+"/v1/chat/completions?x=1", "application/json", strings.NewReader("{}")); r.StatusCode != 404 {
		t.Fatal("the TS matched the raw url, query included")
	}
}

func TestCompletionRunsPi(t *testing.T) {
	srv, args := setup(t, "")
	code, out := post(t, srv.URL+"/v1/chat/completions", `{"model":"m-from-client","messages":[
		{"role":"system","content":"be brief"},{"role":"user","content":"hi"},{"role":"system","content":"really"},{"role":"assistant","content":null},{"role":"user","content":"there"}]}`)
	if code != 200 {
		t.Fatal(code, out)
	}
	choice := out["choices"].([]any)[0].(map[string]any)
	msg := choice["message"].(map[string]any)
	if msg["content"] != "hello there" || msg["role"] != "assistant" || choice["finish_reason"] != "stop" || choice["index"] != 0.0 {
		t.Fatal(out)
	}
	if out["model"] != "m-from-client" || out["object"] != "chat.completion" || !strings.HasPrefix(out["id"].(string), "shim-") {
		t.Fatal(out)
	}
	if u := out["usage"].(map[string]any); u["total_tokens"] != 0.0 {
		t.Fatal(u)
	}
	want := []string{"-p", "--no-tools", "--no-extensions", "--no-session", "--model", "opencode-go/test", "--system-prompt", "be brief\nreally", "hi\n\nthere"}
	if got := argv(t, args); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("argv %q", got)
	}
}

func TestJSONMode(t *testing.T) {
	srv, args := setup(t, "json")
	code, out := post(t, srv.URL+"/chat/completions", `{"response_format":{"type":"json_object"},"messages":[{"role":"system","content":"s"},{"role":"user","content":"u"}]}`)
	msg := out["choices"].([]any)[0].(map[string]any)["message"].(map[string]any)
	if code != 200 || msg["content"] != `{"a": {"b": 1}}` || out["model"] != "opencode-go/test" {
		t.Fatal(code, out)
	}
	if got := argv(t, args); got[7] != "s\n\nRespond with a single JSON object and nothing else." {
		t.Fatalf("%q", got[7])
	}
}

func TestPiFailures(t *testing.T) {
	cases := map[string]string{"fail": "boom: no model", "silent": "pi exited 4", "hang": "pi exited null"}
	for mode, want := range cases {
		srv, _ := setup(t, mode)
		code, out := post(t, srv.URL+"/v1/chat/completions", `{"messages":[{"role":"user","content":"x"}]}`)
		if code != 500 || out["error"].(map[string]any)["message"] != want {
			t.Errorf("%s: %d %v", mode, code, out)
		}
	}
	srv, _ := setup(t, "")
	if code, out := post(t, srv.URL+"/v1/chat/completions", `not json`); code != 500 || out["error"] == nil {
		t.Fatal(code, out)
	}
}

func TestMissingBinary(t *testing.T) {
	srv := httptest.NewServer(&Server{Model: "m", Bin: "/nonexistent/pi"})
	defer srv.Close()
	if code, _ := post(t, srv.URL+"/v1/chat/completions", `{"messages":[]}`); code != 500 {
		t.Fatal(code)
	}
}
