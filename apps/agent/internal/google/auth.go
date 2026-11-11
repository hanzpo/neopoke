// Package google is Google OAuth, Gmail and Calendar for the daemon. The daemon holds
// the refresh token in the secrets dir and mints short-lived access tokens on demand.
// Only the daemon (user `neo`) can read this directory; workers ask the daemon's API
// instead of touching Google directly.
package google

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"math/rand/v2"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Scopes are the grants the consent flow asks for.
var Scopes = []string{
	"https://www.googleapis.com/auth/gmail.readonly",
	"https://www.googleapis.com/auth/gmail.compose",
	"https://www.googleapis.com/auth/gmail.modify",
	"https://www.googleapis.com/auth/calendar.events",
}

// TokenURL is Google's OAuth token endpoint.
const TokenURL = "https://oauth2.googleapis.com/token"

// ClientFile is the OAuth client (Desktop app type).
type ClientFile struct {
	ClientID     string `json:"client_id"`
	ClientSecret string `json:"client_secret"`
}

// TokenFile is secrets/google-token.json.
type TokenFile struct {
	RefreshToken string `json:"refresh_token"`
	AccessToken  string `json:"access_token,omitempty"`
	// Expiry is epoch ms when AccessToken stops being valid.
	Expiry float64  `json:"expiry,omitempty"`
	Scopes []string `json:"scopes,omitempty"`
}

// AuthError is a Google failure the API answers with its own status (503 when not
// connected, 502 when Google refused).
type AuthError struct {
	Message string
	Code    int
}

func (e *AuthError) Error() string { return e.Message }

// Status is the HTTP status the daemon API should answer with.
func (e *AuthError) Status() int { return e.Code }

func authErr(msg string, code int) *AuthError { return &AuthError{Message: msg, Code: code} }

// ReadClientFile reads Google's downloaded OAuth client JSON (Desktop app type).
func ReadClientFile(path string) (ClientFile, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return ClientFile{}, err
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return ClientFile{}, err
	}
	c := data
	for _, k := range []string{"installed", "web"} {
		if v, ok := raw[k]; ok && string(v) != "null" {
			c = v
			break
		}
	}
	var cf ClientFile
	_ = json.Unmarshal(c, &cf)
	if cf.ClientID == "" || cf.ClientSecret == "" {
		return ClientFile{}, authErr(fmt.Sprintf("no client_id/client_secret in %s", path), 503)
	}
	return cf, nil
}

// Options tune Auth; zero values are the production defaults.
type Options struct {
	// RetryBase is the first 429 retry delay (default 500ms); tests may set NoRetryDelay.
	RetryBase    time.Duration
	NoRetryDelay bool
	// MaxAttempts bounds 429 retries (default 5, minimum 1).
	MaxAttempts int
	Client      *http.Client
	Sleep       func(ctx context.Context, d time.Duration) error
	Random      func() float64
	Now         func() time.Time
	// TokenURL overrides Google's token endpoint (tests).
	TokenURL string
}

// Auth holds the token files and makes authenticated requests.
type Auth struct {
	ClientPath  string
	TokenPath   string
	retryBase   time.Duration
	maxAttempts int
	client      *http.Client
	sleep       func(ctx context.Context, d time.Duration) error
	random      func() float64
	now         func() time.Time
	tokenURL    string

	mu       sync.Mutex
	inflight *refreshCall
}

type refreshCall struct {
	done  chan struct{}
	token string
	err   error
}

// NewAuth reads google-client.json and google-token.json from secretsDir on demand.
func NewAuth(secretsDir string, o Options) *Auth {
	a := &Auth{
		ClientPath:  filepath.Join(secretsDir, "google-client.json"),
		TokenPath:   filepath.Join(secretsDir, "google-token.json"),
		retryBase:   o.RetryBase,
		maxAttempts: max(1, o.MaxAttempts),
		client:      o.Client,
		sleep:       o.Sleep,
		random:      o.Random,
		now:         o.Now,
		tokenURL:    o.TokenURL,
	}
	if a.retryBase == 0 && !o.NoRetryDelay {
		a.retryBase = 500 * time.Millisecond
	}
	if o.MaxAttempts == 0 {
		a.maxAttempts = 5
	}
	if a.client == nil {
		// Node's fetch gives up on a silent server after ~300s; so do we.
		a.client = &http.Client{Timeout: 5 * time.Minute}
	}
	if a.sleep == nil {
		a.sleep = func(ctx context.Context, d time.Duration) error {
			t := time.NewTimer(d)
			defer t.Stop()
			select {
			case <-t.C:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		}
	}
	if a.random == nil {
		a.random = rand.Float64
	}
	if a.now == nil {
		a.now = time.Now
	}
	if a.tokenURL == "" {
		a.tokenURL = TokenURL
	}
	return a
}

// HTTPClient is the client Auth uses (Calendar's delete reuses it).
func (a *Auth) HTTPClient() *http.Client { return a.client }

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

// Configured is whether both token files are installed.
func (a *Auth) Configured() bool { return exists(a.ClientPath) && exists(a.TokenPath) }

// Scopes are the granted scopes recorded in the token file ([] when unreadable).
func (a *Auth) Scopes() []string {
	var t TokenFile
	data, err := os.ReadFile(a.TokenPath)
	if err != nil || json.Unmarshal(data, &t) != nil || t.Scopes == nil {
		return []string{}
	}
	return t.Scopes
}

func (a *Auth) nowMs() float64 { return float64(a.now().UnixMilli()) }

// Token is a valid access token, refreshed when within 60s of expiry. Serialized so
// concurrent callers share one refresh.
func (a *Auth) Token(ctx context.Context) (string, error) {
	if !a.Configured() {
		return "", authErr("google not connected: run the consent script and install the token file", 503)
	}
	data, err := os.ReadFile(a.TokenPath)
	if err != nil {
		return "", err
	}
	var t TokenFile
	if err := json.Unmarshal(data, &t); err != nil {
		return "", err
	}
	if t.AccessToken != "" && t.Expiry != 0 && t.Expiry-a.nowMs() > 60_000 {
		return t.AccessToken, nil
	}
	a.mu.Lock()
	c := a.inflight
	if c == nil {
		c = &refreshCall{done: make(chan struct{})}
		a.inflight = c
		go func() {
			// Shared by every waiter, so one caller giving up must not cancel it.
			c.token, c.err = a.refresh(context.WithoutCancel(ctx), data)
			a.mu.Lock()
			a.inflight = nil
			a.mu.Unlock()
			close(c.done)
		}()
	}
	a.mu.Unlock()
	select {
	case <-c.done:
		return c.token, c.err
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func (a *Auth) refresh(ctx context.Context, tokenData []byte) (string, error) {
	var t TokenFile
	_ = json.Unmarshal(tokenData, &t)
	client, err := ReadClientFile(a.ClientPath)
	if err != nil {
		return "", err
	}
	form := params{
		{"client_id", client.ClientID},
		{"client_secret", client.ClientSecret},
		{"refresh_token", t.RefreshToken},
		{"grant_type", "refresh_token"},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.tokenURL, strings.NewReader(form.String()))
	if err != nil {
		return "", err
	}
	req.Header.Set("content-type", "application/x-www-form-urlencoded")
	res, err := a.client.Do(req)
	if err != nil {
		return "", fetchError(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	var data map[string]any
	if json.Unmarshal(body, &data) != nil || data == nil {
		data = map[string]any{}
	}
	ok := res.StatusCode >= 200 && res.StatusCode < 300
	if !ok || !truthy(data["access_token"]) {
		reason := "unknown"
		if v, present := data["error_description"]; present && v != nil {
			reason = jsString(v, true)
		} else if v, present := data["error"]; present && v != nil {
			reason = jsString(v, true)
		}
		return "", authErr(fmt.Sprintf("google token refresh failed (%d): %s. Re-run the consent script if the grant was revoked.", res.StatusCode, reason), 502)
	}
	access := jsString(data["access_token"], true)
	expiresIn := 3600.0
	if v, present := data["expires_in"]; present && v != nil {
		expiresIn = jsNum(v)
	}
	expiry := a.nowMs() + expiresIn*1000

	// {...t, access_token, expiry}: keep every key (and its order) the file had.
	obj, err := parseOrdered(tokenData)
	if err != nil {
		return "", err
	}
	at, _ := marshalJS(access)
	obj.set("access_token", at)
	if math.IsNaN(expiry) || math.IsInf(expiry, 0) {
		obj.set("expiry", json.RawMessage("null"))
	} else {
		obj.set("expiry", json.RawMessage(jsString(expiry, true)))
	}
	out, err := obj.indent()
	if err != nil {
		return "", err
	}
	// Consent may have installed a new grant while this request was out. The access token
	// is still good for now, but writing it back would put the old grant over the new one.
	if now, err := os.ReadFile(a.TokenPath); err == nil && !bytes.Equal(now, tokenData) {
		return access, nil
	}
	if err := os.WriteFile(a.TokenPath, out, 0o600); err != nil {
		return "", err
	}
	return access, nil
}

// fetchError mirrors the message Node's fetch rejects with.
func fetchError(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) && ue.Timeout() {
		return errors.New("The operation was aborted due to timeout")
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	return errors.New("fetch failed")
}

// API is an authenticated JSON request against a Google API. body (when non-nil) is
// sent as JSON; the response decodes into out (when non-nil; a non-JSON success body
// leaves out untouched, as `{}` did in TS). Retries bounded 429s because Gmail can
// briefly reject concurrent per-user requests even below quota.
func (a *Auth) API(ctx context.Context, method, u string, body, out any) error {
	token, err := a.Token(ctx)
	if err != nil {
		return err
	}
	var payload []byte
	if body != nil {
		if payload, err = marshalJS(body); err != nil {
			return err
		}
	}
	if method == "" {
		method = http.MethodGet
	}
	for attempt := 0; ; attempt++ {
		var rd io.Reader
		if payload != nil {
			rd = bytes.NewReader(payload)
		}
		req, err := http.NewRequestWithContext(ctx, method, u, rd)
		if err != nil {
			return err
		}
		if payload != nil {
			req.Header.Set("content-type", "application/json")
		}
		req.Header.Set("authorization", "Bearer "+token)
		res, err := a.client.Do(req)
		if err != nil {
			return fetchError(err)
		}
		raw, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if res.StatusCode >= 200 && res.StatusCode < 300 {
			if out != nil && json.Valid(raw) {
				return json.Unmarshal(raw, out)
			}
			return nil
		}
		if res.StatusCode == 429 && attempt+1 < a.maxAttempts {
			retryAfter := math.NaN()
			if vals, ok := res.Header["Retry-After"]; ok && len(vals) > 0 {
				retryAfter = jsNumber(strings.Join(vals, ", "))
			}
			exponential := float64(a.retryBase.Milliseconds()) * math.Pow(2, float64(attempt))
			jittered := exponential * (0.75 + a.random()*0.5)
			delay := jittered
			if !math.IsNaN(retryAfter) && !math.IsInf(retryAfter, 0) && retryAfter >= 0 {
				delay = retryAfter * 1000
			}
			ms := math.Min(30_000, math.Max(0, delay))
			if err := a.sleep(ctx, time.Duration(ms*float64(time.Millisecond))); err != nil {
				return err
			}
			continue
		}
		msg := strings.TrimPrefix(res.Status, strconv.Itoa(res.StatusCode)+" ")
		var parsed map[string]any
		if json.Unmarshal(raw, &parsed) == nil {
			if e, ok := parsed["error"].(map[string]any); ok {
				if m, present := e["message"]; present && m != nil {
					msg = jsString(m, true)
				}
			}
		}
		return authErr(fmt.Sprintf("google api %d: %s", res.StatusCode, msg), 502)
	}
}

// Has reports whether the grant includes scope (a full scope URL).
func (a *Auth) Has(scope string) bool {
	for _, s := range a.Scopes() {
		if s == scope {
			return true
		}
	}
	return false
}
