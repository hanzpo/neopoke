// Package textshim is a minimal OpenAI-compatible /v1/chat/completions server that
// answers by running a toolless pi on the `text_shim` model from models.yaml. It
// exists so jev-ultrafast's TYPE_TEXT helper has a text model without an API key.
// Loopback only. Set TEXT_MODEL_BASE_URL to it.
package textshim

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/hanzpo/neopoke/apps/agent/internal/models"
)

// Server answers chat completions with pi.
type Server struct {
	Model string
	// Bin is the pi executable ("pi" on PATH); tests point it at a fake.
	Bin string
	// Timeout kills a pi run that takes longer (60 s).
	Timeout time.Duration
}

// Run serves on 127.0.0.1:$NEOPOKE_TEXT_SHIM_PORT (7333) until the listener fails.
func Run() error {
	port := 7333
	if p, ok := os.LookupEnv("NEOPOKE_TEXT_SHIM_PORT"); ok {
		n, err := strconv.Atoi(strings.TrimSpace(p))
		if err != nil {
			return fmt.Errorf("NEOPOKE_TEXT_SHIM_PORT: %w", err)
		}
		port = n
	}
	model, ok := os.LookupEnv("NEOPOKE_TEXT_SHIM_MODEL")
	if !ok {
		m, err := models.For("text_shim")
		if err != nil {
			return err
		}
		model = m
	}
	s := &Server{Model: model, Bin: "pi", Timeout: 60 * time.Second}
	ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		return err
	}
	log.Printf("[text-shim] %s on http://127.0.0.1:%d/v1/chat/completions", model, port)
	return http.Serve(ln, s)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	b, _ := json.Marshal(v)
	w.Header().Set("content-type", "application/json")
	w.WriteHeader(status)
	w.Write(b)
}

// ServeHTTP is the whole API: GET /health and POST .../chat/completions.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	url := r.RequestURI
	if r.Method == "GET" && url == "/health" {
		writeJSON(w, 200, map[string]any{"ok": true, "model": s.Model})
		return
	}
	if r.Method != "POST" || !strings.HasSuffix(url, "/chat/completions") {
		w.WriteHeader(404)
		return
	}
	raw, err := io.ReadAll(r.Body)
	if err == nil {
		var content string
		var model json.RawMessage
		if content, model, err = s.complete(r.Context(), raw); err == nil {
			if len(model) == 0 || string(model) == "null" {
				model, _ = json.Marshal(s.Model)
			}
			writeJSON(w, 200, map[string]any{
				"id":      fmt.Sprintf("shim-%d", time.Now().UnixMilli()),
				"object":  "chat.completion",
				"model":   model,
				"choices": []any{map[string]any{"index": 0, "message": map[string]any{"role": "assistant", "content": content}, "finish_reason": "stop"}},
				"usage":   map[string]any{"prompt_tokens": 0, "completion_tokens": 0, "total_tokens": 0},
			})
			return
		}
	}
	writeJSON(w, 500, map[string]any{"error": map[string]any{"message": err.Error()}})
}

func (s *Server) complete(ctx context.Context, raw []byte) (string, json.RawMessage, error) {
	var body struct {
		Messages []struct {
			Role    string `json:"role"`
			Content any    `json:"content"`
		} `json:"messages"`
		ResponseFormat *struct {
			Type any `json:"type"`
		} `json:"response_format"`
		Model json.RawMessage `json:"model"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		return "", nil, err
	}
	var system, user []string
	for _, m := range body.Messages {
		if m.Role == "system" {
			system = append(system, joinable(m.Content))
		} else {
			user = append(user, joinable(m.Content))
		}
	}
	jsonMode := body.ResponseFormat != nil && body.ResponseFormat.Type == "json_object"
	content, err := s.runPi(ctx, strings.Join(system, "\n"), strings.Join(user, "\n"), jsonMode)
	return content, body.Model, err
}

// joinable is how Array.prototype.join prints a message's content.
func joinable(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case bool:
		return strconv.FormatBool(x)
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case []any:
		parts := make([]string, len(x))
		for i, e := range x {
			parts[i] = joinable(e)
		}
		return strings.Join(parts, ",")
	}
	return "[object Object]"
}

func (s *Server) runPi(ctx context.Context, system, user string, jsonMode bool) (string, error) {
	sys := system
	if jsonMode {
		sys = system + "\n\nRespond with a single JSON object and nothing else."
	}
	bin := s.Bin
	if bin == "" {
		bin = "pi"
	}
	timeout := s.Timeout
	if timeout == 0 {
		timeout = 60 * time.Second
	}
	cmd := exec.CommandContext(ctx, bin, "-p", "--no-tools", "--no-extensions", "--no-session", "--model", s.Model, "--system-prompt", sys, user)
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	// A grandchild still holding the pipes must not keep us waiting after pi exits.
	cmd.WaitDelay = 5 * time.Second
	if err := cmd.Start(); err != nil {
		return "", err
	}
	timer := time.AfterFunc(timeout, func() { _ = cmd.Process.Signal(syscall.SIGTERM) })
	err := cmd.Wait()
	timer.Stop()
	text := strings.TrimSpace(out.String())
	if err != nil && text == "" {
		var ee *exec.ExitError
		if !errors.As(err, &ee) {
			return "", err
		}
		if msg := sliceUTF16(strings.TrimSpace(errb.String()), 300); msg != "" {
			return "", errors.New(msg)
		}
		code := "null" // killed by a signal
		if c := ee.ExitCode(); c >= 0 {
			code = strconv.Itoa(c)
		}
		return "", fmt.Errorf("pi exited %s", code)
	}
	if jsonMode {
		a := strings.Index(text, "{")
		b := strings.LastIndex(text, "}")
		if a >= 0 && b > a {
			text = text[a : b+1]
		}
	}
	return text, nil
}

func sliceUTF16(s string, n int) string {
	units := 0
	for i, r := range s {
		w := 1
		if r >= 0x10000 {
			w = 2
		}
		if units+w > n {
			return s[:i]
		}
		units += w
	}
	return s
}
