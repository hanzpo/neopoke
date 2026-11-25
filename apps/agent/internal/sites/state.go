package sites

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"
)

// Attempt is how the last login to a site went.
type Attempt struct {
	Started  time.Time `json:"started"`
	Finished time.Time `json:"finished"`
	OK       bool      `json:"ok"`
	Message  string    `json:"message"`
	// Asked is a login Hanz asked for, as opposed to an automatic one.
	Asked bool `json:"asked"`
}

// Session is what neo last learned about its session to a site, and how: "login" (an
// attempt finished), "expired" (a fetch or browse found it gone) or "check" (a probe).
type Session struct {
	LoggedIn bool      `json:"loggedIn"`
	At       time.Time `json:"at"`
	How      string    `json:"how"`
}

// State is one configured site as the board shows it.
type State struct {
	Spec
	Credentials    bool       `json:"credentials"`
	Running        *time.Time `json:"running"`
	WaitingForCode bool       `json:"waitingForCode"`
	PausedUntil    *time.Time `json:"pausedUntil"`
	PauseReason    string     `json:"pauseReason,omitempty"`
	Last           *Attempt   `json:"last"`
	Session        *Session   `json:"session"`
}

// Status is every configured site's login state.
func (l *Login) Status() []State {
	specs := l.Sites()
	out := make([]State, 0, len(specs))
	for _, s := range specs {
		out = append(out, l.state(s))
	}
	return out
}

func (l *Login) state(s Spec) State {
	st := State{Spec: s, Credentials: l.HasCredentials(s.Site)}
	l.mu.Lock()
	defer l.mu.Unlock()
	cur := l.sites[s.Site]
	if cur == nil {
		return st
	}
	if cur.inflight != nil {
		started := cur.inflight.started
		st.Running = &started
	}
	st.WaitingForCode = cur.phase == siteWaitingDuo
	if !cur.pausedUntil.IsZero() && l.now().Before(cur.pausedUntil) {
		until := cur.pausedUntil
		st.PausedUntil, st.PauseReason = &until, cur.pauseReason
	}
	if cur.last != nil {
		a := *cur.last
		st.Last = &a
	}
	if cur.session != nil {
		se := *cur.session
		st.Session = &se
	}
	return st
}

// Start begins a login Hanz asked for without waiting for it; false for an unknown site.
func (l *Login) Start(siteOrHost string) bool {
	if _, ok := l.Find(siteOrHost); !ok {
		return false
	}
	go func() { _, _ = l.Login(context.Background(), siteOrHost) }()
	return true
}

// ErrBusy is a check refused because the browser is in the middle of something.
var ErrBusy = errors.New("the browser is busy; try again when the login finishes")

// Check asks the browser whether the session to a site is alive, without logging in:
// a live session goes straight through the login URL to the site.
func (l *Login) Check(ctx context.Context, siteOrHost string) (State, error) {
	spec, ok := l.Find(siteOrHost)
	if !ok {
		return State{}, fmt.Errorf("no login configured for %s", siteOrHost)
	}
	body, _ := json.Marshal(map[string]string{"url": spec.LoginURL})
	raw, status, err := l.sidecarCall(ctx, http.MethodPost, "/session", body, 45*time.Second)
	if err != nil {
		return State{}, err
	}
	var out struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	_ = json.Unmarshal(raw, &out)
	switch {
	case status == http.StatusConflict:
		return State{}, ErrBusy
	case status >= 300:
		return State{}, fmt.Errorf("the browser could not check: %s", out.Error)
	}
	l.mu.Lock()
	se := Session{LoggedIn: out.OK, At: l.now(), How: "check"}
	l.site(spec.Site).session = &se
	l.mu.Unlock()
	return l.state(spec), nil
}

// Live is what the browser's running (or last) login is doing, with the site it is
// for; nil when it has not run one since it started.
func (l *Login) Live(ctx context.Context) (map[string]any, error) {
	raw, status, err := l.sidecarCall(ctx, http.MethodGet, "/login/status", nil, 3*time.Second)
	if err != nil {
		return nil, err
	}
	if status >= 300 {
		return nil, fmt.Errorf("browser answered %d", status)
	}
	var out struct {
		Login map[string]any `json:"login"`
	}
	if err := json.Unmarshal(raw, &out); err != nil || out.Login == nil {
		return nil, err
	}
	if u, ok := out.Login["url"].(string); ok {
		for _, s := range l.Sites() {
			if s.LoginURL == u {
				out.Login["site"] = s.Site
				break
			}
		}
	}
	return out.Login, nil
}

// Shot is the latest JPEG of the login tab, nil when there is none.
func (l *Login) Shot(ctx context.Context) ([]byte, error) {
	raw, status, err := l.sidecarCall(ctx, http.MethodGet, "/login/shot", nil, 5*time.Second)
	if err != nil || status == http.StatusNotFound {
		return nil, err
	}
	if status >= 300 {
		return nil, fmt.Errorf("browser answered %d", status)
	}
	return raw, nil
}

func (l *Login) sidecarCall(ctx context.Context, method, path string, body []byte, timeout time.Duration) ([]byte, int, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var r io.Reader
	if body != nil {
		r = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, l.sidecar+path, r)
	if err != nil {
		return nil, 0, err
	}
	if body != nil {
		req.Header.Set("content-type", "application/json")
	}
	res, err := l.client.Do(req)
	if err != nil {
		return nil, 0, errors.New("the browser is unreachable")
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 8<<20))
	return raw, res.StatusCode, err
}
