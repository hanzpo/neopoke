package daemon

// The board's API (hq.hanzpo.com). Listens on loopback; `tailscale serve`
// publishes it to the tailnet only, at https://neopoke.<tailnet>.ts.net. Every /api
// request carries a Google ID token for an allowed email. It also takes durable-task
// hook reports from the Mac, which has no loopback path to the daemon.

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"github.com/hanzpo/neopoke/apps/agent/internal/devices"
	"github.com/hanzpo/neopoke/apps/agent/internal/googleid"
	"github.com/hanzpo/neopoke/apps/agent/internal/jobs"
	"github.com/hanzpo/neopoke/apps/agent/internal/media"
	"github.com/hanzpo/neopoke/apps/agent/internal/projects"
	"github.com/hanzpo/neopoke/apps/agent/internal/settings"
	"github.com/hanzpo/neopoke/apps/agent/internal/sites"
	"github.com/hanzpo/neopoke/apps/agent/internal/tasks"
	"github.com/hanzpo/neopoke/apps/agent/internal/usage"
	"github.com/hanzpo/neopoke/apps/agent/internal/vault"
)

// BoardURL is where the board lives, for links back into it from chat.
var BoardURL = envOr("NEOPOKE_BOARD_URL", "https://hq.hanzpo.com")

func envOr(k, def string) string {
	if v, ok := os.LookupEnv(k); ok {
		return v
	}
	return def
}

// TaskLink is a markdown link that opens a task on the board (or in the iOS app,
// which catches it). base "" means BoardURL.
func TaskLink(id int64, base string) string {
	if base == "" {
		base = BoardURL
	}
	return fmt.Sprintf("[Open task →](%s/?task=%d)", base, id)
}

// Durable is what the APIs need of the durable-task controller.
type Durable interface {
	Authorize(id int64, token string) bool
	Hook(id int64, token string, body tasks.HookBody) bool
	Pump()
	Message(id int64, text string, pictures []tasks.Picture) (string, error)
	Stop(id int64) (string, error)
	Shell(id int64, command string) (string, error)
	Keys(id int64, pane int, keys []string) (string, error)
	Dev(id int64, command string) (string, error)
	Close(id int64) string
	Capture(id int64, pane, lines int) (string, error)
	Transcript(id int64, limit int) ([]tasks.TranscriptEntry, error)
	Draft(id int64) (string, error)
	// Term is a pane of a task's window as a terminal, and its block.
	Term(id int64, pane int) (*tasks.Rex, string, error)
	// OpenLogin is the terminal command that signs Claude Code in on host.
	OpenLogin(host string) (string, error)
	// RemoveWorktree forces removal of a task's kept git worktree.
	RemoveWorktree(id int64) (string, error)
}

// Runner is what the APIs need of the ephemeral worker runner.
type Runner interface {
	Pump()
	Message(id int64, text string, pictures []tasks.Picture) string
	Stop(id int64) string
}

// Verifier checks a Google ID token; nil identity means not allowed.
type Verifier interface {
	Verify(ctx context.Context, token string) (*googleid.Identity, error)
}

// Usage is the usage readings for the home page.
type Usage interface {
	Report(agent string, l *usage.Limits)
	Snapshot(ctx context.Context) usage.Snapshot
}

// ChatTurn is one turn of a channel's history.
type ChatTurn struct {
	ID     int64    `json:"id"`
	Role   string   `json:"role"`
	Text   string   `json:"text"`
	TS     string   `json:"ts"`
	Images []string `json:"images,omitempty"`
}

// ChatView is a channel's recent turns.
type ChatView struct {
	Room  *string    `json:"room"`
	Busy  bool       `json:"busy"`
	Turns []ChatTurn `json:"turns"`
	// More is true when there are older turns before the first one here.
	More bool `json:"more"`
}

// ChannelLast is the newest turn of a channel, for the list.
type ChannelLast struct {
	Role string `json:"role"`
	Text string `json:"text"`
	TS   string `json:"ts"`
}

// ChannelView is one channel for the apps.
type ChannelView struct {
	ID    string       `json:"id"`
	Name  string       `json:"name"`
	Kind  string       `json:"kind"`
	Muted bool         `json:"muted"`
	Busy  bool         `json:"busy"`
	Last  *ChannelLast `json:"last"`
}

// BoardChat is talking to neo (the gatekeeper) from the board, in the same room as Matrix.
type BoardChat interface {
	// Turns are a channel's recent turns, or those before turn id before when it is not 0;
	// the main channel when room is "" or not a channel.
	Turns(room string, before int64) ChatView
	// Send queues a message; images are the raw bytes the app sent (the daemon checks them).
	Send(text, room string, images [][]byte) error
	Media(id string) *media.Image
	Channels() []ChannelView
	Mute(room string, muted bool) bool
}

// Logins is neo's own website logins, for the board's Logins view.
type Logins interface {
	Status() []sites.State
	Start(siteOrHost string) bool
	Check(ctx context.Context, siteOrHost string) (sites.State, error)
	EnterCode(ctx context.Context, code string) error
	Live(ctx context.Context) (map[string]any, error)
	Shot(ctx context.Context) ([]byte, error)
}

// Pictures is where pictures sent to tasks are kept.
type Pictures interface {
	Save(data []byte, maxBytes int) (*media.Image, error)
	Path(id string) string
}

// BoardDeps are the board API's dependencies. Usage, Devices, Chat, Pictures and Logins are optional.
type BoardDeps struct {
	// Ctx is the daemon lifecycle context; canceling it shuts down background SSE loops.
	Ctx          context.Context
	Store        *tasks.Store
	Runner       Runner
	Durable      Durable
	Verifier     Verifier
	ChooseKind   func(ctx context.Context, goal, context string) string
	DefaultAgent func() string
	// Offered are the agents new tasks may use (nil: all of them).
	Offered func() []string
	// DefaultRoom is the Matrix room new board-created tasks report back to ("" when none yet).
	DefaultRoom func() string
	Audit       func(entry map[string]any)
	// Origins may call the API from a browser.
	Origins  []string
	Usage    Usage
	Devices  *devices.Store
	Chat     BoardChat
	Pictures Pictures
	Logins   Logins
	// Vault is Hanz's notes (nil when the box has no nsync clone); Canvas the agents
	// canvas layout; Today the Today page's other sources.
	Vault  *vault.Vault
	Canvas *Canvas
	// Jobs is the job tracker; Filler fills applications in for review.
	Jobs   *jobs.Store
	Filler *jobs.Filler
	// Projects is the GitHub repository index and gh wrapper.
	Projects *projects.Service
	// Browsers are the box's Chrome tabs, to watch and take over.
	Browsers *Browsers
	// Reader is Miniflux, the feed reader.
	Reader *Reader
	Today    TodayDeps
	// Settings are the daemon's tunables, for the board's settings dialog.
	Settings *settings.Store
}

// maxBody leaves room for MaxImages pictures as base64 plus the text.
const maxBody = (media.MaxImages*media.MaxImageBytes*4+2)/3 + 1024*1024

// pictures are the `images` of a request body (base64, data URLs allowed) as bytes.
func pictures(b map[string]any) ([][]byte, error) {
	var raw []any
	if arr, ok := b["images"].([]any); ok {
		raw = arr
	}
	if len(raw) > media.MaxImages {
		return nil, &media.BadImage{Msg: fmt.Sprintf("at most %d images per message", media.MaxImages)}
	}
	out := make([][]byte, 0, len(raw))
	for _, i := range raw {
		s, ok := i.(string)
		if !ok {
			return nil, &media.BadImage{Msg: "images must be base64 strings"}
		}
		out = append(out, decodeBase64(dataURLPrefix.ReplaceAllString(s, "")))
	}
	for _, i := range out {
		if len(i) > media.MaxImageBytes {
			return nil, &media.BadImage{Msg: fmt.Sprintf("each image must be under %d MB", media.MaxImageBytes/1024/1024)}
		}
	}
	return out, nil
}

var dataURLPrefix = regexp.MustCompile(`^data:[^,]*,`)

// decodeBase64 is Node's lenient Buffer.from(s, "base64"): url-safe letters
// allowed, whitespace and stray characters skipped, padding optional, stops at "=".
func decodeBase64(s string) []byte {
	var b strings.Builder
	for _, c := range s {
		switch {
		case c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z', c >= '0' && c <= '9', c == '+', c == '/':
			b.WriteRune(c)
		case c == '-':
			b.WriteByte('+')
		case c == '_':
			b.WriteByte('/')
		case c == '=':
			goto done
		}
	}
done:
	clean := b.String()
	if len(clean)%4 == 1 {
		clean = clean[:len(clean)-1]
	}
	out, _ := base64.RawStdEncoding.DecodeString(clean)
	return out
}

// Board is the board's HTTP handler.
type Board struct {
	deps    BoardDeps
	hubOnce sync.Once
	streams *streamHub
}

// NewBoard makes the handler.
func NewBoard(deps BoardDeps) *Board { return &Board{deps: deps} }

// StartBoard listens on 127.0.0.1:port (0 picks one) and serves the board API.
func StartBoard(deps BoardDeps, port int) (addr int, closeFn func(), err error) {
	ln, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(port))
	if err != nil {
		return 0, nil, err
	}
	srv := &http.Server{Handler: NewBoard(deps)}
	go srv.Serve(ln)
	return ln.Addr().(*net.TCPAddr).Port, func() { srv.Close() }, nil
}

func (bd *Board) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	d := bd.deps
	origin := r.Header.Get("origin")
	cors := map[string]string{}
	for _, o := range d.Origins {
		if o == origin {
			cors = map[string]string{
				"access-control-allow-origin":  origin,
				"access-control-allow-headers": "authorization, content-type",
				"access-control-allow-methods": "GET, POST, PUT, DELETE, OPTIONS",
				// Chrome asks before a public page talks to a private (tailnet) address.
				"access-control-allow-private-network": "true",
				"vary":                                 "origin",
			}
			break
		}
	}
	send := func(status int, data any) { writeJSON(w, status, data, cors) }
	defer func() {
		if rec := recover(); rec != nil {
			send(500, map[string]string{"error": fmt.Sprint(rec)})
		}
	}()
	err := bd.handle(w, r, cors, send)
	if err == nil {
		return
	}
	var bad *media.BadImage
	switch {
	case errors.Is(err, errTooLarge):
		send(413, map[string]string{"error": err.Error()})
	case errors.As(err, &bad):
		send(400, map[string]string{"error": bad.Msg})
	default:
		send(500, map[string]string{"error": err.Error()})
	}
}

func (bd *Board) body(r *http.Request) (map[string]any, error) { return readBody(r, maxBody) }

func (bd *Board) handle(w http.ResponseWriter, r *http.Request, cors map[string]string, send func(int, any)) error {
	d := bd.deps
	ctx := r.Context()
	if r.Method == http.MethodOptions {
		for k, v := range cors {
			w.Header().Set(k, v)
		}
		w.WriteHeader(204)
		return nil
	}
	raw := splitPath(r.URL.EscapedPath())
	parts := make([]string, len(raw))
	for i, p := range raw {
		// The pathname as Node sees it: still percent-encoded; routes that take ids decode them.
		parts[i] = p
	}
	p := func(i int) string { return part(parts, i) }
	decoded := func(i int) string {
		s, err := url.PathUnescape(p(i))
		if err != nil {
			return p(i)
		}
		return s
	}

	if r.Method == http.MethodPost && p(0) == "durable" && p(2) == "usage" {
		id, _ := pathID(p(1))
		if !d.Durable.Authorize(id, r.Header.Get("x-neopoke-hook")) {
			send(401, map[string]string{"error": "unauthorized"})
			return nil
		}
		b, _ := io.ReadAll(io.LimitReader(r.Body, maxBody))
		reportClaudeUsage(d.Usage, id, b)
		send(200, map[string]bool{"ok": true})
		return nil
	}
	if r.Method == http.MethodPost && p(0) == "durable" && p(2) == "hook" {
		id, _ := pathID(p(1))
		ok := d.Durable.Hook(id, r.Header.Get("x-neopoke-hook"), hookBody(r))
		if ok {
			send(200, map[string]bool{"ok": true})
		} else {
			send(401, map[string]string{"error": "unauthorized"})
		}
		return nil
	}
	if p(0) != "api" {
		send(404, map[string]string{"error": "not found"})
		return nil
	}

	auth := r.Header.Get("authorization")
	bearer := ""
	if strings.HasPrefix(auth, "Bearer ") {
		bearer = auth[7:]
	} else if ps := strings.Split(r.Header.Get("sec-websocket-protocol"), ","); len(ps) == 2 && strings.TrimSpace(ps[0]) == "bearer" {
		// A browser can't set headers on a WebSocket, so the token rides as a subprotocol.
		bearer = strings.TrimSpace(ps[1])
	}
	var device *devices.Device
	if strings.HasPrefix(bearer, devices.Prefix) && d.Devices != nil {
		dev, err := d.Devices.Verify(bearer)
		if err != nil {
			return err
		}
		device = dev
	}
	var who any
	whoEmail := ""
	if device != nil {
		whoEmail = "device:" + device.Name
		who = map[string]any{"email": whoEmail, "device": device.ID}
	} else if bearer != "" && !strings.HasPrefix(bearer, devices.Prefix) {
		id, err := d.Verifier.Verify(ctx, bearer)
		if err != nil {
			return err
		}
		if id != nil {
			who, whoEmail = id, id.Email
		}
	} else if bearer != "" {
		// A device token with no device store behind it: verify as a Google token, like the TS.
		id, err := d.Verifier.Verify(ctx, bearer)
		if err != nil {
			return err
		}
		if id != nil {
			who, whoEmail = id, id.Email
		}
	}
	if who == nil {
		send(401, map[string]string{"error": "sign in with an allowed Google account"})
		return nil
	}
	if r.Method == http.MethodPost && d.Audit != nil {
		d.Audit(map[string]any{"actor": "board:" + whoEmail, "method": r.Method, "path": r.URL.EscapedPath()})
	}

	if p(1) == "me" {
		send(200, who)
		return nil
	}
	if p(1) == "devices" && p(2) == "push" && r.Method == http.MethodPost && d.Devices != nil {
		// The app registers its own APNs token, so it is tied to the device that sent it.
		if device == nil {
			send(403, map[string]string{"error": "only a paired device registers for push"})
			return nil
		}
		b, err := bd.body(r)
		if err != nil {
			return err
		}
		token := ""
		if b["token"] != nil {
			token = str(b["token"])
		}
		if !apnsToken.MatchString(token) {
			send(400, map[string]string{"error": "token must be the hex APNs device token"})
			return nil
		}
		if err := d.Devices.SetPush(device.ID, strings.ToLower(token), b["sandbox"] == true); err != nil {
			return err
		}
		send(200, map[string]bool{"ok": true})
		return nil
	}
	if p(1) == "devices" && d.Devices != nil {
		// Pairing and revoking need a real Google sign-in, never another device token.
		if device != nil {
			send(403, map[string]string{"error": "manage devices from the web board"})
			return nil
		}
		if r.Method == http.MethodGet {
			list, err := d.Devices.List()
			if err != nil {
				return err
			}
			send(200, list)
			return nil
		}
		if r.Method == http.MethodPost && p(2) == "" {
			b, err := bd.body(r)
			if err != nil {
				return err
			}
			name := "device"
			if b["name"] != nil {
				name = str(b["name"])
			}
			paired, err := d.Devices.Pair(name)
			if err != nil {
				return err
			}
			send(201, paired)
			return nil
		}
		if r.Method == http.MethodPost && p(3) == "revoke" {
			id, _ := pathID(p(2))
			ok, err := d.Devices.Revoke(id)
			if err != nil {
				return err
			}
			send(200, map[string]bool{"ok": ok})
			return nil
		}
	}
	if p(1) == "agents" && p(2) == "" {
		def := tasks.DefaultAgent
		if d.DefaultAgent != nil {
			def = d.DefaultAgent()
		}
		out := []map[string]any{}
		for _, id := range bd.offered() {
			out = append(out, map[string]any{"id": id, "name": tasks.AgentByID(id).Name(), "default": id == def})
		}
		send(200, out)
		return nil
	}
	if p(1) == "agents" && p(2) == "login" && r.Method == http.MethodPost {
		b, err := bd.body(r)
		if err != nil {
			return err
		}
		command, err := d.Durable.OpenLogin(str(b["host"]))
		if err != nil {
			send(400, map[string]string{"error": err.Error()})
			return nil
		}
		send(200, map[string]string{"command": command})
		return nil
	}
	if p(1) == "jobs" && d.Jobs != nil {
		var sheet func() string
		if d.Settings != nil {
			sheet = func() string { return d.Settings.String("jobs.sheet") }
		}
		return handleJobs(d.Jobs, d.Filler, sheet, w, r, p, send)
	}
	if p(1) == "projects" && d.Projects != nil {
		return handleProjects(d.Projects, bd.createTask, bd.body, r, parts, 2, send)
	}
	if p(1) == "browser" && d.Browsers != nil {
		return d.Browsers.handle(w, r, p, cors, send)
	}
	if p(1) == "reader" && d.Reader != nil {
		return d.Reader.handle(w, r, cors, send)
	}
	if p(1) == "settings" && d.Settings != nil {
		if r.Method == http.MethodGet {
			list, err := d.Settings.List()
			if err != nil {
				return err
			}
			send(200, list)
			return nil
		}
		b, err := bd.body(r)
		if err != nil {
			return err
		}
		key := str(b["key"])
		if _, known := settings.Lookup(key); !known {
			send(400, map[string]string{"error": "unknown setting"})
			return nil
		}
		switch {
		case r.Method == http.MethodPost && p(2) == "":
			v, err := d.Settings.Set(key, b["value"])
			if err != nil {
				send(400, map[string]string{"error": err.Error()})
				return nil
			}
			send(200, map[string]any{"key": key, "value": v})
		case r.Method == http.MethodPost && p(2) == "reset":
			if _, err := d.Settings.Reset(key); err != nil {
				return err
			}
			send(200, map[string]any{"key": key, "value": d.Settings.Get(key)})
		default:
			send(404, map[string]string{"error": "not found"})
		}
		return nil
	}
	if p(1) == "usage" {
		if d.Usage != nil {
			send(200, d.Usage.Snapshot(ctx))
		} else {
			send(200, map[string]any{})
		}
		return nil
	}
	if p(1) == "channels" && d.Chat != nil {
		if r.Method == http.MethodGet && p(2) == "" {
			send(200, d.Chat.Channels())
			return nil
		}
		if r.Method == http.MethodPost && p(3) == "mute" {
			b, err := bd.body(r)
			if err != nil {
				return err
			}
			send(200, map[string]bool{"ok": d.Chat.Mute(decoded(2), truthy(b["muted"]))})
			return nil
		}
	}
	if p(1) == "chat" && d.Chat != nil {
		if r.Method == http.MethodGet && p(2) == "media" {
			var m *media.Image
			if p(3) != "" {
				m = d.Chat.Media(decoded(3))
			}
			if m == nil {
				send(404, map[string]string{"error": "not found"})
				return nil
			}
			h := w.Header()
			h.Set("content-type", m.Mime)
			h.Set("content-length", strconv.Itoa(len(m.Data)))
			h.Set("cache-control", "private, max-age=31536000, immutable")
			h.Set("x-content-type-options", "nosniff")
			for k, v := range cors {
				h.Set(k, v)
			}
			w.WriteHeader(200)
			w.Write(m.Data)
			return nil
		}
		if r.Method == http.MethodGet {
			before, _ := strconv.ParseInt(r.URL.Query().Get("before"), 10, 64)
			send(200, d.Chat.Turns(r.URL.Query().Get("room"), before))
			return nil
		}
		if r.Method == http.MethodPost {
			b, err := bd.body(r)
			if err != nil {
				return err
			}
			text := ""
			if s, ok := b["text"].(string); ok {
				text = strings.TrimSpace(s)
			}
			images, err := pictures(b)
			if err != nil {
				return err
			}
			if text == "" && len(images) == 0 {
				send(400, map[string]string{"error": "text or an image required"})
				return nil
			}
			if d.DefaultRoom() == "" {
				send(409, map[string]string{"error": "no chat room yet; message neo in Matrix once first"})
				return nil
			}
			if err := d.Chat.Send(text, optStr(b, "room"), images); err != nil {
				return err
			}
			send(202, map[string]bool{"ok": true})
			return nil
		}
	}
	if p(1) == "logins" && d.Logins != nil {
		return bd.logins(w, r, cors, send, p, decoded)
	}
	if handled, err := bd.handleLife(w, r, p, cors, send); handled || err != nil {
		return err
	}
	if p(1) != "tasks" {
		send(404, map[string]string{"error": "not found"})
		return nil
	}
	if p(2) == "hide-finished" && r.Method == http.MethodPost {
		b, err := bd.body(r)
		if err != nil {
			return err
		}
		kind := ""
		if b["kind"] == tasks.Durable || b["kind"] == tasks.Ephemeral {
			kind = b["kind"].(string)
		}
		send(200, map[string]int{"hidden": d.Store.HideFinished(kind)})
		return nil
	}

	if len(parts) == 2 && r.Method == http.MethodGet {
		list := d.Store.Recent(150)
		out := make([]map[string]any, len(list))
		for i, t := range list {
			out[i] = boardTask(t, nil)
		}
		send(200, out)
		return nil
	}
	if len(parts) == 2 && r.Method == http.MethodPost {
		b, err := bd.body(r)
		if err != nil {
			return err
		}
		status, out, err := bd.createTask(ctx, b)
		if err != nil {
			return err
		}
		send(status, out)
		return nil
	}

	id, okID := pathID(p(2))
	var t *tasks.Task
	if okID {
		t = d.Store.Get(id)
	}
	if t == nil {
		send(404, map[string]string{"error": "not found"})
		return nil
	}
	durable := t.Kind == tasks.Durable
	action := p(3)

	if r.Method == http.MethodGet && action == "" {
		send(200, boardTask(t, map[string]any{"events": d.Store.Events(id, 200)}))
		return nil
	}
	if r.Method == http.MethodGet && action == "transcript" {
		if durable {
			entries, err := d.Durable.Transcript(id, 0)
			if err != nil {
				return err
			}
			send(200, nonNil(entries))
		} else {
			send(200, nonNil(tasks.LogWithPictures(d.Store.Log(id, 400))))
		}
		return nil
	}
	// The reply the agent is writing right now, off its screen: the transcript only has finished ones.
	if r.Method == http.MethodGet && action == "draft" {
		text := ""
		if durable {
			s, err := d.Durable.Draft(id)
			if err != nil {
				return err
			}
			text = s
		}
		send(200, map[string]string{"text": text})
		return nil
	}
	if r.Method == http.MethodGet && action == "term" && durable {
		rx, block, err := d.Durable.Term(id, paneOf(r))
		if err != nil {
			send(409, map[string]string{"error": err.Error()})
			return nil
		}
		return serveTerm(w, r, rx, block)
	}
	if r.Method == http.MethodGet && action == "screen" {
		screen := ""
		if durable {
			s, err := d.Durable.Capture(id, paneOf(r), 200)
			if err != nil {
				return err
			}
			screen = s
		}
		send(200, map[string]string{"screen": screen})
		return nil
	}
	if r.Method != http.MethodPost {
		send(405, map[string]string{"error": "method not allowed"})
		return nil
	}
	b, err := bd.body(r)
	if err != nil {
		return err
	}
	switch action {
	case "message":
		text := ""
		if s, ok := b["text"].(string); ok {
			text = strings.TrimSpace(s)
		}
		raw, err := pictures(b)
		if err != nil {
			return err
		}
		if text == "" && len(raw) == 0 {
			send(400, map[string]string{"error": "text or an image required"})
			return nil
		}
		if len(raw) > 0 && d.Pictures == nil {
			send(400, map[string]string{"error": "this daemon takes no pictures"})
			return nil
		}
		var saved []tasks.Picture
		for _, data := range raw {
			img, err := d.Pictures.Save(data, 0)
			if err != nil {
				return err
			}
			saved = append(saved, tasks.Picture{Mime: img.Mime, Data: img.Data, Path: d.Pictures.Path(img.ID)})
		}
		var msg string
		if durable {
			msg, err = d.Durable.Message(id, text, saved)
			if err != nil {
				return err
			}
		} else {
			msg = d.Runner.Message(id, text, saved)
		}
		send(200, map[string]string{"message": msg})
		return nil
	case "hide":
		send(200, map[string]bool{"ok": d.Store.SetHidden(id, b["hidden"] != false)})
		return nil
	case "stop":
		var msg string
		if durable {
			msg, err = d.Durable.Stop(id)
			if err != nil {
				return err
			}
		} else {
			msg = d.Runner.Stop(id)
		}
		send(200, map[string]string{"message": msg})
		return nil
	}
	if !durable {
		send(400, map[string]string{"error": "only durable tasks have a terminal"})
		return nil
	}
	switch action {
	case "shell":
		if !truthy(b["command"]) {
			send(400, map[string]string{"error": "command required"})
			return nil
		}
		msg, err := d.Durable.Shell(id, str(b["command"]))
		if err != nil {
			return err
		}
		send(200, map[string]string{"message": msg})
		return nil
	case "keys":
		keys := strList(b["keys"])
		if len(keys) == 0 {
			send(400, map[string]string{"error": "keys required"})
			return nil
		}
		msg, err := d.Durable.Keys(id, paneIn(b), keys)
		if err != nil {
			send(400, map[string]string{"error": err.Error()})
			return nil
		}
		send(200, map[string]string{"message": msg})
		return nil
	case "dev":
		msg, err := d.Durable.Dev(id, optStr(b, "command"))
		if err != nil {
			return err
		}
		send(200, map[string]string{"message": msg})
		return nil
	case "close":
		send(200, map[string]string{"message": d.Durable.Close(id)})
		return nil
	case "start":
		if !d.Store.StartBacklog(id) {
			send(409, map[string]string{"error": "only backlog tasks can be started"})
			return nil
		}
		d.Durable.Pump()
		send(200, boardTask(d.Store.Get(id), nil))
		return nil
	case "edit":
		var u tasks.BacklogUpdate
		if s, ok := b["goal"].(string); ok {
			u.Goal = &s
		}
		if s, ok := b["host"].(string); ok {
			u.Host = &s
		}
		if s, ok := b["agent"].(string); ok {
			if err := checkOffered(s, bd.offered()); err != nil {
				send(400, map[string]string{"error": err.Error()})
				return nil
			}
			u.Agent = &s
		}
		if s, ok := b["repo"].(string); ok {
			r := s
			if r != "" && d.Projects != nil {
				if p := d.Projects.Store.Get(r); p != nil {
					r = p.FullName
				}
			}
			u.Repo = &r
		}
		if s, ok := b["cwd"].(string); ok {
			u.Cwd = &s
		}
		if v, ok := b["main_checkout"].(bool); ok {
			u.MainCheckout = &v
		}
		updated, err := d.Store.UpdateBacklog(id, u)
		if err != nil {
			send(400, map[string]string{"error": err.Error()})
			return nil
		}
		send(200, boardTask(updated, nil))
		return nil
	case "delete":
		if !d.Store.DeleteBacklog(id) {
			send(409, map[string]string{"error": "only backlog tasks can be deleted"})
			return nil
		}
		send(200, map[string]bool{"ok": true})
		return nil
	case "remove-worktree":
		msg, err := d.Durable.RemoveWorktree(id)
		if err != nil {
			return err
		}
		send(200, map[string]string{"message": msg})
		return nil
	}
	send(404, map[string]string{"error": "not found"})
	return nil
}

// logins serves /api/logins: every site's state plus what the browser's login is doing,
// the latest picture of it, starting a login or a session check, and the Duo passcode.
func (bd *Board) logins(w http.ResponseWriter, r *http.Request, cors map[string]string, send func(int, any), p func(int) string, decoded func(int) string) error {
	d := bd.deps
	ctx := r.Context()
	switch {
	case r.Method == http.MethodGet && p(2) == "":
		live, err := d.Logins.Live(ctx)
		out := map[string]any{"sites": d.Logins.Status(), "live": live, "browser": err == nil}
		send(200, out)
		return nil
	case r.Method == http.MethodGet && p(2) == "shot":
		shot, err := d.Logins.Shot(ctx)
		if err != nil {
			send(502, map[string]string{"error": err.Error()})
			return nil
		}
		if shot == nil {
			send(404, map[string]string{"error": "no picture yet"})
			return nil
		}
		h := w.Header()
		h.Set("content-type", "image/jpeg")
		h.Set("content-length", strconv.Itoa(len(shot)))
		h.Set("cache-control", "no-store")
		for k, v := range cors {
			h.Set(k, v)
		}
		w.WriteHeader(200)
		w.Write(shot)
		return nil
	case r.Method == http.MethodPost && p(2) == "code":
		b, err := bd.body(r)
		if err != nil {
			return err
		}
		code := ""
		if s, ok := b["code"].(string); ok {
			code = sites.Passcode(s)
		}
		if code == "" {
			send(400, map[string]string{"error": "a Duo passcode is 4 to 10 digits"})
			return nil
		}
		if err := d.Logins.EnterCode(ctx, code); err != nil {
			send(409, map[string]string{"error": err.Error()})
			return nil
		}
		send(200, map[string]bool{"ok": true})
		return nil
	case r.Method == http.MethodPost && p(3) == "login":
		if !d.Logins.Start(decoded(2)) {
			send(404, map[string]string{"error": "no login configured for " + decoded(2)})
			return nil
		}
		send(202, map[string]bool{"started": true})
		return nil
	case r.Method == http.MethodPost && p(3) == "check":
		st, err := d.Logins.Check(ctx, decoded(2))
		if errors.Is(err, sites.ErrBusy) {
			send(409, map[string]string{"error": err.Error()})
			return nil
		}
		if err != nil {
			send(502, map[string]string{"error": err.Error()})
			return nil
		}
		send(200, st)
		return nil
	}
	send(404, map[string]string{"error": "not found"})
	return nil
}

var apnsToken = regexp.MustCompile(`(?i)^[0-9a-f]{32,200}$`)

// boardTask is a task for the board: no hook token, and its attach command (null for workers).
// createTask starts a task from a board request body (goal, context, kind, host, cwd,
// agent): the status and body to answer with, the task's map on success.
func (bd *Board) createTask(ctx context.Context, b map[string]any) (int, map[string]any, error) {
	d := bd.deps
	room := d.DefaultRoom()
	if !truthy(b["goal"]) {
		return 400, map[string]any{"error": "goal required"}, nil
	}
	if room == "" {
		return 409, map[string]any{"error": "no chat room to report to yet; message neo once first"}, nil
	}
	goal := str(b["goal"])
	repo, host, repoAgent := resolveRepoOptions(d.Projects, b)
	if repoAgent != "" {
		b["agent"] = repoAgent
	}
	agent := agentOf(b, d.DefaultAgent)
	if err := checkOffered(agent, bd.offered()); err != nil {
		return 400, map[string]any{"error": err.Error()}, nil
	}
	raw, err := pictures(b)
	if err != nil {
		return 0, nil, err
	}
	if len(raw) > 0 && d.Pictures == nil {
		return 400, map[string]any{"error": "this daemon takes no pictures"}, nil
	}
	for _, data := range raw {
		img, err := d.Pictures.Save(data, 0)
		if err != nil {
			return 0, nil, err
		}
		goal += "\n" + media.Marker(d.Pictures.Path(img.ID))
	}
	backlog := b["backlog"] == true
	kind := kindOf(b)
	if backlog || repo != "" {
		kind = tasks.Durable
	}
	if kind == "" {
		kind = d.ChooseKind(ctx, goal, optStr(b, "context"))
	}
	t, err := d.Store.Create(room, goal, optStr(b, "context"), tasks.CreateOptions{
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
	return 201, boardTask(d.Store.Get(t.ID), nil), nil
}

func (bd *Board) offered() []string {
	if bd.deps.Offered != nil {
		return bd.deps.Offered()
	}
	return tasks.AgentIDs()
}

func boardTask(t *tasks.Task, extra map[string]any) map[string]any {
	var attach any
	if t.Kind == tasks.Durable {
		attach = tasks.AttachCommand(t)
	}
	m := pubTask(t, extra)
	m["attach"] = attach
	m["goal"], m["images"] = media.SplitPictures(t.Goal)
	return m
}

func kindOf(b map[string]any) string {
	if k, ok := b["kind"].(string); ok && (k == tasks.Durable || k == tasks.Ephemeral) {
		return k
	}
	return ""
}

func agentOf(b map[string]any, def func() string) string {
	if a, ok := b["agent"].(string); ok && a != "" {
		return a
	}
	if def != nil {
		return def()
	}
	return ""
}

func hostOf(b map[string]any) string {
	if h, ok := b["host"].(string); ok && tasks.IsHost(h) {
		return h
	}
	return ""
}

// paneOf is the ?pane= query: 1 or 2, else 0 (the agent's pane).
// paneIn is the body's pane (0 the agent, 1 shell, 2 dev); anything else is the agent.
func paneIn(b map[string]any) int {
	if f, ok := b["pane"].(float64); ok && (f == 1 || f == 2) {
		return int(f)
	}
	return 0
}

// strList is the body's array of strings; other shapes are empty.
func strList(v any) []string {
	var out []string
	switch x := v.(type) {
	case []any:
		for _, e := range x {
			if s, ok := e.(string); ok {
				out = append(out, s)
			}
		}
	case string:
		if x != "" {
			out = append(out, x)
		}
	}
	return out
}

func paneOf(r *http.Request) int {
	switch intParam(r, "pane", 0) {
	case 1:
		return 1
	case 2:
		return 2
	}
	return 0
}

func hookBody(r *http.Request) tasks.HookBody {
	var hb tasks.HookBody
	b, err := io.ReadAll(io.LimitReader(r.Body, maxBody))
	if err == nil {
		json.Unmarshal(b, &hb)
	}
	return hb
}

func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}
