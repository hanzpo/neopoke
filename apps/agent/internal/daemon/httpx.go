package daemon

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/hanzpo/neopoke/apps/agent/internal/settings"
	"github.com/hanzpo/neopoke/apps/agent/internal/tasks"
)

// writeJSON writes body as JSON.stringify would: no HTML escaping.
func writeJSON(w http.ResponseWriter, status int, body any, headers map[string]string) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(body); err != nil {
		status = 500
		buf.Reset()
		enc.Encode(map[string]string{"error": err.Error()})
	}
	for k, v := range headers {
		w.Header().Set(k, v)
	}
	w.Header().Set("content-type", "application/json")
	w.WriteHeader(status)
	w.Write(bytes.TrimSuffix(buf.Bytes(), []byte("\n")))
}

// errTooLarge is a request body over the limit.
var errTooLarge = errors.New("request too large")

// readBody parses a JSON object body ("" is {}). limit 0 means unlimited.
// A body that is valid JSON but not an object comes back as an empty map, like
// property reads on a JS primitive.
func readBody(r *http.Request, limit int64) (map[string]any, error) {
	var rd io.Reader = r.Body
	if limit > 0 {
		rd = io.LimitReader(r.Body, limit+1)
	}
	raw, err := io.ReadAll(rd)
	if err != nil {
		return nil, err
	}
	if limit > 0 && int64(len(raw)) > limit {
		return nil, errTooLarge
	}
	if len(raw) == 0 {
		return map[string]any{}, nil
	}
	var v any
	dec := json.NewDecoder(bytes.NewReader(raw))
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	if m, ok := v.(map[string]any); ok {
		return m, nil
	}
	return map[string]any{}, nil
}

// truthy is JavaScript truthiness for a decoded JSON value.
func truthy(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case bool:
		return x
	case string:
		return x != ""
	case float64:
		return x != 0 && !math.IsNaN(x)
	}
	return true
}

// str is String(v) for a present value.
func str(v any) string { return settings.JSString(v) }

// optStr is `b.k ? String(b.k) : undefined`.
func optStr(b map[string]any, k string) string {
	if truthy(b[k]) {
		return str(b[k])
	}
	return ""
}

// jsNumber is Number(s) for a query parameter; ok is false for NaN.
func jsNumber(s string) (float64, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, true
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(f) {
		return 0, false
	}
	return f, true
}

// intParam is Number(param ?? def), falling back to def when not a number.
func intParam(r *http.Request, key string, def int) int {
	v := r.URL.Query().Get(key)
	if !r.URL.Query().Has(key) {
		return def
	}
	f, ok := jsNumber(v)
	if !ok {
		return def
	}
	return int(f)
}

// pathID is Number(part) when it is an integer.
func pathID(part string) (int64, bool) {
	f, ok := jsNumber(part)
	if !ok || part == "" || f != math.Trunc(f) {
		return 0, false
	}
	return int64(f), true
}

// splitPath is pathname.split("/").filter(Boolean).
func splitPath(p string) []string {
	var out []string
	for _, s := range strings.Split(p, "/") {
		if s != "" {
			out = append(out, s)
		}
	}
	return out
}

func part(parts []string, i int) string {
	if i < len(parts) {
		return parts[i]
	}
	return ""
}

// pubTask is a task as the manager or the board may see it: never the hook token,
// plus any extra fields.
func pubTask(t *tasks.Task, extra map[string]any) map[string]any {
	b, _ := json.Marshal(t)
	var m map[string]any
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	dec.Decode(&m)
	delete(m, "hook_token")
	if name := tasks.AgentName(t); name != "" {
		m["agent_name"] = name
	}
	for k, v := range extra {
		m[k] = v
	}
	return m
}

// statusOf maps an error carrying a Status() int to that code, else 500.
func statusOf(err error) int {
	var s interface{ Status() int }
	if errors.As(err, &s) && s.Status() > 0 {
		return s.Status()
	}
	return 500
}

func urlPathUnescape(s string) (string, error) { return url.PathUnescape(s) }
