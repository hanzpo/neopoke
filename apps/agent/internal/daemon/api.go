package daemon

// Localhost HTTP API the manager's pi tools call into. Loopback only.

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hanzpo/neopoke/apps/agent/internal/db"
	"github.com/hanzpo/neopoke/apps/agent/internal/google"
	"github.com/hanzpo/neopoke/apps/agent/internal/history"
	"github.com/hanzpo/neopoke/apps/agent/internal/incidents"
	"github.com/hanzpo/neopoke/apps/agent/internal/memory"
	"github.com/hanzpo/neopoke/apps/agent/internal/projects"
	"github.com/hanzpo/neopoke/apps/agent/internal/scheduler"
	"github.com/hanzpo/neopoke/apps/agent/internal/settings"
	"github.com/hanzpo/neopoke/apps/agent/internal/sites"
	"github.com/hanzpo/neopoke/apps/agent/internal/tasks"
	"github.com/hanzpo/neopoke/apps/agent/internal/userprompt"
	"github.com/hanzpo/neopoke/apps/agent/internal/vault"
)

// APIDeps are the loopback API's dependencies.
type APIDeps struct {
	// Token is required on every route except /health and the hooks. Generated per boot.
	Token string
	// Audit records mutating calls (who/what/when).
	Audit   func(entry map[string]any)
	Store   *tasks.Store
	Runner  Runner
	Durable Durable
	Usage   Usage
	// ChooseKind is Jev's pick when the caller does not say which kind a task is.
	ChooseKind func(ctx context.Context, goal, context string) string
	Memory     *memory.Service
	History    *history.Service
	Settings   *settings.Store
	Scheduler  *scheduler.Scheduler
	Google     *google.Auth
	Gmail      *google.Gmail
	Calendar   *google.Calendar
	Sites      *sites.Login
	// Vault is Hanz's notes, nil when the box has no nsync clone.
	Vault *vault.Vault
	// Projects is the GitHub repository index and gh wrapper.
	Projects *projects.Service
	// Alert posts an operator alert to the Errors channel.
	Alert func(text string)
	// Notify posts a notice into a room and records it for the manager.
	Notify func(roomID, text, source string) error
	// Report hands an error to the incident tracker (POST /incidents, for recipes).
	Report func(incidents.Report)
	Home   string
}

// API is the loopback API's handler.
type API struct{ deps APIDeps }

// NewAPI makes the handler.
func NewAPI(deps APIDeps) *API { return &API{deps: deps} }

// StartAPI listens on 127.0.0.1:port (0 picks one).
func StartAPI(deps APIDeps, port int) (int, func(), error) {
	ln, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(port))
	if err != nil {
		return 0, nil, err
	}
	srv := &http.Server{Handler: NewAPI(deps)}
	go srv.Serve(ln)
	return ln.Addr().(*net.TCPAddr).Port, func() { srv.Close() }, nil
}

func safeEqual(a, b string) bool {
	return len(a) == len(b) && subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

func (a *API) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	send := func(status int, body any) { writeJSON(w, status, body, nil) }
	defer func() {
		if rec := recover(); rec != nil {
			log.Printf("[api] panic on %s %s: %v", r.Method, r.URL.Path, rec)
			send(500, map[string]string{"error": fmt.Sprint(rec)})
		}
	}()
	if err := a.handle(r, send); err != nil {
		send(statusOf(err), map[string]string{"error": err.Error()})
	}
}

// createTask is delegate: a task for the room in b's roomId.
func (a *API) createTask(ctx context.Context, b map[string]any) (int, map[string]any, error) {
	d := a.deps
	if !truthy(b["roomId"]) || !truthy(b["goal"]) {
		return 400, map[string]any{"error": "roomId and goal required"}, nil
	}
	goal, context := str(b["goal"]), optStr(b, "context")
	repo, host, repoAgent := resolveRepoOptions(d.Projects, b)
	if repoAgent != "" {
		b["agent"] = repoAgent
	}
	agent := agentOf(b, func() string { return defaultAgent(d.Settings) })
	if err := checkOffered(agent, offeredAgents(d.Settings)); err != nil {
		return 400, map[string]any{"error": err.Error()}, nil
	}
	backlog := b["backlog"] == true
	kind := kindOf(b)
	if backlog || repo != "" {
		kind = tasks.Durable
	}
	if kind == "" {
		kind = d.ChooseKind(ctx, goal, context)
	}
	t, err := d.Store.Create(str(b["roomId"]), goal, context, tasks.CreateOptions{
		Kind:         kind,
		Host:         host,
		Cwd:          optStr(b, "cwd"),
		Agent:        agent,
		Repo:         repo,
		Backlog:      backlog,
		MainCheckout: b["main_checkout"] == true,
	})
	if err != nil {
		return 0, nil, err
	}
	if !backlog {
		if kind == tasks.Durable {
			d.Durable.Pump()
		} else {
			d.Runner.Pump()
		}
	}
	created := d.Store.Get(t.ID)
	if kind == tasks.Durable {
		return 201, pubTask(created, map[string]any{"attach": tasks.AttachCommand(created)}), nil
	}
	return 201, pubTask(created, nil), nil
}

func (a *API) handle(r *http.Request, send func(int, any)) error {
	d := a.deps
	ctx := r.Context()
	path := r.URL.EscapedPath()
	parts := splitPath(path)
	p := func(i int) string { return part(parts, i) }
	q := r.URL.Query()
	errMsg := func(status int, msg string) error { send(status, map[string]string{"error": msg}); return nil }

	if r.Method == http.MethodGet && path == "/health" {
		send(200, map[string]bool{"ok": true})
		return nil
	}
	// A durable task's hooks and status line. They hold only that task's token, never the API token.
	if r.Method == http.MethodPost && p(0) == "durable" && p(2) == "usage" {
		id, _ := pathID(p(1))
		if !d.Durable.Authorize(id, r.Header.Get("x-neopoke-hook")) {
			return errMsg(401, "unauthorized")
		}
		b, _ := io.ReadAll(io.LimitReader(r.Body, maxBody))
		reportClaudeUsage(d.Usage, id, b)
		send(200, map[string]bool{"ok": true})
		return nil
	}
	if r.Method == http.MethodPost && p(0) == "durable" && p(2) == "hook" {
		id, _ := pathID(p(1))
		if d.Durable.Hook(id, r.Header.Get("x-neopoke-hook"), hookBody(r)) {
			send(200, map[string]bool{"ok": true})
			return nil
		}
		return errMsg(401, "unauthorized")
	}
	auth := r.Header.Get("authorization")
	if !strings.HasPrefix(auth, "Bearer ") || !safeEqual(auth[7:], d.Token) {
		return errMsg(401, "unauthorized")
	}
	if r.Method != http.MethodGet && d.Audit != nil {
		actor := r.Header.Get("x-neopoke-actor")
		if actor == "" {
			actor = "manager"
		}
		var room any
		if vs := r.Header.Values("x-neopoke-room"); len(vs) > 0 {
			room = vs[0]
		}
		d.Audit(map[string]any{"actor": actor, "method": r.Method, "path": path, "room": room})
	}
	body := func() (map[string]any, error) { return readBody(r, 0) }

	switch p(0) {
	case "projects":
		if d.Projects == nil {
			return errMsg(404, "no projects service")
		}
		room := r.Header.Get("x-neopoke-room")
		return handleProjects(d.Projects, func(ctx context.Context, b map[string]any) (int, map[string]any, error) {
			if !truthy(b["roomId"]) {
				b["roomId"] = room
			}
			return a.createTask(ctx, b)
		}, func(r *http.Request) (map[string]any, error) { return readBody(r, 0) }, r, parts, 1, send)
	case "notes", "todos":
		room := r.Header.Get("x-neopoke-room")
		va := vaultAPI{vault: d.Vault, store: d.Store, changed: func() {}, create: func(ctx context.Context, b map[string]any) (int, map[string]any, error) {
			b["roomId"] = room
			return a.createTask(ctx, b)
		}}
		return va.serve(r, p(0), p(1), send)
	case "tasks":
		if r.Method == http.MethodPost && len(parts) == 1 {
			b, err := body()
			if err != nil {
				return err
			}
			status, out, err := a.createTask(ctx, b)
			if err != nil {
				return err
			}
			send(status, out)
			return nil
		}
		if r.Method == http.MethodGet && len(parts) == 1 {
			list := d.Store.List(q.Get("roomId"), q.Get("active") == "1")
			out := make([]map[string]any, len(list))
			for i, t := range list {
				out[i] = pubTask(t, nil)
			}
			send(200, out)
			return nil
		}
		id, ok := pathID(p(1))
		if !ok {
			return errMsg(404, "not found")
		}
		if r.Method == http.MethodGet && len(parts) == 2 {
			t := d.Store.Get(id)
			if t == nil {
				return errMsg(404, "not found")
			}
			extra := map[string]any{"events": d.Store.Events(id, 15)}
			if t.Kind == tasks.Durable {
				extra["attach"] = tasks.AttachCommand(t)
			}
			send(200, pubTask(t, extra))
			return nil
		}
		t := d.Store.Get(id)
		durable := t != nil && t.Kind == tasks.Durable
		if r.Method == http.MethodPost && p(2) == "stop" {
			var msg string
			if durable {
				m, err := d.Durable.Stop(id)
				if err != nil {
					return err
				}
				msg = m
			} else {
				msg = d.Runner.Stop(id)
			}
			send(200, map[string]string{"message": msg})
			return nil
		}
		if r.Method == http.MethodPost && p(2) == "message" {
			b, err := body()
			if err != nil {
				return err
			}
			if !truthy(b["text"]) {
				return errMsg(400, "text required")
			}
			var msg string
			if durable {
				m, err := d.Durable.Message(id, str(b["text"]), nil)
				if err != nil {
					return err
				}
				msg = m
			} else {
				msg = d.Runner.Message(id, str(b["text"]), nil)
			}
			send(200, map[string]string{"message": msg})
			return nil
		}
		if durable {
			switch {
			case r.Method == http.MethodPost && p(2) == "shell":
				b, err := body()
				if err != nil {
					return err
				}
				if !truthy(b["command"]) {
					return errMsg(400, "command required")
				}
				m, err := d.Durable.Shell(id, str(b["command"]))
				if err != nil {
					return err
				}
				send(200, map[string]string{"message": m})
				return nil
			case r.Method == http.MethodPost && p(2) == "keys":
				b, err := body()
				if err != nil {
					return err
				}
				keys := strList(b["keys"])
				if len(keys) == 0 {
					return errMsg(400, "keys required")
				}
				m, err := d.Durable.Keys(id, paneIn(b), keys)
				if err != nil {
					return errMsg(400, err.Error())
				}
				send(200, map[string]string{"message": m})
				return nil
			case r.Method == http.MethodPost && p(2) == "dev":
				b, err := body()
				if err != nil {
					return err
				}
				m, err := d.Durable.Dev(id, optStr(b, "command"))
				if err != nil {
					return err
				}
				send(200, map[string]string{"message": m})
				return nil
			case r.Method == http.MethodPost && p(2) == "close":
				send(200, map[string]string{"message": d.Durable.Close(id)})
				return nil
			case r.Method == http.MethodPost && p(2) == "start":
				if !d.Store.StartBacklog(id) {
					return errMsg(409, "only backlog tasks can be started")
				}
				d.Durable.Pump()
				send(200, pubTask(d.Store.Get(id), map[string]any{"attach": tasks.AttachCommand(d.Store.Get(id))}))
				return nil
			case r.Method == http.MethodGet && p(2) == "screen":
				s, err := d.Durable.Capture(id, paneOf(r), 0)
				if err != nil {
					return err
				}
				send(200, map[string]string{"screen": s})
				return nil
			}
		}
	case "user-prompt":
		if len(parts) != 1 {
			break
		}
		if r.Method == http.MethodGet {
			send(200, map[string]string{"text": userprompt.Load(d.Home), "path": userprompt.Path(d.Home)})
			return nil
		}
		if r.Method == http.MethodPut {
			b, err := body()
			if err != nil {
				return err
			}
			if err := userprompt.Save(d.Home, str(b["text"])); err != nil {
				return errMsg(400, err.Error())
			}
			send(200, map[string]string{"path": userprompt.Path(d.Home)})
			return nil
		}
	case "memory":
		if r.Method == http.MethodPost && len(parts) == 1 {
			b, err := body()
			if err != nil {
				return err
			}
			if !truthy(b["text"]) {
				return errMsg(400, "text required")
			}
			kind := "fact"
			if k, ok := b["kind"].(string); ok && (k == "preference" || k == "fact" || k == "goal" || k == "ephemeral") {
				kind = k
			}
			f, err := d.Memory.Remember(ctx, str(b["text"]), kind, "tool")
			if errors.Is(err, memory.ErrForgotten) {
				send(200, map[string]string{"skipped": "forgotten", "text": str(b["text"])})
				return nil
			}
			if err != nil {
				return err
			}
			send(201, f)
			return nil
		}
		if r.Method == http.MethodPost && p(1) == "consolidate" && len(parts) == 2 && q.Get("seed") == "1" {
			res, err := d.Memory.Seed(ctx)
			if err != nil {
				return err
			}
			send(200, res)
			return nil
		}
		if r.Method == http.MethodPost && p(1) == "consolidate" && len(parts) == 2 {
			var turns []memory.Turn
			for _, t := range d.History.Store.ChatSince(db.ISO(time.Now().Add(-24*time.Hour)), 400) {
				turns = append(turns, memory.Turn{Role: t.Role, Text: t.Text})
			}
			res, err := d.Memory.Consolidate(ctx, turns, "")
			if err != nil {
				return err
			}
			send(200, res)
			return nil
		}
		if r.Method == http.MethodGet && len(parts) == 1 {
			if s := q.Get("q"); s != "" {
				send(200, nonNil(d.Memory.Store.Search(s, 10)))
			} else {
				send(200, nonNil(d.Memory.Store.Live(30)))
			}
			return nil
		}
		if id, ok := pathID(p(1)); r.Method == http.MethodPost && p(2) == "forget" && ok {
			send(200, map[string]bool{"forgotten": d.Memory.Forget(ctx, id)})
			return nil
		}
	case "schedules":
		st := d.Scheduler.Store
		if r.Method == http.MethodGet && len(parts) == 1 {
			send(200, nonNil(st.List()))
			return nil
		}
		if r.Method == http.MethodPost && len(parts) == 1 {
			raw, err := io.ReadAll(r.Body)
			if err != nil {
				return err
			}
			if len(bytes.TrimSpace(raw)) > 0 && !json.Valid(raw) {
				var v any
				return json.Unmarshal(raw, &v)
			}
			j, err := scheduler.JobFromBody(raw)
			if err != nil {
				return err
			}
			job, err := st.Add(j)
			if err != nil {
				return err
			}
			send(201, job)
			return nil
		}
		id, ok := pathID(p(1))
		if !ok {
			return errMsg(404, "not found")
		}
		switch {
		case r.Method == http.MethodGet && p(2) == "runs":
			send(200, nonNil(st.History(id, scheduler.RunHistoryKept)))
			return nil
		case r.Method == http.MethodPost && p(2) == "run":
			res, err := d.Scheduler.RunNow(id)
			if err != nil {
				return err
			}
			send(202, res)
			return nil
		case r.Method == http.MethodPost && (p(2) == "enable" || p(2) == "disable"):
			send(200, map[string]bool{"updated": st.Enable(id, p(2) == "enable")})
			return nil
		case r.Method == http.MethodDelete && len(parts) == 2:
			send(200, map[string]bool{"removed": st.Remove(id)})
			return nil
		}
	case "history":
		if r.Method == http.MethodGet {
			s := q.Get("q")
			if strings.TrimSpace(s) == "" {
				return errMsg(400, "q required")
			}
			results := d.History.Search(ctx, s, 8)
			send(200, map[string]any{"count": len(results), "text": d.History.Render(results)})
			return nil
		}
	case "email":
		if r.Method == http.MethodGet && p(1) == "status" {
			// Files on disk are not a connection: a revoked or expired grant still has them.
			errText := "token files not installed"
			if d.Google.Configured() {
				errText = ""
				if _, err := d.Google.Token(ctx); err != nil {
					errText = err.Error()
				}
			}
			out := map[string]any{"connected": errText == "", "scopes": nonNil(d.Google.Scopes())}
			if errText != "" {
				out["error"] = errText
			}
			send(200, out)
			return nil
		}
		if !d.Google.Configured() {
			return errMsg(503, "email not connected: Hanz has to run the Google consent script on his laptop first")
		}
		switch {
		case r.Method == http.MethodGet && p(1) == "search":
			res, err := d.Gmail.Search(ctx, q.Get("q"), intParam(r, "max", 10))
			if err != nil {
				return err
			}
			send(200, nonNil(res))
			return nil
		case r.Method == http.MethodGet && p(1) == "messages" && p(2) != "":
			res, err := d.Gmail.Read(ctx, unescape(p(2)), 0)
			if err != nil {
				return err
			}
			send(200, res)
			return nil
		case r.Method == http.MethodGet && p(1) == "threads" && p(2) != "":
			res, err := d.Gmail.Thread(ctx, unescape(p(2)), 0)
			if err != nil {
				return err
			}
			send(200, nonNil(res))
			return nil
		case r.Method == http.MethodPost && p(1) == "drafts":
			b, err := body()
			if err != nil {
				return err
			}
			if !truthy(b["to"]) || !truthy(b["body"]) {
				return errMsg(400, "to and body required")
			}
			subject := ""
			if b["subject"] != nil {
				subject = str(b["subject"])
			}
			res, err := d.Gmail.Draft(ctx, google.DraftOptions{To: str(b["to"]), Cc: optStr(b, "cc"), Subject: subject, Body: str(b["body"]), ReplyToMessageID: optStr(b, "replyToMessageId")})
			if err != nil {
				return err
			}
			send(201, res)
			return nil
		}
	case "calendar":
		if !d.Google.Configured() {
			return errMsg(503, "calendar not connected: Hanz has to run the Google consent script on his laptop first")
		}
		switch {
		case r.Method == http.MethodGet && p(1) == "events" && p(2) == "":
			now := time.Now()
			from, to := q.Get("from"), q.Get("to")
			if !q.Has("from") {
				from = db.ISO(now)
			}
			if !q.Has("to") {
				to = db.ISO(now.Add(7 * 24 * time.Hour))
			}
			res, err := d.Calendar.List(ctx, from, to, q.Get("q"), intParam(r, "max", 50))
			if err != nil {
				return err
			}
			send(200, nonNil(res))
			return nil
		case r.Method == http.MethodGet && p(1) == "events" && p(2) != "":
			res, err := d.Calendar.Get(ctx, unescape(p(2)))
			if err != nil {
				return err
			}
			send(200, res)
			return nil
		case r.Method == http.MethodPost && p(1) == "events" && p(2) == "":
			raw, err := io.ReadAll(r.Body)
			if err != nil {
				return err
			}
			var b map[string]any
			if len(raw) > 0 {
				if err := json.Unmarshal(raw, &b); err != nil {
					return err
				}
			}
			if !truthy(b["summary"]) || !truthy(b["start"]) {
				return errMsg(400, "summary and start required")
			}
			var in google.EventInput
			if err := json.Unmarshal(raw, &in); err != nil {
				return err
			}
			if truthy(b["neoKey"]) {
				res, err := d.Calendar.Upsert(ctx, in)
				if err != nil {
					return err
				}
				send(201, res)
			} else {
				res, err := d.Calendar.Create(ctx, in)
				if err != nil {
					return err
				}
				send(201, res)
			}
			return nil
		case r.Method == http.MethodPatch && p(1) == "events" && p(2) != "":
			raw, err := io.ReadAll(r.Body)
			if err != nil {
				return err
			}
			var patch google.EventPatch
			if len(raw) > 0 {
				if err := json.Unmarshal(raw, &patch); err != nil {
					return err
				}
			}
			res, err := d.Calendar.Update(ctx, unescape(p(2)), patch)
			if err != nil {
				return err
			}
			send(200, res)
			return nil
		case r.Method == http.MethodDelete && p(1) == "events" && p(2) == "" && q.Get("neoKey") != "":
			e, err := d.Calendar.FindByKey(ctx, q.Get("neoKey"))
			if err != nil {
				return err
			}
			if e == nil {
				return errMsg(404, "no event with that key")
			}
			if err := d.Calendar.Remove(ctx, e.ID); err != nil {
				return err
			}
			send(200, map[string]string{"removed": e.ID})
			return nil
		case r.Method == http.MethodDelete && p(1) == "events" && p(2) != "":
			id := unescape(p(2))
			if err := d.Calendar.Remove(ctx, id); err != nil {
				return err
			}
			send(200, map[string]string{"removed": id})
			return nil
		}
	case "incidents":
		if r.Method == http.MethodPost && len(parts) == 1 {
			// Errors a recipe detects itself (a source down for an hour) rather than by exiting non-zero.
			b, err := body()
			if err != nil {
				return err
			}
			if !truthy(b["key"]) || !truthy(b["summary"]) {
				return errMsg(400, "key and summary required")
			}
			threshold := 1
			if n, ok := b["threshold"].(float64); ok && n >= 1 {
				threshold = int(n)
			}
			if d.Report != nil {
				d.Report(incidents.Report{Key: str(b["key"]), Summary: str(b["summary"]), Detail: optStr(b, "detail"), Cause: optStr(b, "cause"), Threshold: threshold})
			}
			send(202, map[string]bool{"reported": true})
			return nil
		}
	case "notify":
		if r.Method == http.MethodPost {
			// Scheduled jobs post through here rather than straight to Matrix, so that what
			// Hanz sees and what the manager knows about cannot drift apart.
			b, err := body()
			if err != nil {
				return err
			}
			if !truthy(b["roomId"]) || !truthy(b["text"]) {
				return errMsg(400, "roomId and text required")
			}
			if err := d.Notify(str(b["roomId"]), str(b["text"]), optStr(b, "source")); err != nil {
				return err
			}
			send(200, map[string]bool{"posted": true})
			return nil
		}
	case "sites":
		if r.Method == http.MethodGet && len(parts) == 1 {
			out := []map[string]any{}
			for _, s := range d.Sites.Sites() {
				m := pubJSON(s)
				m["credentials"] = d.Sites.HasCredentials(s.Site)
				out = append(out, m)
			}
			send(200, out)
			return nil
		}
		if r.Method == http.MethodPost && p(1) == "code-sent" {
			b, err := body()
			if err != nil {
				return err
			}
			d.Sites.CodeSent(str(b["host"]))
			send(200, map[string]bool{"ok": true})
			return nil
		}
		if r.Method == http.MethodPost && (p(1) == "login" || p(1) == "relogin") {
			b, err := body()
			if err != nil {
				return err
			}
			key := ""
			if b["site"] != nil {
				key = str(b["site"])
			} else if b["host"] != nil {
				key = str(b["host"])
			}
			if key == "" {
				return errMsg(400, "site or host required")
			}
			if p(1) == "relogin" {
				// Fire-and-forget for the sidecar. AutoLogin tells Hanz about a failed
				// login itself, so only an unreadable credential file is alerted here.
				go func() {
					if _, err := d.Sites.AutoLogin(context.WithoutCancel(ctx), key); err != nil {
						d.Alert("🔐 auto re-login failed: " + err.Error())
					}
				}()
				send(202, map[string]bool{"started": true})
				return nil
			}
			login := d.Sites.AutoLogin
			if b["asked"] == true {
				login = d.Sites.Login
			}
			res, err := login(ctx, key)
			if err != nil {
				return err
			}
			status := 200
			if !res.OK {
				status = 502
				if strings.HasPrefix(res.Message, "no login configured") {
					status = 404
				}
			}
			send(status, res)
			return nil
		}
	case "settings":
		if r.Method == http.MethodGet && len(parts) == 1 {
			list, err := d.Settings.List()
			if err != nil {
				return err
			}
			send(200, list)
			return nil
		}
		key := strings.Join(parts[1:], "/")
		if key == "" {
			return errMsg(400, "key required")
		}
		key = unescape(key)
		switch r.Method {
		case http.MethodPut:
			b, err := body()
			if err != nil {
				return err
			}
			v, err := d.Settings.Set(key, b["value"])
			if err != nil {
				return errMsg(400, err.Error())
			}
			send(200, map[string]any{"key": key, "value": v})
			return nil
		case http.MethodDelete:
			ok, err := d.Settings.Reset(key)
			if err != nil {
				return err
			}
			send(200, map[string]any{"key": key, "reset": ok})
			return nil
		case http.MethodGet:
			v := d.Settings.Get(key)
			if _, known := settings.Lookup(key); v == nil && !known {
				// JSON.stringify drops an undefined value: an unknown, unset key has none.
				send(200, map[string]any{"key": key})
				return nil
			}
			send(200, map[string]any{"key": key, "value": v})
			return nil
		}
	}
	return errMsg(404, "not found")
}

var (
	usageLogMu sync.Mutex
	usageLogAt time.Time
)

func reportClaudeUsage(u Usage, taskID int64, body []byte) {
	if u == nil {
		return
	}
	limits := tasks.ClaudeStatusLimits(body)
	if limits == nil {
		if bytes.Contains(body, []byte(`"rate_limits"`)) {
			usageLogMu.Lock()
			shouldLog := time.Since(usageLogAt) >= time.Minute
			if shouldLog {
				usageLogAt = time.Now()
			}
			usageLogMu.Unlock()
			if shouldLog {
				log.Printf("[usage] task #%d payload contained rate_limits but parsed nil: %s", taskID, tasks.SliceUTF16(strings.TrimSpace(string(body)), 240))
			}
		}
		return
	}
	u.Report(tasks.AgentClaude, limits)
}

// unescape decodes a path segment; Node's URL left them encoded, but every caller
// passes plain ids, and Google ids never contain escapes.
func unescape(s string) string {
	if u, err := urlPathUnescape(s); err == nil {
		return u
	}
	return s
}

// pubJSON turns a struct into a map through its JSON form, to add fields.
func pubJSON(v any) map[string]any {
	b, _ := json.Marshal(v)
	m := map[string]any{}
	json.Unmarshal(b, &m)
	return m
}
