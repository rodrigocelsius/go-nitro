package webhookstest

import (
	"bytes"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"testing"
	"time"

	nitro "github.com/rodrigocelsius/go-nitro/pkg/v2"
)

// Serve runs app on a loopback listener until the test ends and returns its
// base URL.
func Serve(t testing.TB, app *nitro.App) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("webhookstest: listen: %v", err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = app.Serve(ln)
	}()
	t.Cleanup(func() {
		_ = app.Shutdown()
		_ = ln.Close()
		<-done
	})
	return "http://" + ln.Addr().String()
}

// Client calls a test server with JSON bodies.
type Client struct {
	t    testing.TB
	Base string
	HTTP *http.Client
	// Headers go on every request.
	Headers map[string]string
}

// NewClient returns a Client for base.
func NewClient(t testing.TB, base string) *Client {
	return &Client{t: t, Base: base, HTTP: &http.Client{Timeout: 10 * time.Second}, Headers: map[string]string{}}
}

// Reply is a decoded answer.
type Reply struct {
	Status int
	Header http.Header
	Body   map[string]any
	Raw    []byte
}

// Str returns a top-level string field of the body.
func (r *Reply) Str(key string) string {
	s, _ := r.Body[key].(string)
	return s
}

// Code is the "code" of an error answer.
func (r *Reply) Code() string { return r.Str("code") }

// Do sends a request; body is JSON-encoded unless nil (a string is sent as
// is). Extra headers are given as key, value pairs.
func (c *Client) Do(method, path string, body any, headers ...string) *Reply {
	c.t.Helper()
	var rdr io.Reader
	switch b := body.(type) {
	case nil:
	case string:
		rdr = bytes.NewReader([]byte(b))
	default:
		raw, err := json.Marshal(b)
		if err != nil {
			c.t.Fatalf("webhookstest: encode body: %v", err)
		}
		rdr = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, c.Base+path, rdr)
	if err != nil {
		c.t.Fatalf("webhookstest: %v", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range c.Headers {
		req.Header.Set(k, v)
	}
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		c.t.Fatalf("webhookstest: %s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	out := &Reply{Status: resp.StatusCode, Header: resp.Header, Raw: raw}
	if len(raw) > 0 && raw[0] == '{' {
		_ = json.Unmarshal(raw, &out.Body)
	}
	return out
}
