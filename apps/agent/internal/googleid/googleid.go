// Package googleid verifies a Google Sign-In ID token (RS256 JWT) against Google's
// published keys, for the agents board. Stdlib crypto does the signature check.
package googleid

import (
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math/big"
	"net/http"
	"strings"
	"sync"
	"time"
)

// CertsURL is where Google publishes its signing keys.
const CertsURL = "https://www.googleapis.com/oauth2/v3/certs"

var issuers = map[string]bool{"https://accounts.google.com": true, "accounts.google.com": true}

// Identity is who signed in.
type Identity struct {
	Email   string `json:"email"`
	Name    string `json:"name,omitempty"`
	Picture string `json:"picture,omitempty"`
}

type jwk struct {
	Kid string `json:"kid"`
	Kty string `json:"kty"`
	N   string `json:"n"`
	E   string `json:"e"`
}

// Verifier checks tokens for one OAuth client and an email allowlist.
type Verifier struct {
	clientID      string
	allowedEmails []string
	// CertsURL, HTTP and Now are swapped in tests.
	CertsURL string
	HTTP     *http.Client
	Now      func() time.Time

	mu        sync.Mutex
	keys      map[string]*rsa.PublicKey
	fetchedAt time.Time
}

// New builds a verifier; emails are matched case-insensitively.
func New(clientID string, allowedEmails []string) *Verifier {
	lower := make([]string, len(allowedEmails))
	for i, e := range allowedEmails {
		lower[i] = strings.ToLower(e)
	}
	return &Verifier{
		clientID:      clientID,
		allowedEmails: lower,
		CertsURL:      CertsURL,
		HTTP:          &http.Client{Timeout: 30 * time.Second},
		Now:           time.Now,
	}
}

func (v *Verifier) key(ctx context.Context, kid string) (*rsa.PublicKey, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	// Google rotates keys roughly daily; refetch hourly, or at once on an unknown kid.
	if _, ok := v.keys[kid]; !ok || v.Now().Sub(v.fetchedAt) > time.Hour {
		req, err := http.NewRequestWithContext(ctx, "GET", v.CertsURL, nil)
		if err != nil {
			return nil, err
		}
		res, err := v.HTTP.Do(req)
		if err != nil {
			return nil, err
		}
		defer res.Body.Close()
		if res.StatusCode < 200 || res.StatusCode > 299 {
			return nil, fmt.Errorf("google certs: %d", res.StatusCode)
		}
		var body struct {
			Keys []jwk `json:"keys"`
		}
		if err := json.NewDecoder(res.Body).Decode(&body); err != nil {
			return nil, err
		}
		keys := map[string]*rsa.PublicKey{}
		for _, k := range body.Keys {
			if pub := k.public(); pub != nil {
				keys[k.Kid] = pub
			}
		}
		v.keys = keys
		v.fetchedAt = v.Now()
	}
	return v.keys[kid], nil
}

func (k jwk) public() *rsa.PublicKey {
	if k.Kty != "RSA" {
		return nil
	}
	n, err1 := b64(k.N)
	e, err2 := b64(k.E)
	if err1 != nil || err2 != nil || len(e) == 0 || len(e) > 4 {
		return nil
	}
	return &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: int(new(big.Int).SetBytes(e).Int64())}
}

// b64 decodes base64url, with or without padding (Buffer.from(x, "base64url")).
func b64(s string) ([]byte, error) {
	return base64.RawURLEncoding.DecodeString(strings.TrimRight(s, "="))
}

// Verify returns the signed-in identity, or nil if the token is invalid, expired, or
// not an allowed email. An error means Google's keys could not be fetched.
func (v *Verifier) Verify(ctx context.Context, token string) (*Identity, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return nil, nil
	}
	h, p, sig := parts[0], parts[1], parts[2]
	var header struct {
		Alg any `json:"alg"`
		Kid any `json:"kid"`
	}
	var claims map[string]any
	hb, err1 := b64(h)
	pb, err2 := b64(p)
	if err1 != nil || err2 != nil || json.Unmarshal(hb, &header) != nil || json.Unmarshal(pb, &claims) != nil {
		return nil, nil
	}
	kid, _ := header.Kid.(string)
	if header.Alg != "RS256" || kid == "" {
		return nil, nil
	}
	pub, err := v.key(ctx, kid)
	if err != nil {
		return nil, err
	}
	if pub == nil {
		return nil, nil
	}
	sb, err := b64(sig)
	if err != nil {
		return nil, nil
	}
	digest := sha256.Sum256([]byte(h + "." + p))
	if rsa.VerifyPKCS1v15(pub, crypto.SHA256, digest[:], sb) != nil {
		return nil, nil
	}
	nowSec := float64(v.Now().UnixMilli()) / 1000
	iss, _ := claims["iss"].(string)
	if !issuers[iss] || claims["aud"] != v.clientID {
		return nil, nil
	}
	exp, ok := claims["exp"].(float64)
	if !ok || exp < nowSec-60 {
		return nil, nil
	}
	if claims["email_verified"] != true {
		return nil, nil
	}
	email, _ := claims["email"].(string)
	allowed := false
	for _, e := range v.allowedEmails {
		if e == strings.ToLower(email) {
			allowed = true
		}
	}
	if !allowed {
		return nil, nil
	}
	name, _ := claims["name"].(string)
	picture, _ := claims["picture"].(string)
	return &Identity{Email: email, Name: name, Picture: picture}, nil
}
