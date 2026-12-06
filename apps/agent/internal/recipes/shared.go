// Package recipes holds the scheduler's recipes (D2L deadlines, proactive messages,
// internship alerts). Recipes are short-lived processes started by the scheduler, not
// code inside the daemon, so each one finds the state directory, calls the daemon's
// loopback API and posts to Matrix on its own.
package recipes

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/hanzpo/neopoke/apps/agent/internal/chrometls"
	"github.com/hanzpo/neopoke/apps/agent/internal/db"
	"github.com/hanzpo/neopoke/apps/agent/internal/envfile"
	"github.com/hanzpo/neopoke/apps/agent/internal/jev"
	"github.com/hanzpo/neopoke/apps/agent/internal/settings"
)

// DeadlinesDDL is written by the deadline recipe and read by the morning brief: one
// definition, so the two processes cannot disagree about the columns.
const DeadlinesDDL = `
  create table if not exists deadlines (
    id integer primary key autoincrement,
    course text not null, ou integer not null, kind text not null, key text not null,
    title text not null, due text not null, url text,
    first_seen text not null default (strftime('%Y-%m-%dT%H:%M:%fZ','now')),
    last_seen text not null default (strftime('%Y-%m-%dT%H:%M:%fZ','now')),
    reminded_at text,
    retired_at text,
    unique(course, kind, key)
  );`

// ReportedDDL holds duplicates Hanz already knows about, so a 3-hourly poll does not
// repeat itself.
const ReportedDDL = `
  create table if not exists reported_duplicates (
    neo_key text not null,
    duplicate_id text not null,
    reported_at text not null default (strftime('%Y-%m-%dT%H:%M:%fZ','now')),
    primary key (neo_key, duplicate_id)
  );`

// Env is everything a recipe touches outside itself. RunX builds it from the process
// environment; tests point the URLs and the HTTP client at httptest servers.
type Env struct {
	// Home is the state dir (neopoke.db, .api-token, matrix.json, .env).
	Home string
	// DaemonURL is the daemon's loopback API ($NEOPOKE_DAEMON_URL).
	DaemonURL string
	// SidecarURL is the browser sidecar ($NEOPOKE_BROWSER_URL).
	SidecarURL string
	// TextURL is the OpenAI-style text model, the text shim ($NEOPOKE_TEXT_URL).
	TextURL string
	// D2LLE and D2LLP are the D2L API versions ($NEOPOKE_D2L_LE, $NEOPOKE_D2L_LP).
	D2LLE, D2LLP string
	// HTTP carries every outbound request: daemon, sidecar, course sites, job boards,
	// Matrix. Tests swap its Transport to reach fake servers.
	HTTP *http.Client
	// Boards carries swejobs' job-board requests over a Chrome TLS handshake, which
	// Cloudflare's bot check lets through; nil means HTTP.
	Boards *http.Client
	// Now is the recipe's clock (SQL defaults still use SQLite's own).
	Now            func() time.Time
	Stdout, Stderr io.Writer
	// Jev scores mail and companies; nil means jev.New() (after .env is loaded).
	Jev jev.Evaluator
	// Decisions is the Jev decision log; nil means Home/decisions.jsonl.
	Decisions *jev.DecisionLog
	// DB, when set, is used instead of opening Home/neopoke.db (and is not closed).
	DB *sql.DB
}

func envOr(key, def string) string {
	if v, ok := os.LookupEnv(key); ok {
		return v
	}
	return def
}

// DefaultEnv reads the process environment the way the TS module constants did.
func DefaultEnv() *Env {
	return &Env{
		Home:       envfile.Home(),
		DaemonURL:  envOr("NEOPOKE_DAEMON_URL", "http://127.0.0.1:7331"),
		SidecarURL: envOr("NEOPOKE_BROWSER_URL", "http://127.0.0.1:7332"),
		TextURL:    envOr("NEOPOKE_TEXT_URL", "http://127.0.0.1:7333/v1"),
		D2LLE:      envOr("NEOPOKE_D2L_LE", "1.97"),
		D2LLP:      envOr("NEOPOKE_D2L_LP", "1.63"),
		HTTP:       &http.Client{},
		Boards:     &http.Client{Transport: &chrometls.Transport{}},
		Now:        time.Now,
		Stdout:     os.Stdout,
		Stderr:     os.Stderr,
	}
}

func (e *Env) logf(format string, a ...any)   { fmt.Fprintf(e.Stdout, format+"\n", a...) }
func (e *Env) errorf(format string, a ...any) { fmt.Fprintf(e.Stderr, format+"\n", a...) }

func (e *Env) dbPath() string { return filepath.Join(e.Home, "neopoke.db") }

// openState opens the shared SQLite file (or hands back the injected handle) with a
// settings store on it. close releases what was opened here.
func (e *Env) openState() (d *sql.DB, st *settings.Store, closeFn func(), err error) {
	d = e.DB
	owned := false
	if d == nil {
		if d, err = db.Open(e.dbPath()); err != nil {
			return nil, nil, nil, err
		}
		owned = true
	}
	closeFn = func() {
		if owned {
			d.Close()
		}
	}
	if st, err = settings.New(d); err != nil {
		closeFn()
		return nil, nil, nil, err
	}
	return d, st, closeFn, nil
}

func (e *Env) jevClient() jev.Evaluator {
	if e.Jev != nil {
		return e.Jev
	}
	return jev.New()
}

func (e *Env) decisionLog() *jev.DecisionLog {
	if e.Decisions != nil {
		return e.Decisions
	}
	return jev.NewDecisionLog(filepath.Join(e.Home, "decisions.jsonl"))
}

// Messages node's fetch gives for a failed request; they end up in logs and alerts.
const (
	fetchFailed  = "fetch failed"
	fetchTimeout = "The operation was aborted due to timeout"
)

// do sends req, mapping transport failures to fetch's messages. timeout 0 means none.
func (e *Env) do(req *http.Request, timeout time.Duration) (*http.Response, []byte, error) {
	return e.doWith(e.HTTP, req, timeout)
}

func (e *Env) doBoard(req *http.Request, timeout time.Duration) (*http.Response, []byte, error) {
	if e.Boards != nil {
		return e.doWith(e.Boards, req, timeout)
	}
	return e.do(req, timeout)
}

func (e *Env) doWith(client *http.Client, req *http.Request, timeout time.Duration) (*http.Response, []byte, error) {
	ctx := req.Context()
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
		req = req.WithContext(ctx)
	}
	if client == nil {
		client = http.DefaultClient
	}
	res, err := client.Do(req)
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return nil, nil, errors.New(fetchTimeout)
		}
		return nil, nil, errors.New(fetchFailed)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return nil, nil, errors.New(fetchTimeout)
		}
		return nil, nil, errors.New("terminated")
	}
	return res, body, nil
}

// daemonAPI calls the daemon's loopback API. actor is recorded in the audit log, so a
// write made by a recipe is not filed under the manager. The decoded response is
// returned ({} when the body is not JSON).
func (e *Env) daemonAPI(actor, method, path string, body any) (any, error) {
	raw, err := os.ReadFile(filepath.Join(e.Home, ".api-token"))
	if err != nil {
		return nil, err
	}
	token := jsTrim(string(raw))
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(marshal(body))
	}
	req, err := http.NewRequest(method, e.DaemonURL+path, rd)
	if err != nil {
		return nil, errors.New(fetchFailed)
	}
	req.Header.Set("authorization", "Bearer "+token)
	req.Header.Set("x-neopoke-actor", actor)
	if body != nil {
		req.Header.Set("content-type", "application/json")
	}
	res, data, err := e.do(req, 0)
	if err != nil {
		return nil, err
	}
	var out any
	if json.Unmarshal(data, &out) != nil {
		out = map[string]any{}
	}
	if res.StatusCode < 200 || res.StatusCode > 299 {
		m := obj(out)
		reason := coalesce(m["error"], m["message"])
		msg := fmt.Sprint(res.StatusCode)
		if reason != nil {
			msg = settings.JSString(reason)
		}
		return nil, fmt.Errorf("%s: %s", path, msg)
	}
	return out, nil
}

var boldRe = regexp.MustCompile(`\*\*([^*]+)\*\*`)

// postMatrix posts a notice into a Matrix room.
//
// Goes through the daemon so the message is recorded and handed to the manager on its
// next turn: a reminder Hanz can see but neo cannot is worse than no reminder, because
// he replies to it and neo has no idea what he means. Falls back to posting directly if
// the daemon is down, since a missed deadline is worse than a missing bit of context.
func (e *Env) postMatrix(room, text string, dryRun bool, actor string) error {
	if dryRun {
		e.logf("[dry-run] would post:\n%s\n", text)
		return nil
	}
	if actor == "" {
		actor = "recipe"
	}
	_, err := e.daemonAPI(actor, "POST", "/notify", ordered{{"roomId", room}, {"text", text}, {"source", actor}})
	if err == nil {
		return nil
	}
	e.errorf("posting via the daemon failed (%s); sending straight to Matrix", err.Error())
	raw, err := os.ReadFile(filepath.Join(e.Home, "matrix.json"))
	if err != nil {
		return err
	}
	var mx struct {
		Homeserver  string `json:"homeserver"`
		AccessToken string `json:"accessToken"`
	}
	if err := json.Unmarshal(raw, &mx); err != nil {
		return err
	}
	html := strings.ReplaceAll(text, "&", "&amp;")
	html = strings.ReplaceAll(html, "<", "&lt;")
	html = boldRe.ReplaceAllString(html, "<strong>$1</strong>")
	html = strings.ReplaceAll(html, "\n", "<br/>")
	body := ordered{{"msgtype", "m.notice"}, {"body", text}, {"format", "org.matrix.custom.html"}, {"formatted_body", html}}
	url := fmt.Sprintf("%s/_matrix/client/v3/rooms/%s/send/m.room.message/%s", mx.Homeserver, encodeURIComponent(room), uuid.NewString())
	req, err := http.NewRequest("PUT", url, bytes.NewReader(marshal(body)))
	if err != nil {
		return errors.New(fetchFailed)
	}
	req.Header.Set("authorization", "Bearer "+mx.AccessToken)
	req.Header.Set("content-type", "application/json")
	res, _, err := e.do(req, 0)
	if err != nil {
		return err
	}
	if res.StatusCode < 200 || res.StatusCode > 299 {
		return fmt.Errorf("matrix send %d", res.StatusCode)
	}
	return nil
}

// hasFlag is process.argv.includes(flag).
func hasFlag(args []string, flag string) bool {
	for _, a := range args {
		if a == flag {
			return true
		}
	}
	return false
}

// loadEnv reads Home/.env, as each recipe process did for itself.
func (e *Env) loadEnv() { envfile.Load(filepath.Join(e.Home, ".env")) }
