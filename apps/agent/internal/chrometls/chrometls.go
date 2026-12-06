// Package chrometls is an HTTP transport whose TLS handshake copies Chrome's.
//
// Cloudflare's bot check reads the TLS ClientHello. In December 2026 it challenged
// every Workday board request from Go's crypto/tls (0 of 6 passed), and let 5 of 6
// through with Chrome's handshake from the same box.
package chrometls

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/http"
	"sync"
	"time"

	utls "github.com/refraction-networking/utls"
	"golang.org/x/net/http2"
)

// errNotH2 is a server that took Chrome's offer of h2 and picked HTTP/1.1.
var errNotH2 = errors.New("chrometls: server did not pick h2")

// Transport speaks HTTP/2 where the server picks it, as Chrome would, and HTTP/1.1
// over a Chrome handshake that offers only http/1.1 elsewhere. Plain http goes
// through net/http's transport unchanged.
type Transport struct {
	// Roots verifies servers; nil means the system pool.
	Roots *x509.CertPool

	once sync.Once
	h2   *http2.Transport
	h1   *http.Transport
	mu   sync.Mutex
	h1At map[string]bool // host:port that answered h2 with HTTP/1.1
}

func (t *Transport) init() {
	t.once.Do(func() {
		t.h1At = map[string]bool{}
		t.h2 = &http2.Transport{
			DialTLSContext: func(ctx context.Context, network, addr string, _ *tls.Config) (net.Conn, error) {
				c, err := t.dial(ctx, network, addr, false)
				if err != nil {
					return nil, err
				}
				if c.ConnectionState().NegotiatedProtocol != http2.NextProtoTLS {
					c.Close()
					return nil, errNotH2
				}
				return c, nil
			},
			IdleConnTimeout: 90 * time.Second,
		}
		t.h1 = &http.Transport{
			Proxy: http.ProxyFromEnvironment,
			DialTLSContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
				return t.dial(ctx, network, addr, true)
			},
			MaxIdleConnsPerHost: 4,
			IdleConnTimeout:     90 * time.Second,
		}
	})
}

// dial opens a TLS connection with Chrome's ClientHello. onlyH1 narrows its ALPN
// offer to http/1.1, for a server that picked it over h2.
func (t *Transport) dial(ctx context.Context, network, addr string, onlyH1 bool) (*utls.UConn, error) {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	raw, err := (&net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}).DialContext(ctx, network, addr)
	if err != nil {
		return nil, err
	}
	c := utls.UClient(raw, &utls.Config{ServerName: host, RootCAs: t.Roots}, utls.HelloCustom)
	spec, err := utls.UTLSIdToSpec(utls.HelloChrome_Auto)
	if err == nil {
		if onlyH1 {
			only(&spec, "http/1.1")
		}
		err = c.ApplyPreset(&spec)
	}
	if err == nil {
		err = c.HandshakeContext(ctx)
	}
	if err != nil {
		raw.Close()
		return nil, fmt.Errorf("chrometls: %s: %w", addr, err)
	}
	return c, nil
}

// only replaces the hello's ALPN and ALPS offers with proto.
func only(spec *utls.ClientHelloSpec, proto string) {
	for _, e := range spec.Extensions {
		switch x := e.(type) {
		case *utls.ALPNExtension:
			x.AlpnProtocols = []string{proto}
		case *utls.ApplicationSettingsExtension:
			x.SupportedProtocols = []string{proto}
		case *utls.ApplicationSettingsExtensionNew:
			x.SupportedProtocols = []string{proto}
		}
	}
}

func (t *Transport) RoundTrip(req *http.Request) (*http.Response, error) {
	t.init()
	if req.URL.Scheme != "https" {
		return t.h1.RoundTrip(req)
	}
	addr := req.URL.Host
	if req.URL.Port() == "" {
		addr = net.JoinHostPort(req.URL.Hostname(), "443")
	}
	t.mu.Lock()
	h1 := t.h1At[addr]
	t.mu.Unlock()
	if h1 {
		return t.h1.RoundTrip(req)
	}
	res, err := t.h2.RoundTrip(req)
	if !errors.Is(err, errNotH2) {
		return res, err
	}
	t.mu.Lock()
	t.h1At[addr] = true
	t.mu.Unlock()
	if req.Body != nil && req.Body != http.NoBody {
		if req.GetBody == nil {
			return nil, err
		}
		body, gerr := req.GetBody()
		if gerr != nil {
			return nil, gerr
		}
		req = req.Clone(req.Context())
		req.Body = body
	}
	return t.h1.RoundTrip(req)
}

// CloseIdleConnections closes both transports' idle connections.
func (t *Transport) CloseIdleConnections() {
	t.init()
	t.h2.CloseIdleConnections()
	t.h1.CloseIdleConnections()
}
