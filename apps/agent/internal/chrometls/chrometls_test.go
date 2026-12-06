package chrometls

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func server(t *testing.T, h2 bool) (*httptest.Server, *Transport) {
	t.Helper()
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		io.WriteString(w, r.Proto+" "+r.Method+" "+string(b))
	}))
	srv.EnableHTTP2 = h2
	srv.StartTLS()
	t.Cleanup(srv.Close)
	return srv, &Transport{Roots: srv.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs}
}

func post(t *testing.T, c *http.Client, url string) string {
	t.Helper()
	req, err := http.NewRequest("POST", url, strings.NewReader("body"))
	if err != nil {
		t.Fatal(err)
	}
	res, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return string(b)
}

func TestSpeaksH2WhereTheServerPicksIt(t *testing.T) {
	srv, tr := server(t, true)
	c := &http.Client{Transport: tr}
	if got := post(t, c, srv.URL); got != "HTTP/2.0 POST body" {
		t.Fatal(got)
	}
}

// A server that answers Chrome's h2 offer with HTTP/1.1 is asked again over a hello
// that offers only http/1.1, with the request body sent whole.
func TestFallsBackToHTTP1(t *testing.T) {
	srv, tr := server(t, false)
	c := &http.Client{Transport: tr}
	for range 2 {
		if got := post(t, c, srv.URL); got != "HTTP/1.1 POST body" {
			t.Fatal(got)
		}
	}
}
