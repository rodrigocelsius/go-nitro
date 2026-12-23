// Package webhookstest provides fakes for testing code that publishes or
// receives webhooks: a programmable receiver, a fake clock and a Kit that
// wires them to a Webhooks with a memory store.
//
//	k := webhookstest.New(t, webhooks.Config{}, webhooks.WithCatalog(Events))
//	rcv := webhookstest.NewReceiver(t)
//	ep, _ := k.WH.CreateEndpoint(ctx, "t1", webhooks.EndpointInput{URL: rcv.URL})
//	k.WH.Publish(ctx, "t1", "invoice.paid", inv)
//	k.WH.Flush(ctx)
//	rcv.Verify(t, ep.Secret) // every request signed with the endpoint's secret
package webhookstest

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rodrigocelsius/go-nitro/modules/webhooks/v3"
	"github.com/rodrigocelsius/go-nitro/modules/webhooks/v3/signature"
)

// Secret is the Config.Secret of a Kit.
const Secret = "webhookstest-secret-0123456789-abcdef"

// Clock is a fake clock; the zero time starts at 2026-01-01 UTC.
type Clock struct {
	mu  sync.Mutex
	now time.Time
}

// NewClock starts at 2026-01-01 00:00 UTC.
func NewClock() *Clock { return &Clock{now: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)} }

// Now returns the current fake time.
func (c *Clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

// Advance moves the clock forward.
func (c *Clock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// Kit is a Webhooks wired to fakes.
type Kit struct {
	WH    *webhooks.Webhooks
	Clock *Clock
	Store *webhooks.MemoryStore

	mu      sync.Mutex
	notices []webhooks.Notice
}

// New builds a Webhooks with a memory store, a fake clock, no jitter,
// Development on (http:// and local addresses allowed) and the notices
// captured. cfg.Secret defaults to Secret. Options given override these.
func New(t testing.TB, cfg webhooks.Config, opts ...webhooks.Option) *Kit {
	t.Helper()
	if cfg.Secret == "" {
		cfg.Secret = Secret
	}
	cfg.Development = true
	if cfg.Jitter == 0 {
		cfg.Jitter = -1
	}
	k := &Kit{Clock: NewClock(), Store: webhooks.NewMemoryStore()}
	base := []webhooks.Option{
		webhooks.WithStore(k.Store), webhooks.WithClock(k.Clock.Now), webhooks.WithLogger(slog.New(slog.DiscardHandler)),
		webhooks.WithHooks(webhooks.Hooks{OnEvent: func(_ context.Context, n webhooks.Notice) {
			k.mu.Lock()
			defer k.mu.Unlock()
			k.notices = append(k.notices, n)
		}}),
	}
	wh, err := webhooks.New(cfg, append(base, opts...)...)
	if err != nil {
		t.Fatal(err)
	}
	k.WH = wh
	return k
}

// Notices returns the notices emitted so far.
func (k *Kit) Notices() []webhooks.Notice {
	k.mu.Lock()
	defer k.mu.Unlock()
	return append([]webhooks.Notice(nil), k.notices...)
}

// Last returns the last notice of kind, or nil.
func (k *Kit) Last(kind webhooks.EventKind) *webhooks.Notice {
	k.mu.Lock()
	defer k.mu.Unlock()
	for i := len(k.notices) - 1; i >= 0; i-- {
		if k.notices[i].Kind == kind {
			n := k.notices[i]
			return &n
		}
	}
	return nil
}

// Request is one request a Receiver got.
type Request struct {
	Header http.Header
	Body   []byte
}

// ID, Timestamp and Signature return the Standard Webhooks headers.
func (r Request) ID() string        { return r.Header.Get(signature.HeaderID) }
func (r Request) Timestamp() string { return r.Header.Get(signature.HeaderTimestamp) }
func (r Request) Signature() string { return r.Header.Get(signature.HeaderSignature) }

// Response is what a Receiver answers.
type Response struct {
	Status int
	Body   string
	Header map[string]string
	// Delay holds the answer (timeouts).
	Delay time.Duration
}

// Receiver is an HTTP server that records requests and answers from a
// script (then Default, 200 unless set).
type Receiver struct {
	URL string

	mu      sync.Mutex
	reqs    []Request
	script  []Response
	def     Response
	release chan struct{}
}

// NewReceiver starts a receiver, closed when the test ends.
func NewReceiver(t testing.TB) *Receiver {
	t.Helper()
	r := &Receiver{def: Response{Status: http.StatusOK}, release: make(chan struct{})}
	srv := httptest.NewServer(http.HandlerFunc(r.serve))
	t.Cleanup(func() {
		close(r.release)
		srv.Close()
	})
	r.URL = srv.URL + "/hook"
	return r
}

func (r *Receiver) serve(w http.ResponseWriter, req *http.Request) {
	body, _ := io.ReadAll(req.Body)
	r.mu.Lock()
	r.reqs = append(r.reqs, Request{Header: req.Header.Clone(), Body: body})
	resp := r.def
	if len(r.script) > 0 {
		resp, r.script = r.script[0], r.script[1:]
	}
	r.mu.Unlock()
	if resp.Delay > 0 {
		select {
		case <-time.After(resp.Delay):
		case <-req.Context().Done():
			return
		case <-r.release:
			return
		}
	}
	for k, v := range resp.Header {
		w.Header().Set(k, v)
	}
	if resp.Status == 0 {
		resp.Status = http.StatusOK
	}
	w.WriteHeader(resp.Status)
	_, _ = io.WriteString(w, resp.Body)
}

// Respond queues answers for the next requests, in order.
func (r *Receiver) Respond(resps ...Response) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.script = append(r.script, resps...)
}

// Default sets the answer once the script is used up.
func (r *Receiver) Default(resp Response) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.def = resp
}

// Requests returns the requests received so far.
func (r *Receiver) Requests() []Request {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]Request(nil), r.reqs...)
}

// Count returns how many requests arrived.
func (r *Receiver) Count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.reqs)
}

// Verify fails the test unless every request carries a valid signature by
// secret ("whsec_…"), ignoring the timestamp's age.
func (r *Receiver) Verify(t testing.TB, secret string) {
	t.Helper()
	k, err := signature.ParseSecret(secret)
	if err != nil {
		t.Fatal(err)
	}
	for i, req := range r.Requests() {
		ts := req.Timestamp()
		var unix int64
		for _, c := range ts {
			unix = unix*10 + int64(c-'0')
		}
		if err := signature.Verify([][]byte{k}, req.Header.Get, req.Body, time.Hour, time.Unix(unix, 0)); err != nil {
			t.Fatalf("request %d (%s): %v", i, strings.TrimSpace(req.ID()), err)
		}
	}
}
