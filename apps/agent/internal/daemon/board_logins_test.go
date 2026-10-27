package daemon

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/hanzpo/neopoke/apps/agent/internal/sites"
)

type loginSettings []string

func (s loginSettings) Strings(string) []string { return s }

func TestBoardLogins(t *testing.T) {
	var codes []string
	sidecar := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/login/status":
			w.Write([]byte(`{"login":{"running":true,"phase":"code","url":"https://learn.test/login","steps":[{"at":1,"text":"Duo texted Hanz a passcode"}]}}`))
		case "/login/shot":
			w.Write([]byte("jpeg"))
		case "/login/code":
			var b map[string]string
			json.NewDecoder(r.Body).Decode(&b)
			codes = append(codes, b["code"])
			w.Write([]byte(`{"ok":true}`))
		case "/session":
			w.Write([]byte(`{"ok":true}`))
		default:
			w.WriteHeader(404)
		}
	}))
	defer sidecar.Close()
	logins := sites.New(sites.Options{
		SecretsDir: t.TempDir(),
		Settings:   loginSettings{"learn|learn.test|https://learn.test/login|https://learn.test"},
		Sidecar:    sidecar.URL,
	})
	srv := httptest.NewServer(NewBoard(BoardDeps{Verifier: fakeVerifier{}, Audit: func(map[string]any) {}, Logins: logins}))
	defer srv.Close()
	c := client{t, srv.URL}
	auth := map[string]string{"authorization": "Bearer good"}

	if res, _ := c.do("GET", "/api/logins", nil, nil); res.StatusCode != 401 {
		t.Fatal("unauthenticated", res.StatusCode)
	}
	_, body := c.do("GET", "/api/logins", auth, nil)
	var view struct {
		Sites   []sites.State  `json:"sites"`
		Live    map[string]any `json:"live"`
		Browser bool           `json:"browser"`
	}
	json.Unmarshal(body, &view)
	if len(view.Sites) != 1 || view.Sites[0].Site != "learn" || view.Live["site"] != "learn" || !view.Browser {
		t.Fatal(string(body))
	}
	res, body := c.do("GET", "/api/logins/shot", auth, nil)
	if res.StatusCode != 200 || res.Header.Get("content-type") != "image/jpeg" || string(body) != "jpeg" {
		t.Fatal(res.StatusCode, string(body))
	}
	if res, _ := c.do("POST", "/api/logins/code", auth, map[string]string{"code": "abc"}); res.StatusCode != 400 {
		t.Fatal("bad code", res.StatusCode)
	}
	if res, _ := c.do("POST", "/api/logins/code", auth, map[string]string{"code": "123 456"}); res.StatusCode != 200 || len(codes) != 1 || codes[0] != "123456" {
		t.Fatal(res.StatusCode, codes)
	}
	if res, _ := c.do("POST", "/api/logins/nope/login", auth, nil); res.StatusCode != 404 {
		t.Fatal("unknown site", res.StatusCode)
	}
	res, body = c.do("POST", "/api/logins/learn/check", auth, nil)
	var st sites.State
	json.Unmarshal(body, &st)
	if res.StatusCode != 200 || st.Session == nil || !st.Session.LoggedIn {
		t.Fatal(res.StatusCode, string(body))
	}
}

func TestBoardLoginsWithBrowserDown(t *testing.T) {
	logins := sites.New(sites.Options{SecretsDir: t.TempDir(), Settings: loginSettings{}, Sidecar: "http://127.0.0.1:1"})
	srv := httptest.NewServer(NewBoard(BoardDeps{Verifier: fakeVerifier{}, Logins: logins}))
	defer srv.Close()
	_, body := client{t, srv.URL}.do("GET", "/api/logins", map[string]string{"authorization": "Bearer good"}, nil)
	if string(body) != `{"browser":false,"live":null,"sites":[]}` {
		t.Fatal(string(body))
	}
}
