package googleid

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestHanzpoTokens(t *testing.T) {
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	b64 := base64.RawURLEncoding.EncodeToString
	pad := func(b []byte) []byte { return append(make([]byte, 32-len(b)), b...) }
	jwks := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]string{{"kid": "k1", "kty": "EC", "crv": "P-256", "x": b64(pad(key.X.Bytes())), "y": b64(pad(key.Y.Bytes()))}}})
	}))
	defer jwks.Close()
	now := time.Unix(1_800_000_000, 0)
	sign := func(claims map[string]any) string {
		h, _ := json.Marshal(map[string]string{"alg": "ES256", "kid": "k1", "typ": "JWT"})
		c, _ := json.Marshal(claims)
		in := b64(h) + "." + b64(c)
		d := sha256.Sum256([]byte(in))
		r, s, _ := ecdsa.Sign(rand.Reader, key, d[:])
		return in + "." + b64(append(pad(r.Bytes()), pad(s.Bytes())...))
	}
	v := NewHanzpo([]string{"home.hanzpo.com"}, []string{"Hanz@Example.com"})
	v.JWKSURL, v.Now = jwks.URL, func() time.Time { return now }
	good := map[string]any{"iss": AuthOrigin, "aud": "home.hanzpo.com", "sub": "1", "email": "hanz@example.com", "exp": now.Unix() + 60}
	tok := sign(good)
	if !IsHanzpo(tok) {
		t.Fatal("not recognized")
	}
	if id, err := v.Verify(context.Background(), tok); err != nil || id.Email != "hanz@example.com" {
		t.Fatalf("%v %v", id, err)
	}
	for name, change := range map[string]map[string]any{
		"other app":   {"aud": "kalshi.hanzpo.com"},
		"expired":     {"exp": now.Unix() - 1},
		"other email": {"email": "someone@else.com"},
		"other iss":   {"iss": "https://evil.example"},
	} {
		c := map[string]any{}
		for k, val := range good {
			c[k] = val
		}
		for k, val := range change {
			c[k] = val
		}
		if id, err := v.Verify(context.Background(), sign(c)); id != nil || err != nil || v.Why(context.Background(), sign(c)) == nil {
			t.Errorf("%s: %v %v", name, id, err)
		}
	}
	forged := tok[:strings.LastIndex(tok, ".")] + "." + b64(make([]byte, 64))
	if id, _ := v.Verify(context.Background(), forged); id != nil {
		t.Error("forged signature accepted")
	}
	down := NewHanzpo([]string{"home.hanzpo.com"}, []string{"hanz@example.com"})
	down.JWKSURL = "http://127.0.0.1:1"
	if _, err := down.Verify(context.Background(), tok); err == nil {
		t.Error("an unreachable auth server should be an error, not a sign-out")
	}
}
