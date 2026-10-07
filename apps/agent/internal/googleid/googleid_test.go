package googleid

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

var (
	priv, _ = rsa.GenerateKey(rand.Reader, 2048)
	now     = time.UnixMilli(1_800_000_000_000)
	nowSec  = float64(now.Unix())
	ctx     = context.Background()
)

func b64u(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func jwt(claims map[string]any, kid string) string {
	enc := func(o any) string { b, _ := json.Marshal(o); return b64u(b) }
	head := enc(map[string]any{"alg": "RS256", "kid": kid}) + "." + enc(claims)
	d := sha256.Sum256([]byte(head))
	sig, _ := rsa.SignPKCS1v15(rand.Reader, priv, crypto.SHA256, d[:])
	return head + "." + b64u(sig)
}

func good() map[string]any {
	return map[string]any{"iss": "https://accounts.google.com", "aud": "cid", "exp": nowSec + 600, "email": "Hanz@Example.com", "email_verified": true, "name": "Hanz"}
}

func with(k string, v any) map[string]any {
	c := good()
	c[k] = v
	return c
}

func certsServer(t *testing.T, hits *atomic.Int32) *httptest.Server {
	e := big.NewInt(int64(priv.PublicKey.E)).Bytes()
	keys := map[string]any{"keys": []any{
		map[string]any{"kty": "RSA", "kid": "k1", "alg": "RS256", "use": "sig", "n": b64u(priv.PublicKey.N.Bytes()), "e": b64u(e)},
	}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		json.NewEncoder(w).Encode(keys)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func verifier(t *testing.T, hits *atomic.Int32) *Verifier {
	v := New("cid", []string{"hanz@example.com"})
	v.CertsURL = certsServer(t, hits).URL
	v.Now = func() time.Time { return now }
	return v
}

func TestSignatureAudienceExpiryAllowlist(t *testing.T) {
	var hits atomic.Int32
	v := verifier(t, &hits)
	id, err := v.Verify(ctx, jwt(good(), "k1"))
	if err != nil || id == nil || id.Email != "Hanz@Example.com" || id.Name != "Hanz" {
		t.Fatal(id, err)
	}
	for name, tok := range map[string]string{
		"aud":         jwt(with("aud", "other"), "k1"),
		"expired":     jwt(with("exp", nowSec-3600), "k1"),
		"email":       jwt(with("email", "someone@else.com"), "k1"),
		"unverified":  jwt(with("email_verified", false), "k1"),
		"iss":         jwt(with("iss", "https://evil.example"), "k1"),
		"exp type":    jwt(with("exp", "9999999999"), "k1"),
		"unknown kid": jwt(good(), "k2"),
		"garbage":     "a.b.c",
		"two parts":   "a.b",
	} {
		if id, err := v.Verify(ctx, tok); id != nil || err != nil {
			t.Errorf("%s: %v %v", name, id, err)
		}
	}
	tok := jwt(good(), "k1")
	if id, _ := v.Verify(ctx, tok[:len(tok)-4]+"AAAA"); id != nil {
		t.Fatal("tampered signature")
	}
	// expiry has a minute's grace
	if id, _ := v.Verify(ctx, jwt(with("exp", nowSec-30), "k1")); id == nil {
		t.Fatal("grace")
	}
}

func TestKeysRefetchHourlyOrOnUnknownKid(t *testing.T) {
	var hits atomic.Int32
	v := verifier(t, &hits)
	v.Verify(ctx, jwt(good(), "k1"))
	v.Verify(ctx, jwt(good(), "k1"))
	if hits.Load() != 1 {
		t.Fatal("cached", hits.Load())
	}
	v.Verify(ctx, jwt(good(), "k9"))
	if hits.Load() != 2 {
		t.Fatal("unknown kid refetches")
	}
	later := now.Add(61 * time.Minute)
	v.Now = func() time.Time { return later }
	v.Verify(ctx, jwt(good(), "k1"))
	if hits.Load() != 3 {
		t.Fatal("hourly")
	}
}

func TestCertsFailureIsAnError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(503) }))
	defer srv.Close()
	v := New("cid", nil)
	v.CertsURL = srv.URL
	if _, err := v.Verify(ctx, jwt(good(), "k1")); err == nil || err.Error() != "google certs: 503" {
		t.Fatal(err)
	}
}
