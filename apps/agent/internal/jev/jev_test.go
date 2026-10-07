package jev

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func server(t *testing.T, h http.HandlerFunc) *Client {
	s := httptest.NewServer(h)
	t.Cleanup(s.Close)
	c := New()
	c.APIKey, c.BaseURL, c.Sleep = "k", s.URL, func(time.Duration) {}
	return c
}

func TestEvaluatePostsStateAndQuestions(t *testing.T) {
	var seen map[string]any
	c := server(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/systemone" || r.Header.Get("authorization") != "Bearer k" {
			t.Errorf("bad request %s %s", r.URL.Path, r.Header.Get("authorization"))
		}
		b, _ := io.ReadAll(r.Body)
		json.Unmarshal(b, &seen)
		io.WriteString(w, `{"model":"jev-latest","answers":{"r":{"type":"choice","choice":"a","probabilities":{"a":0.9,"b":0.1},"confidence":0.9}},"usage":{"input_tokens":10,"output_tokens":0}}`)
	})
	res, err := c.Evaluate(context.Background(), "hello", Questions{"r": Choice("pick", map[string]string{"a": "A", "b": "B"})})
	if err != nil {
		t.Fatal(err)
	}
	if seen["model"] != "jev-latest" || seen["state"] != "hello" {
		t.Fatalf("seen %v", seen)
	}
	if res.Answers["r"].Choice != "a" || res.Usage.InputTokens != 10 {
		t.Fatalf("res %+v", res)
	}
}

func TestRetriesOn429(t *testing.T) {
	calls := 0
	c := server(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 {
			w.WriteHeader(429)
			io.WriteString(w, "slow down")
			return
		}
		io.WriteString(w, `{"model":"jev-latest","answers":{"b":{"type":"noul","noul":0.2}},"usage":{"input_tokens":1,"output_tokens":0}}`)
	})
	c.MaxRetries = 2
	res, err := c.Evaluate(context.Background(), "x", Questions{"b": Noul("?")})
	if err != nil || calls != 2 || res.Answers["b"].Noul != 0.2 {
		t.Fatalf("err=%v calls=%d", err, calls)
	}
}

func TestErrorOn4xx(t *testing.T) {
	c := server(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(422); io.WriteString(w, "bad") })
	_, err := c.Evaluate(context.Background(), "x", Questions{"b": Noul("?")})
	var je *Error
	if !errors.As(err, &je) || je.Status != 422 {
		t.Fatalf("err=%v", err)
	}
}

func TestUnconfiguredFailsBeforeNetwork(t *testing.T) {
	c := New()
	c.APIKey = ""
	c.BaseURL = "http://127.0.0.1:1"
	_, err := c.Evaluate(context.Background(), "x", Questions{"b": Noul("?")})
	if err == nil || !strings.Contains(err.Error(), "TYPESAFE_API_KEY") {
		t.Fatal(err)
	}
}

func TestDecisionLogAppends(t *testing.T) {
	p := filepath.Join(t.TempDir(), "d", "decisions.jsonl")
	l := NewDecisionLog(p)
	l.Record("x.site", map[string]any{"a": 1, "b": "<&>"}, Questions{"q": Noul("?")}, &Result{Answers: Answers{"q": {Type: "noul", Noul: 0.7}}}, map[string]any{"k": "v"})
	l.Record("x.site", "plain", Questions{"q": Noul("?")}, &Result{}, nil)
	b, _ := os.ReadFile(p)
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(lines) != 2 {
		t.Fatal(string(b))
	}
	var rec map[string]any
	json.Unmarshal([]byte(lines[0]), &rec)
	if rec["site"] != "x.site" || rec["statePreview"] != `{"a":1,"b":"<&>"}` || len(rec["stateHash"].(string)) != 16 {
		t.Fatalf("%v", rec)
	}
}
