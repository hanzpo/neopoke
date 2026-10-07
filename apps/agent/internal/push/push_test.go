package push

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hanzpo/neopoke/apps/agent/internal/db"
	"github.com/hanzpo/neopoke/apps/agent/internal/devices"
)

var ctx = context.Background()

func writeKey(t *testing.T) (string, *ecdsa.PrivateKey) {
	k, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	der, _ := x509.MarshalPKCS8PrivateKey(k)
	p := filepath.Join(t.TempDir(), "apns.p8")
	os.WriteFile(p, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), 0o600)
	return p, k
}

func TestBearerIsAValidES256JWTReusedFor50Minutes(t *testing.T) {
	path, key := writeKey(t)
	a, err := New(Config{KeyID: "ABC123DEFG", TeamID: "RJ86S4S435", KeyPath: path, BundleID: "com.hanzpo.agents"})
	if err != nil {
		t.Fatal(err)
	}
	now := time.UnixMilli(1_800_000_000_500)
	tok, err := a.Bearer(now)
	if err != nil {
		t.Fatal(err)
	}
	parts := strings.Split(tok, ".")
	dec := func(s string) []byte { b, _ := base64.RawURLEncoding.DecodeString(s); return b }
	if string(dec(parts[0])) != `{"alg":"ES256","kid":"ABC123DEFG"}` || string(dec(parts[1])) != `{"iss":"RJ86S4S435","iat":1800000000}` {
		t.Fatalf("%s %s", dec(parts[0]), dec(parts[1]))
	}
	sig := dec(parts[2])
	if len(sig) != 64 {
		t.Fatal("ieee-p1363 signature is 64 bytes", len(sig))
	}
	d := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if !ecdsa.Verify(&key.PublicKey, d[:], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])) {
		t.Fatal("signature does not verify")
	}
	if again, _ := a.Bearer(now.Add(49 * time.Minute)); again != tok {
		t.Fatal("reused within 50 minutes")
	}
	if fresh, _ := a.Bearer(now.Add(51 * time.Minute)); fresh == tok {
		t.Fatal("re-minted after 50 minutes")
	}
}

func TestLoad(t *testing.T) {
	home := t.TempDir()
	if Load(home) != nil {
		t.Fatal("off without apns.json")
	}
	os.WriteFile(filepath.Join(home, "apns.json"), []byte(`{"keyPath":"/nope"}`), 0o600)
	if Load(home) != nil {
		t.Fatal("off with a missing key")
	}
	path, _ := writeKey(t)
	b, _ := json.Marshal(Config{KeyID: "K", TeamID: "T", KeyPath: path, BundleID: "B"})
	os.WriteFile(filepath.Join(home, "apns.json"), b, 0o600)
	if Load(home) == nil {
		t.Fatal("on")
	}
}

func TestSendOverHTTP2(t *testing.T) {
	type got struct {
		proto, path string
		hdr         http.Header
		body        string
	}
	var mu sync.Mutex
	var seen []got
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		seen = append(seen, got{r.Proto, r.URL.Path, r.Header.Clone(), string(b)})
		mu.Unlock()
		if strings.HasSuffix(r.URL.Path, "dead") {
			w.WriteHeader(410)
			io.WriteString(w, `{"reason":"Unregistered"}`)
			return
		}
		w.WriteHeader(200)
	}))
	srv.EnableHTTP2 = true
	srv.StartTLS()
	defer srv.Close()
	path, _ := writeKey(t)
	a, _ := New(Config{KeyID: "K", TeamID: "T", KeyPath: path, BundleID: "com.hanzpo.agents"})
	var hosts []bool
	a.Host = func(sandbox bool) string { hosts = append(hosts, sandbox); return srv.URL }
	a.HTTP = srv.Client()
	r, err := a.Send(ctx, Target{Token: "abcd", Sandbox: true}, Message{Title: "neo", Body: "hi", Thread: "chat", Data: map[string]any{"chat": true, "room": "!r"}})
	if err != nil || r != (Result{Status: 200}) {
		t.Fatal(r, err)
	}
	s := seen[0]
	if s.proto != "HTTP/2.0" || s.path != "/3/device/abcd" || !hosts[0] {
		t.Fatalf("%+v", s)
	}
	if !strings.HasPrefix(s.hdr.Get("authorization"), "bearer ey") || s.hdr.Get("apns-topic") != "com.hanzpo.agents" ||
		s.hdr.Get("apns-push-type") != "alert" || s.hdr.Get("apns-priority") != "10" || s.hdr.Get("content-type") != "application/json" {
		t.Fatalf("%v", s.hdr)
	}
	if s.body != `{"aps":{"alert":{"title":"neo","body":"hi"},"sound":"default","thread-id":"chat"},"chat":true,"room":"!r"}` {
		t.Fatal(s.body)
	}
	r, err = a.Send(ctx, Target{Token: "dead"}, Message{Title: "t", Body: "b"})
	if err != nil || r != (Result{Status: 410, Reason: "Unregistered"}) || !DeadToken(r) {
		t.Fatal(r, err)
	}
	if seen[1].body != `{"aps":{"alert":{"title":"t","body":"b"},"sound":"default"}}` {
		t.Fatal(seen[1].body)
	}
}

func TestDeadToken(t *testing.T) {
	for r, want := range map[Result]bool{
		{Status: 410}: true, {Status: 400, Reason: "BadDeviceToken"}: true, {Status: 400, Reason: "Unregistered"}: true,
		{Status: 200}: false, {Status: 403, Reason: "ExpiredProviderToken"}: false,
	} {
		if DeadToken(r) != want {
			t.Error(r)
		}
	}
}

type fakeSender struct {
	mu   sync.Mutex
	sent []Message
	to   []string
	res  Result
}

func (f *fakeSender) Send(_ context.Context, to Target, msg Message) (Result, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sent = append(f.sent, msg)
	f.to = append(f.to, to.Token)
	return f.res, nil
}

// board.test.ts "push": dead tokens are dropped.
func TestPusherDropsDeadTokens(t *testing.T) {
	d, _ := db.Open(":memory:")
	defer d.Close()
	devs, _ := devices.New(d)
	phone, _ := devs.Pair("iPhone")
	tok := strings.Repeat("ab", 32)
	devs.SetPush(phone.ID, tok, true)

	f := &fakeSender{res: Result{Status: 410, Reason: "Unregistered"}}
	p := NewPusher(f, func() Devices { return devs })
	p.Notify(ctx, Message{Title: "neo", Body: strings.Repeat("x", 500)})
	if !reflect.DeepEqual(f.to, []string{tok}) {
		t.Fatal(f.to)
	}
	if b := f.sent[0].Body; b != strings.Repeat("x", 199)+"…" {
		t.Fatal(len(b))
	}
	if got, _ := devs.PushTargets(); len(got) != 0 {
		t.Fatal("unregistered token cleared", got)
	}
	NewPusher(nil, func() Devices { return devs }).Notify(ctx, Message{Title: "neo", Body: "off"}) // no config: a no-op
	NewPusher(f, func() Devices { return nil }).Notify(ctx, Message{Title: "neo", Body: "no board"})
}

func TestPusherTrimsBeforeEllipsis(t *testing.T) {
	d, _ := db.Open(":memory:")
	defer d.Close()
	devs, _ := devices.New(d)
	p1, _ := devs.Pair("a")
	devs.SetPush(p1.ID, "aa", false)
	f := &fakeSender{res: Result{Status: 200}}
	NewPusher(f, func() Devices { return devs }).Notify(ctx, Message{Title: "t", Body: strings.Repeat("y", 195) + "    " + strings.Repeat("z", 10)})
	if f.sent[0].Body != strings.Repeat("y", 195)+"…" {
		t.Fatal(f.sent[0].Body)
	}
	if got, _ := devs.PushTargets(); len(got) != 1 {
		t.Fatal("a 200 keeps the token")
	}
}
