// Package matrix is a minimal Matrix client-server API client. Zero deps, no E2EE.
// It long-polls /sync, sends markdown messages, joins rooms, shows typing.
package matrix

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/hanzpo/neopoke/apps/agent/internal/media"
)

// MatrixConfig is the bot login, as stored in matrix.json.
type MatrixConfig struct {
	Homeserver  string `json:"homeserver"` // https://matrix.hanzpo.com
	UserID      string `json:"userId"`     // @neopoke:hanzpo.com
	AccessToken string `json:"accessToken"`
	DeviceID    string `json:"deviceId,omitempty"`
	// RetryBaseMs is the first retry delay; doubles per attempt. Only tests need to change it.
	RetryBaseMs int `json:"retryBaseMs,omitempty"`
}

// ImageRef is an m.image event's picture, still on the homeserver; the daemon fetches it.
type ImageRef struct {
	URL  string
	Mime string
	// Size is the advertised size in bytes, 0 when unknown.
	Size int64
}

// RoomMessage is one incoming message.
type RoomMessage struct {
	RoomID    string
	EventID   string
	Sender    string
	Body      string
	Ts        int64 // ms since epoch
	Encrypted bool
	// Images are pictures sent with it, already stored in the workspace.
	Images []*media.Image
	// Image is set for an m.image event; the picture is still on the homeserver.
	Image *ImageRef
}

// MessageHandler receives messages; handlers run in order on the sync goroutine.
type MessageHandler func(m *RoomMessage)

// InviteHandler receives invites; it runs on the sync goroutine.
type InviteHandler func(roomID, inviter string)

// Client talks to one homeserver as one user.
type Client struct {
	hs        string
	UserID    string
	token     string
	retryBase time.Duration
	// syncBackoff is the first delay after a failed sync; tests shrink it.
	syncBackoff time.Duration
	http        *http.Client

	mu             sync.Mutex
	since          *string
	resumed        bool
	onSince        func(string)
	handlers       []MessageHandler
	inviteHandlers []InviteHandler
	stopOnce       sync.Once
	stopCh         chan struct{}
}

// New builds a client from the login.
func New(cfg MatrixConfig) *Client {
	base := time.Second
	if cfg.RetryBaseMs > 0 {
		base = time.Duration(cfg.RetryBaseMs) * time.Millisecond
	}
	return &Client{
		hs:          strings.TrimSuffix(cfg.Homeserver, "/"),
		UserID:      cfg.UserID,
		token:       cfg.AccessToken,
		retryBase:   base,
		syncBackoff: 3 * time.Second,
		// Node's fetch gives up on a silent socket after 5 minutes; so do we.
		http:   &http.Client{Timeout: 5 * time.Minute},
		stopCh: make(chan struct{}),
	}
}

// sleep waits d, or less if ctx ends first.
func sleep(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
	case <-ctx.Done():
	}
}

// encodeURIComponent is JavaScript's: everything but A-Z a-z 0-9 - _ . ! ~ * ' ( ) is escaped.
func encodeURIComponent(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || strings.IndexByte("-_.!~*'()", c) >= 0 {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

// api is a homeserver call with retries. A rate limit, a 5xx or a dropped connection
// is temporary and worth waiting out; anything else is a real error and returns.
func (c *Client) api(ctx context.Context, method, path string, body any, query url.Values, out any) error {
	u := c.hs + path
	if len(query) > 0 {
		u += "?" + query.Encode()
	}
	var payload []byte
	if body != nil {
		var err error
		if payload, err = json.Marshal(body); err != nil {
			return err
		}
	}
	lastError := ""
	for attempt := 0; attempt < 5; attempt++ {
		if attempt > 0 {
			sleep(ctx, min(30*time.Second, c.retryBase*time.Duration(1<<(attempt-1))))
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		var rd io.Reader
		if payload != nil {
			rd = bytes.NewReader(payload)
		}
		req, err := http.NewRequestWithContext(ctx, method, u, rd)
		if err != nil {
			return err
		}
		req.Header.Set("authorization", "Bearer "+c.token)
		if payload != nil {
			req.Header.Set("content-type", "application/json")
		}
		res, err := c.http.Do(req)
		if err != nil {
			lastError = err.Error() // unreachable homeserver, DNS, dropped socket
			continue
		}
		raw, readErr := io.ReadAll(res.Body)
		res.Body.Close()
		if res.StatusCode == http.StatusTooManyRequests {
			// Matrix says how long to wait; respect it rather than guessing.
			var retry struct {
				RetryAfterMs any `json:"retry_after_ms"`
			}
			_ = json.Unmarshal(raw, &retry)
			wait := jsNumber(retry.RetryAfterMs)
			if math.IsNaN(wait) || wait == 0 {
				wait = 2000
			}
			sleep(ctx, time.Duration(math.Min(60_000, wait)*float64(time.Millisecond)))
			lastError = "rate limited"
			continue
		}
		if res.StatusCode >= 500 {
			lastError = strconv.Itoa(res.StatusCode)
			continue
		}
		if res.StatusCode < 200 || res.StatusCode > 299 {
			return fmt.Errorf("matrix %s %s -> %d: %s", method, path, res.StatusCode, sliceUTF16(string(raw), 300))
		}
		if readErr != nil {
			return readErr
		}
		if out == nil {
			return nil
		}
		return json.Unmarshal(raw, out)
	}
	return fmt.Errorf("matrix %s %s failed after retries: %s", method, path, lastError)
}

// OnMessage registers a message handler.
func (c *Client) OnMessage(h MessageHandler) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.handlers = append(c.handlers, h)
}

// OnInvite registers an invite handler.
func (c *Client) OnInvite(h InviteHandler) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.inviteHandlers = append(c.inviteHandlers, h)
}

// Whoami is the logged-in user id.
func (c *Client) Whoami(ctx context.Context) (string, error) {
	var r struct {
		UserID string `json:"user_id"`
	}
	if err := c.api(ctx, "GET", "/_matrix/client/v3/account/whoami", nil, nil, &r); err != nil {
		return "", err
	}
	return r.UserID, nil
}

// JoinRoom joins a room by id or alias and returns the room id.
func (c *Client) JoinRoom(ctx context.Context, roomIDOrAlias string) (string, error) {
	var r struct {
		RoomID string `json:"room_id"`
	}
	// The TS posted no body at all.
	if err := c.api(ctx, "POST", "/_matrix/client/v3/join/"+encodeURIComponent(roomIDOrAlias), nil, nil, &r); err != nil {
		return "", err
	}
	return r.RoomID, nil
}

// CreateRoomOptions are the createRoom fields neo uses.
type CreateRoomOptions struct {
	Name     string
	Topic    string
	Invite   []string
	IsDirect bool
}

// CreateRoom creates an unencrypted private room and returns its id.
func (c *Client) CreateRoom(ctx context.Context, opts CreateRoomOptions) (string, error) {
	invite := opts.Invite
	if invite == nil {
		invite = []string{}
	}
	body := struct {
		Name     string   `json:"name,omitempty"`
		Topic    string   `json:"topic,omitempty"`
		Invite   []string `json:"invite"`
		IsDirect bool     `json:"is_direct"`
		Preset   string   `json:"preset"`
		// deliberately no m.room.encryption -> stays unencrypted so the bot can read it
	}{opts.Name, opts.Topic, invite, opts.IsDirect, "trusted_private_chat"}
	var r struct {
		RoomID string `json:"room_id"`
	}
	if err := c.api(ctx, "POST", "/_matrix/client/v3/createRoom", body, nil, &r); err != nil {
		return "", err
	}
	return r.RoomID, nil
}

// SendText sends markdown as m.text with an HTML formatted_body; returns the event id.
func (c *Client) SendText(ctx context.Context, roomID, text string) (string, error) {
	content := map[string]any{
		"msgtype":        "m.text",
		"body":           text,
		"format":         "org.matrix.custom.html",
		"formatted_body": MdToHTML(text),
	}
	var r struct {
		EventID string `json:"event_id"`
	}
	path := "/_matrix/client/v3/rooms/" + encodeURIComponent(roomID) + "/send/m.room.message/" + uuid.NewString()
	if err := c.api(ctx, "PUT", path, content, nil, &r); err != nil {
		return "", err
	}
	return r.EventID, nil
}

// MediaOptions describe an upload.
type MediaOptions struct {
	Name    string
	Mime    string
	Caption string
}

// SendMedia uploads bytes to Matrix media storage, then sends an image/file event
// with a caption; returns the event id.
func (c *Client) SendMedia(ctx context.Context, roomID string, data []byte, opts MediaOptions) (string, error) {
	u := c.hs + "/_matrix/media/v3/upload?" + url.Values{"filename": {opts.Name}}.Encode()
	req, err := http.NewRequestWithContext(ctx, "POST", u, bytes.NewReader(data))
	if err != nil {
		return "", err
	}
	req.Header.Set("authorization", "Bearer "+c.token)
	req.Header.Set("content-type", opts.Mime)
	res, err := c.http.Do(req)
	if err != nil {
		return "", err
	}
	raw, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode > 299 {
		return "", fmt.Errorf("matrix media upload -> %d: %s", res.StatusCode, sliceUTF16(string(raw), 300))
	}
	var up struct {
		ContentURI string `json:"content_uri"`
	}
	if err := json.Unmarshal(raw, &up); err != nil {
		return "", err
	}
	msgtype := "m.file"
	if strings.HasPrefix(opts.Mime, "image/") {
		msgtype = "m.image"
	}
	body := opts.Caption
	if body == "" {
		body = opts.Name
	}
	content := map[string]any{
		"msgtype":  msgtype,
		"body":     body,
		"filename": opts.Name,
		"url":      up.ContentURI,
		"info":     map[string]any{"mimetype": opts.Mime, "size": len(data)},
	}
	if opts.Caption != "" {
		content["org.matrix.msc1767.caption"] = opts.Caption
	}
	var r struct {
		EventID string `json:"event_id"`
	}
	path := "/_matrix/client/v3/rooms/" + encodeURIComponent(roomID) + "/send/m.room.message/" + uuid.NewString()
	if err := c.api(ctx, "PUT", path, content, nil, &r); err != nil {
		return "", err
	}
	return r.EventID, nil
}

var reMxc = regexp.MustCompile(`^mxc://([^/]+)/([^/?#]+)$`)

// ErrTooLarge is returned by Download for a picture over the limit.
var ErrTooLarge = errors.New("picture too large")

// Download fetches an mxc:// upload, refusing anything over maxBytes. It tries the
// authenticated media API first; older homeservers only have the legacy one.
func (c *Client) Download(ctx context.Context, mxc string, maxBytes int64) ([]byte, error) {
	m := reMxc.FindStringSubmatch(mxc)
	if m == nil {
		return nil, fmt.Errorf("not an mxc url: %s", mxc)
	}
	path := encodeURIComponent(m[1]) + "/" + encodeURIComponent(m[2])
	get := func(u string, auth bool) (*http.Response, error) {
		req, err := http.NewRequestWithContext(ctx, "GET", u, nil)
		if err != nil {
			return nil, err
		}
		if auth {
			req.Header.Set("authorization", "Bearer "+c.token)
		}
		return c.http.Do(req)
	}
	res, err := get(c.hs+"/_matrix/client/v1/media/download/"+path, true)
	if err != nil {
		return nil, err
	}
	if res.StatusCode == 404 || res.StatusCode == 400 {
		res.Body.Close()
		if res, err = get(c.hs+"/_matrix/media/v3/download/"+path, false); err != nil {
			return nil, err
		}
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode > 299 {
		return nil, fmt.Errorf("matrix media download -> %d", res.StatusCode)
	}
	if res.ContentLength > maxBytes {
		return nil, ErrTooLarge
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, ErrTooLarge
	}
	return data, nil
}

// SetTyping shows or clears the typing indicator (30 s timeout). Best-effort: errors are dropped.
func (c *Client) SetTyping(ctx context.Context, roomID string, typing bool) {
	var body any = map[string]any{"typing": false}
	if typing {
		body = map[string]any{"typing": true, "timeout": 30_000}
	}
	path := "/_matrix/client/v3/rooms/" + encodeURIComponent(roomID) + "/typing/" + encodeURIComponent(c.UserID)
	_ = c.api(ctx, "PUT", path, body, nil, nil)
}

// MarkRead sends a read receipt. Best-effort: errors are dropped.
func (c *Client) MarkRead(ctx context.Context, roomID, eventID string) {
	path := "/_matrix/client/v3/rooms/" + encodeURIComponent(roomID) + "/receipt/m.read/" + encodeURIComponent(eventID)
	_ = c.api(ctx, "POST", path, map[string]any{}, nil, nil)
}

// Stop ends Start's loop (and aborts a sync in flight).
func (c *Client) Stop() { c.stopOnce.Do(func() { close(c.stopCh) }) }

// Filter only syncs room messages/members; skips presence, typing, account data noise.
const Filter = `{"room":{"timeline":{"limit":20,"types":["m.room.message","m.room.encrypted"]},"state":{"types":["m.room.member","m.room.encryption"]}},"presence":{"types":[]},"account_data":{"types":[]}}`

// Start does an initial sync to grab a since-token without replaying history, then
// long-polls until Stop or ctx ends. A homeserver that is down must never take the
// daemon with it: both the first sync and the loop back off and keep trying, and only
// the first failure and the recovery are logged, so an outage does not fill the log.
// Resume makes Start carry on from a sync position saved through OnSince, so messages
// sent while the daemon was restarting are still handled. Call it before Start.
func (c *Client) Resume(since string) {
	if since != "" {
		c.since, c.resumed = &since, true
	}
}

// OnSince gets each new sync position once that batch's messages have been handed to
// the handlers. Call it before Start.
func (c *Client) OnSince(f func(string)) { c.onSince = f }

func (c *Client) Start(ctx context.Context) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		select {
		case <-c.stopCh:
			cancel()
		case <-ctx.Done():
		}
	}()
	backoff := c.syncBackoff
	failing := false
	recovered := func() {
		if failing {
			log.Printf("[matrix] sync recovered")
		}
		failing = false
		backoff = c.syncBackoff
	}
	failed := func(err error) {
		if !failing {
			log.Printf("[matrix] sync failing, will keep retrying: %v", err)
		}
		failing = true
	}
	wait := func() {
		sleep(ctx, backoff)
		backoff = min(60*time.Second, backoff*2)
	}

start:
	for ctx.Err() == nil && c.since == nil {
		var raw json.RawMessage
		err := c.api(ctx, "GET", "/_matrix/client/v3/sync", nil, url.Values{"timeout": {"0"}, "filter": {Filter}}, &raw)
		if ctx.Err() != nil {
			return
		}
		if err == nil {
			var s syncResponse
			if err = json.Unmarshal(raw, &s); err == nil {
				c.since = s.NextBatch
				recovered()
				c.handleInvites(&s)
				if c.onSince != nil && s.NextBatch != nil {
					c.onSince(*s.NextBatch)
				}
				continue
			}
		}
		failed(err)
		wait()
	}

	misses := 0
	for ctx.Err() == nil {
		var raw json.RawMessage
		err := c.api(ctx, "GET", "/_matrix/client/v3/sync", nil, url.Values{"since": {*c.since}, "timeout": {"30000"}, "filter": {Filter}}, &raw)
		if ctx.Err() != nil {
			return
		}
		var s syncResponse
		if err == nil {
			err = json.Unmarshal(raw, &s)
		}
		if err != nil {
			failed(err)
			// A saved position the server won't take any more: start fresh, as before it was saved.
			if misses++; c.resumed && misses >= 3 {
				log.Printf("[matrix] the saved sync position failed %d times; starting from now", misses)
				c.since, c.resumed = nil, false
				goto start
			}
			wait()
			continue
		}
		recovered()
		misses, c.resumed = 0, false
		if s.NextBatch != nil {
			c.since = s.NextBatch
		}
		c.handleInvites(&s)
		c.handleJoined(&s)
		if c.onSince != nil && s.NextBatch != nil {
			c.onSince(*s.NextBatch)
		}
	}
}

type syncResponse struct {
	NextBatch *string `json:"next_batch"`
	Rooms     struct {
		Join   json.RawMessage `json:"join"`
		Invite json.RawMessage `json:"invite"`
	} `json:"rooms"`
}

type syncEvent struct {
	Type           string         `json:"type"`
	Sender         any            `json:"sender"`
	StateKey       any            `json:"state_key"`
	EventID        any            `json:"event_id"`
	OriginServerTs any            `json:"origin_server_ts"`
	Content        map[string]any `json:"content"`
}

// orderedEntries walks a JSON object's members in document order (Object.entries
// order), so rooms are handled in the order the homeserver listed them.
func orderedEntries(raw json.RawMessage, fn func(key string, val json.RawMessage)) {
	if len(raw) == 0 {
		return
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return
	}
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return
		}
		key, _ := tok.(string)
		var val json.RawMessage
		if err := dec.Decode(&val); err != nil {
			return
		}
		fn(key, val)
	}
}

func (c *Client) snapshotHandlers() ([]MessageHandler, []InviteHandler) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]MessageHandler(nil), c.handlers...), append([]InviteHandler(nil), c.inviteHandlers...)
}

func (c *Client) handleInvites(s *syncResponse) {
	_, invites := c.snapshotHandlers()
	orderedEntries(s.Rooms.Invite, func(roomID string, val json.RawMessage) {
		var room struct {
			InviteState struct {
				Events []syncEvent `json:"events"`
			} `json:"invite_state"`
		}
		_ = json.Unmarshal(val, &room)
		inviter := "unknown"
		for _, e := range room.InviteState.Events {
			if e.Type == "m.room.member" && e.StateKey == c.UserID {
				if s, ok := e.Sender.(string); ok {
					inviter = s
				}
				break
			}
		}
		for _, h := range invites {
			h(roomID, inviter)
		}
	})
}

func (c *Client) handleJoined(s *syncResponse) {
	handlers, _ := c.snapshotHandlers()
	orderedEntries(s.Rooms.Join, func(roomID string, val json.RawMessage) {
		var room struct {
			Timeline struct {
				Events []syncEvent `json:"events"`
			} `json:"timeline"`
		}
		_ = json.Unmarshal(val, &room)
		events := room.Timeline.Events
		encrypted := false
		for _, e := range events {
			if e.Type == "m.room.encrypted" {
				encrypted = true
			}
		}
		for _, e := range events {
			if e.Type != "m.room.message" {
				continue
			}
			if e.Sender == c.UserID {
				continue
			}
			msgtype, _ := e.Content["msgtype"].(string)
			if msgtype != "m.text" && msgtype != "m.notice" && msgtype != "m.image" {
				continue
			}
			image, _ := e.Content["url"].(string)
			hasImage := msgtype == "m.image" && e.Content != nil && isString(e.Content["url"])
			if msgtype == "m.image" && !hasImage {
				continue
			}
			body := jsString(orEmpty(e.Content["body"]))
			if msgtype == "m.image" {
				body = ImageCaption(e.Content)
			}
			ts := int64(jsNumber(e.OriginServerTs))
			if e.OriginServerTs == nil {
				ts = time.Now().UnixMilli()
			}
			msg := &RoomMessage{
				RoomID:    roomID,
				EventID:   jsString(e.EventID),
				Sender:    jsString(e.Sender),
				Body:      body,
				Ts:        ts,
				Encrypted: encrypted,
			}
			if hasImage {
				info, _ := e.Content["info"].(map[string]any)
				size := jsNumber(info["size"])
				if math.IsNaN(size) || math.IsInf(size, 0) {
					size = 0
				}
				msg.Image = &ImageRef{URL: image, Mime: jsString(orEmpty(info["mimetype"])), Size: int64(size)}
			}
			for _, h := range handlers {
				h(msg)
			}
		}
	})
}

// ImageCaption returns an image's caption: its body is the caption only when a
// separate filename says what the file is called (MSC2530); otherwise body is just
// the file name.
func ImageCaption(content map[string]any) string {
	body := jsString(orEmpty(content["body"]))
	if fn := content["filename"]; truthy(fn) && !(isString(fn) && fn.(string) == body) {
		return body
	}
	return ""
}

func isString(v any) bool { _, ok := v.(string); return ok }

func orEmpty(v any) any {
	if v == nil {
		return ""
	}
	return v
}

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

// jsString is String(v) for decoded JSON values (undefined/null print as JS would).
func jsString(v any) string {
	switch x := v.(type) {
	case nil:
		return "undefined"
	case string:
		return x
	case bool:
		return strconv.FormatBool(x)
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case []any:
		parts := make([]string, len(x))
		for i, e := range x {
			if e != nil {
				parts[i] = jsString(e)
			}
		}
		return strings.Join(parts, ",")
	}
	return "[object Object]"
}

// jsNumber is Number(v) for decoded JSON values; NaN when JS would give NaN.
func jsNumber(v any) float64 {
	switch x := v.(type) {
	case nil:
		return math.NaN()
	case float64:
		return x
	case bool:
		if x {
			return 1
		}
		return 0
	case string:
		s := strings.TrimSpace(x)
		if s == "" {
			return 0
		}
		f, err := strconv.ParseFloat(s, 64)
		if err != nil {
			return math.NaN()
		}
		return f
	}
	return math.NaN()
}

// sliceUTF16 is JS s.slice(0, n) by UTF-16 code units.
func sliceUTF16(s string, n int) string {
	if len(s) <= n {
		return s
	}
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
