package googleid

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
)

// AuthOrigin is auth.hanzpo.com, the sign-in shared by Hanz's *.hanzpo.com apps. It
// issues each app an ES256 token whose audience is the app's hostname.
const AuthOrigin = "https://auth.hanzpo.com"

// Hanzpo checks auth.hanzpo.com tokens for some app hostnames and an email allowlist.
type Hanzpo struct {
	audiences []string
	emails    []string
	JWKSURL   string
	HTTP      *http.Client
	Now       func() time.Time

	mu        sync.Mutex
	keys      map[string]*ecdsa.PublicKey
	fetchedAt time.Time
}

func NewHanzpo(audiences, emails []string) *Hanzpo {
	lower := make([]string, len(emails))
	for i, e := range emails {
		lower[i] = strings.ToLower(e)
	}
	return &Hanzpo{audiences: audiences, emails: lower, JWKSURL: AuthOrigin + "/.well-known/jwks.json", HTTP: &http.Client{Timeout: 10 * time.Second}, Now: time.Now}
}

func (h *Hanzpo) key(ctx context.Context, kid string) (*ecdsa.PublicKey, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if k := h.keys[kid]; k != nil {
		return k, nil
	}
	if h.Now().Sub(h.fetchedAt) < time.Minute && h.keys != nil {
		return nil, fmt.Errorf("unknown key %q", kid)
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, h.JWKSURL, nil)
	res, err := h.HTTP.Do(req)
	if err != nil {
		return nil, errFetch{err}
	}
	defer res.Body.Close()
	var set struct {
		Keys []struct {
			Kid, Kty, Crv, X, Y string
		} `json:"keys"`
	}
	if err := json.NewDecoder(res.Body).Decode(&set); err != nil {
		return nil, errFetch{err}
	}
	keys := map[string]*ecdsa.PublicKey{}
	for _, k := range set.Keys {
		if k.Kty != "EC" || k.Crv != "P-256" {
			continue
		}
		x, err1 := base64.RawURLEncoding.DecodeString(k.X)
		y, err2 := base64.RawURLEncoding.DecodeString(k.Y)
		if err1 != nil || err2 != nil {
			continue
		}
		keys[k.Kid] = &ecdsa.PublicKey{Curve: elliptic.P256(), X: new(big.Int).SetBytes(x), Y: new(big.Int).SetBytes(y)}
	}
	h.keys, h.fetchedAt = keys, h.Now()
	if k := keys[kid]; k != nil {
		return k, nil
	}
	return nil, fmt.Errorf("unknown key %q", kid)
}

// IsHanzpo is whether a token looks like one of auth.hanzpo.com's.
func IsHanzpo(token string) bool {
	head, _, ok := strings.Cut(token, ".")
	if !ok {
		return false
	}
	b, err := base64.RawURLEncoding.DecodeString(head)
	if err != nil {
		return false
	}
	var h struct{ Alg string }
	return json.Unmarshal(b, &h) == nil && h.Alg == "ES256"
}

// errFetch is a failure to reach auth.hanzpo.com's keys, as opposed to a bad token.
type errFetch struct{ error }

// Verify is who signed the token in, nil for a token that isn't valid here, and an
// error only when the keys can't be fetched.
func (h *Hanzpo) Verify(ctx context.Context, token string) (*Identity, error) {
	id, err := h.check(ctx, token)
	var fe errFetch
	if errors.As(err, &fe) {
		return nil, fe.error
	}
	if err != nil {
		return nil, nil
	}
	return id, nil
}

// Why is why a token is turned down, for tests and logs.
func (h *Hanzpo) Why(ctx context.Context, token string) error {
	_, err := h.check(ctx, token)
	return err
}

func (h *Hanzpo) check(ctx context.Context, token string) (*Identity, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return nil, errors.New("malformed token")
	}
	var head struct{ Alg, Kid string }
	if b, err := base64.RawURLEncoding.DecodeString(parts[0]); err != nil || json.Unmarshal(b, &head) != nil || head.Alg != "ES256" || head.Kid == "" {
		return nil, errors.New("not an auth.hanzpo.com token")
	}
	key, err := h.key(ctx, head.Kid)
	if err != nil {
		return nil, err
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || len(sig) != 64 {
		return nil, errors.New("bad signature")
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if !ecdsa.Verify(key, digest[:], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])) {
		return nil, errors.New("bad signature")
	}
	var c struct {
		Iss, Aud, Sub, Email, Name, Picture string
		Exp                                 float64
	}
	b, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil || json.Unmarshal(b, &c) != nil {
		return nil, errors.New("bad claims")
	}
	switch {
	case c.Iss != AuthOrigin:
		return nil, errors.New("wrong issuer")
	case !slices.Contains(h.audiences, c.Aud):
		return nil, fmt.Errorf("token is for %s", c.Aud)
	case float64(h.Now().Unix()) >= c.Exp:
		return nil, errors.New("token expired")
	case !slices.Contains(h.emails, strings.ToLower(c.Email)):
		return nil, fmt.Errorf("%s isn't allowed", c.Email)
	}
	return &Identity{Email: c.Email, Name: c.Name, Picture: c.Picture}, nil
}

// Either verifies auth.hanzpo.com tokens with h and anything else with g.
type Either struct {
	Hanzpo *Hanzpo
	Google *Verifier
}

func (e Either) Verify(ctx context.Context, token string) (*Identity, error) {
	if IsHanzpo(token) {
		return e.Hanzpo.Verify(ctx, token)
	}
	return e.Google.Verify(ctx, token)
}
