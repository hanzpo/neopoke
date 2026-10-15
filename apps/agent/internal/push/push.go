// Package push sends notifications to the iOS app, straight to APNs. Token auth: an
// ES256 JWT signed with the .p8 key from the Apple developer portal, sent over HTTP/2
// with only the standard library. Off unless $NEOPOKE_HOME/apns.json exists:
//
//	{ "keyId": "ABC123DEFG", "teamId": "RJ86S4S435", "keyPath": "/home/neo/.neopoke/secrets/apns.p8",
//	  "bundleId": "com.hanzpo.agents" }
package push

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf16"

	"github.com/hanzpo/neopoke/apps/agent/internal/devices"
	"github.com/hanzpo/neopoke/apps/agent/internal/tasks"
)

// Config is apns.json.
type Config struct {
	KeyID    string `json:"keyId"`
	TeamID   string `json:"teamId"`
	KeyPath  string `json:"keyPath"`
	BundleID string `json:"bundleId"`
}

// Message is one notification.
type Message struct {
	Title string
	Body  string
	// Thread groups notifications on the lock screen.
	Thread string
	// Data are extra keys the app reads when the notification is tapped.
	Data map[string]any
}

// Target is where to send: a device's APNs token and environment.
type Target = devices.PushTarget

// Result is APNs' answer. Status 0 with Reason "Timeout" means no answer in time.
type Result struct {
	Status int
	Reason string
}

// Hosts are the APNs endpoints.
const (
	ProductionHost = "https://api.push.apple.com"
	SandboxHost    = "https://api.sandbox.push.apple.com"
)

func b64url(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

// Apns sends to Apple.
type Apns struct {
	cfg Config
	key *ecdsa.PrivateKey
	// Host picks the endpoint; tests point it at an httptest server.
	Host func(sandbox bool) string
	// HTTP is the client; it speaks HTTP/2 to APNs (ALPN over TLS).
	HTTP *http.Client

	mu    sync.Mutex
	jwt   string
	jwtAt time.Time
}

// New reads the .p8 key named in cfg.
func New(cfg Config) (*Apns, error) {
	raw, err := os.ReadFile(cfg.KeyPath)
	if err != nil {
		return nil, err
	}
	key, err := parseKey(raw)
	if err != nil {
		return nil, err
	}
	return &Apns{
		cfg: cfg,
		key: key,
		Host: func(sandbox bool) string {
			if sandbox {
				return SandboxHost
			}
			return ProductionHost
		},
		// One client keeps one HTTP/2 connection per host open between pushes.
		HTTP: &http.Client{Transport: &http.Transport{ForceAttemptHTTP2: true, IdleConnTimeout: 30 * time.Minute}, Timeout: 10 * time.Second},
	}, nil
}

func parseKey(raw []byte) (*ecdsa.PrivateKey, error) {
	block, _ := pem.Decode(raw)
	if block == nil {
		return nil, errors.New("apns key: no PEM block")
	}
	if k, err := x509.ParsePKCS8PrivateKey(block.Bytes); err == nil {
		if ec, ok := k.(*ecdsa.PrivateKey); ok {
			return ec, nil
		}
		return nil, errors.New("apns key: not an EC key")
	}
	return x509.ParseECPrivateKey(block.Bytes)
}

// Load is the configured sender, or nil (and one log line) when push isn't set up.
func Load(home string) *Apns {
	file := filepath.Join(home, "apns.json")
	raw, err := os.ReadFile(file)
	if errors.Is(err, os.ErrNotExist) {
		log.Printf("[push] off (%s not found)", file)
		return nil
	}
	var cfg Config
	if err == nil {
		err = json.Unmarshal(raw, &cfg)
	}
	var a *Apns
	if err == nil {
		a, err = New(cfg)
	}
	if err != nil {
		log.Printf("[push] off: %v", err)
		return nil
	}
	return a
}

// Bearer is the provider token. APNs wants one under an hour old and rejects ones
// minted too often, so it is reused for 50 minutes.
func (a *Apns) Bearer(now time.Time) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.jwt != "" && now.Sub(a.jwtAt) < 50*time.Minute {
		return a.jwt, nil
	}
	head, _ := json.Marshal(struct {
		Alg string `json:"alg"`
		Kid string `json:"kid"`
	}{"ES256", a.cfg.KeyID})
	claims, _ := json.Marshal(struct {
		Iss string `json:"iss"`
		Iat int64  `json:"iat"`
	}{a.cfg.TeamID, now.Unix()})
	signing := b64url(head) + "." + b64url(claims)
	digest := sha256.Sum256([]byte(signing))
	r, s, err := ecdsa.Sign(rand.Reader, a.key, digest[:])
	if err != nil {
		return "", err
	}
	// ieee-p1363: r and s, each left-padded to the curve size.
	size := (a.key.Curve.Params().BitSize + 7) / 8
	sig := make([]byte, 2*size)
	r.FillBytes(sig[:size])
	s.FillBytes(sig[size:])
	a.jwt = signing + "." + b64url(sig)
	a.jwtAt = now
	return a.jwt, nil
}

// payload is {"aps":{...},...data}, aps first as JSON.stringify wrote it.
func payload(msg Message) ([]byte, error) {
	alert := struct {
		Title string `json:"title"`
		Body  string `json:"body"`
	}{msg.Title, msg.Body}
	aps := struct {
		Alert  any    `json:"alert"`
		Sound  string `json:"sound"`
		Thread string `json:"thread-id,omitempty"`
	}{alert, "default", msg.Thread}
	m := map[string]any{}
	for k, v := range msg.Data {
		m[k] = v
	}
	var buf bytes.Buffer
	buf.WriteByte('{')
	if _, override := m["aps"]; !override {
		b, err := json.Marshal(aps)
		if err != nil {
			return nil, err
		}
		buf.WriteString(`"aps":`)
		buf.Write(b)
	}
	rest, err := json.Marshal(m)
	if err != nil {
		return nil, err
	}
	if inner := rest[1 : len(rest)-1]; len(inner) > 0 {
		if buf.Len() > 1 {
			buf.WriteByte(',')
		}
		buf.Write(inner)
	}
	buf.WriteByte('}')
	return buf.Bytes(), nil
}

// Send posts one notification. A request that gets no answer within 10 s settles
// as {0, "Timeout"} rather than an error.
func (a *Apns) Send(ctx context.Context, to Target, msg Message) (Result, error) {
	body, err := payload(msg)
	if err != nil {
		return Result{}, err
	}
	bearer, err := a.Bearer(time.Now())
	if err != nil {
		return Result{}, err
	}
	req, err := http.NewRequestWithContext(ctx, "POST", strings.TrimSuffix(a.Host(to.Sandbox), "/")+"/3/device/"+to.Token, bytes.NewReader(body))
	if err != nil {
		return Result{}, err
	}
	req.Header.Set("authorization", "bearer "+bearer)
	req.Header.Set("apns-topic", a.cfg.BundleID)
	req.Header.Set("apns-push-type", "alert")
	req.Header.Set("apns-priority", "10")
	req.Header.Set("content-type", "application/json")
	res, err := a.HTTP.Do(req)
	if err != nil {
		var ne net.Error
		if errors.As(err, &ne) && ne.Timeout() || errors.Is(err, context.DeadlineExceeded) {
			return Result{Status: 0, Reason: "Timeout"}, nil
		}
		return Result{}, err
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(res.Body)
	if err != nil {
		// Headers came, the body did not: the TS settled with the status alone.
		return Result{Status: res.StatusCode}, nil
	}
	r := Result{Status: res.StatusCode}
	if len(raw) > 0 {
		var b struct {
			Reason string `json:"reason"`
		}
		if json.Unmarshal(raw, &b) == nil {
			r.Reason = b.Reason
		}
	}
	return r, nil
}

// DeadToken reports APNs answers that mean the token will never work again.
func DeadToken(r Result) bool {
	return r.Status == 410 || r.Reason == "BadDeviceToken" || r.Reason == "Unregistered"
}

// Sender is what Pusher needs from Apns.
type Sender interface {
	Send(ctx context.Context, to Target, msg Message) (Result, error)
}

// Devices is what Pusher needs from the device store (*devices.Store satisfies it).
type Devices interface {
	PushTargets() ([]devices.PushTarget, error)
	ClearPush(token string) error
}

// Pusher fans a notification out to every device with a push token.
type Pusher struct {
	apns    Sender
	devices func() Devices
}

// NewPusher takes the sender (nil when push is off) and a getter for the device store
// (returning nil while the board is off). Beware typed nils: return a nil Devices
// interface, not a nil *devices.Store.
func NewPusher(apns Sender, devs func() Devices) *Pusher {
	return &Pusher{apns: apns, devices: devs}
}

// Notify sends msg to every device. It never fails; errors are logged.
func (p *Pusher) Notify(ctx context.Context, msg Message) {
	if p == nil || p.apns == nil || p.devices == nil {
		return
	}
	devs := p.devices()
	if devs == nil {
		return
	}
	if len(utf16.Encode([]rune(msg.Body))) > 200 {
		msg.Body = strings.TrimRightFunc(tasks.SliceUTF16(msg.Body, 199), isJSSpace) + "…"
	}
	targets, err := devs.PushTargets()
	if err != nil {
		log.Printf("[push] send failed: %v", err)
		return
	}
	var wg sync.WaitGroup
	for _, to := range targets {
		wg.Add(1)
		go func(to Target) {
			defer wg.Done()
			r, err := p.apns.Send(ctx, to, msg)
			switch {
			case err != nil:
				log.Printf("[push] send failed: %v", err)
			case DeadToken(r):
				if err := devs.ClearPush(to.Token); err != nil {
					log.Printf("[push] send failed: %v", err)
				}
			case r.Reason == "BadEnvironmentKeyInToken":
				env := "production (TestFlight and App Store builds)"
				if to.Sandbox {
					env = "sandbox (Xcode builds)"
				}
				log.Printf("[push] 403 BadEnvironmentKeyInToken: the APNs key in apns.json is not allowed to send to %s; make a key for Sandbox & Production in the Apple developer portal", env)
			case r.Status != 200:
				log.Printf("[push] %d %s", r.Status, r.Reason)
			}
		}(to)
	}
	wg.Wait()
}

func isJSSpace(r rune) bool { return unicode.IsSpace(r) || r == 0xFEFF }
