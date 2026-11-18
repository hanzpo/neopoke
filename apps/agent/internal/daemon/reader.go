package daemon

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

// Reader is Miniflux (github.com/miniflux/v2), Hanz's feed reader, running beside the
// daemon. The board's Reader page reaches its API through here as /api/reader/<path>,
// which becomes <URL>/v1/<path> signed in as the admin from EnvFile.
type Reader struct {
	URL     string
	EnvFile string
	Client  *http.Client
}

func NewReader(url, envFile string) *Reader {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.ResponseHeaderTimeout = readerHeaderTimeout
	return &Reader{URL: strings.TrimRight(url, "/"), EnvFile: envFile, Client: &http.Client{Transport: t}}
}

var readerHeaderTimeout = 30 * time.Second

func (rd *Reader) password() string {
	raw, err := os.ReadFile(rd.EnvFile)
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if v, ok := strings.CutPrefix(line, "MINIFLUX_PASSWORD="); ok {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func (rd *Reader) handle(w http.ResponseWriter, r *http.Request, cors map[string]string, send func(int, any)) error {
	pw := rd.password()
	if pw == "" {
		send(404, map[string]string{"error": "Reader isn't set up"})
		return nil
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 10<<20))
	if err != nil {
		return err
	}
	target := rd.URL + "/v1" + strings.TrimPrefix(r.URL.EscapedPath(), "/api/reader")
	if r.URL.RawQuery != "" {
		target += "?" + r.URL.RawQuery
	}
	req, err := http.NewRequestWithContext(r.Context(), r.Method, target, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.SetBasicAuth("hanz", pw)
	for _, k := range []string{"content-type", "accept-encoding"} {
		if v := r.Header.Get(k); v != "" {
			req.Header.Set(k, v)
		}
	}
	res, err := rd.Client.Do(req)
	if err != nil {
		send(502, map[string]string{"error": "Reader isn't running"})
		return nil
	}
	defer res.Body.Close()
	if res.StatusCode >= 400 {
		var msg struct {
			ErrorMessage string `json:"error_message"`
		}
		raw, _ := io.ReadAll(io.LimitReader(res.Body, 1<<16))
		if res.Header.Get("content-encoding") != "" {
			msg.ErrorMessage = http.StatusText(res.StatusCode)
		} else if json.Unmarshal(raw, &msg) != nil || msg.ErrorMessage == "" {
			msg.ErrorMessage = strings.TrimSpace(string(raw))
		}
		send(res.StatusCode, map[string]string{"error": msg.ErrorMessage})
		return nil
	}
	h := w.Header()
	for k, v := range cors {
		h.Set(k, v)
	}
	for _, k := range []string{"content-type", "content-encoding", "vary"} {
		if v := res.Header.Get(k); v != "" {
			h.Set(k, v)
		}
	}
	h.Set("cache-control", "no-store")
	w.WriteHeader(res.StatusCode)
	io.Copy(w, res.Body)
	return nil
}
