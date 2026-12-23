// Package identitytest helps test apps that use identity: a fake clock, a
// mailer that captures messages, a fast Identity constructor and an HTTP
// client with a cookie jar for a real server.
package identitytest

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rodrigocelsius/go-nitro/modules/identity/v3"
	"github.com/rodrigocelsius/go-nitro/modules/identity/v3/otp"
	nitro "github.com/rodrigocelsius/go-nitro/v3"
)

// Secret is a valid IDENTITY_SECRET for tests.
const Secret = "identitytest-secret-0123456789-abcdefghijklmnop"

// Clock is a manual identity.Clock.
type Clock struct {
	mu sync.Mutex
	t  time.Time
}

// NewClock starts at t (zero = 2026-01-01T12:00:00Z).
func NewClock(t time.Time) *Clock {
	if t.IsZero() {
		t = time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	}
	return &Clock{t: t}
}

// Now implements identity.Clock.
func (c *Clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

// Advance moves the clock forward.
func (c *Clock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

// Mailer captures messages instead of sending them.
type Mailer struct {
	mu   sync.Mutex
	msgs []identity.Message
}

// Send implements identity.Mailer.
func (m *Mailer) Send(_ context.Context, msg identity.Message) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.msgs = append(m.msgs, msg)
	return nil
}

// Messages returns every captured message, oldest first.
func (m *Mailer) Messages() []identity.Message {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]identity.Message(nil), m.msgs...)
}

// To returns the messages sent to addr, optionally of one kind.
func (m *Mailer) To(addr string, kind ...string) []identity.Message {
	var out []identity.Message
	for _, msg := range m.Messages() {
		if !strings.EqualFold(msg.To, addr) {
			continue
		}
		if len(kind) > 0 && msg.Kind != kind[0] {
			continue
		}
		out = append(out, msg)
	}
	return out
}

// Token returns the token of the newest link of kind sent to addr ("" if none).
func (m *Mailer) Token(addr, kind string) string {
	msgs := m.To(addr, kind)
	if len(msgs) == 0 {
		return ""
	}
	u, err := url.Parse(msgs[len(msgs)-1].Link)
	if err != nil {
		return ""
	}
	return u.Query().Get("token")
}

// Reset forgets the captured messages.
func (m *Mailer) Reset() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.msgs = nil
}

// FastHasher is argon2id with tiny parameters: tests only.
func FastHasher() *identity.Argon2id {
	return &identity.Argon2id{Memory: 64, Time: 1, Threads: 1, SaltLen: 16, KeyLen: 32}
}

// Kit bundles an Identity built for tests with its fakes.
type Kit struct {
	ID     *identity.Identity
	Clock  *Clock
	Mailer *Mailer
	Store  *identity.MemoryStore
}

// New builds an Identity with a memory store, a fake clock, a capturing
// mailer and a fast hasher. cfg.Secret defaults to Secret and AppURL to
// https://app.test. Options given override the fakes.
func New(t testing.TB, cfg identity.Config, opts ...identity.Option) *Kit {
	t.Helper()
	if cfg.Secret == "" {
		cfg.Secret = Secret
	}
	if cfg.AppURL == "" {
		cfg.AppURL = "https://app.test"
	}
	k := &Kit{Clock: NewClock(time.Time{}), Mailer: &Mailer{}, Store: identity.NewMemoryStore()}
	all := append([]identity.Option{
		identity.WithStore(k.Store),
		identity.WithClock(k.Clock),
		identity.WithMailer(k.Mailer),
		identity.WithHasher(FastHasher()),
	}, opts...)
	id, err := identity.New(cfg, all...)
	if err != nil {
		t.Fatalf("identitytest: %v", err)
	}
	k.ID = id
	return k
}

// Serve runs app on a loopback listener until the test ends and returns its
// base URL.
func Serve(t testing.TB, app *nitro.App) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("identitytest: listen: %v", err)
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

// Client calls a test server with JSON bodies and a cookie jar.
type Client struct {
	t       testing.TB
	Base    string
	HTTP    *http.Client
	Headers map[string]string
}

// NewClient returns a Client for base.
func NewClient(t testing.TB, base string) *Client {
	jar, _ := cookiejar.New(nil)
	return &Client{t: t, Base: base, HTTP: &http.Client{Jar: jar, Timeout: 10 * time.Second}, Headers: map[string]string{}}
}

// Response is a decoded reply.
type Response struct {
	Status int
	Header http.Header
	Body   map[string]any
	Raw    []byte
}

// Str returns a top-level string field of the body.
func (r *Response) Str(key string) string {
	s, _ := r.Body[key].(string)
	return s
}

// Code is the "code" of an error reply.
func (r *Response) Code() string { return r.Str("code") }

// Do sends a request; body is JSON-encoded unless nil. Extra headers are
// given as key, value pairs.
func (c *Client) Do(method, path string, body any, headers ...string) *Response {
	c.t.Helper()
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			c.t.Fatalf("identitytest: encode body: %v", err)
		}
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, c.Base+path, rdr)
	if err != nil {
		c.t.Fatalf("identitytest: %v", err)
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
		c.t.Fatalf("identitytest: %s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	out := &Response{Status: resp.StatusCode, Header: resp.Header, Raw: raw}
	if len(raw) > 0 && raw[0] == '{' {
		_ = json.Unmarshal(raw, &out.Body)
	}
	return out
}

// TOTPCode returns the current code for a base32 secret (TOTPSetup.Secret)
// at the kit clock's time, as an authenticator app would show it.
func TOTPCode(t testing.TB, secret string, at time.Time) string {
	t.Helper()
	s, err := otp.DecodeSecret(secret)
	if err != nil {
		t.Fatalf("identitytest: %v", err)
	}
	return otp.Code(s, otp.Step(at))
}
