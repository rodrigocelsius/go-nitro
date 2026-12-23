// Package billingtest has helpers to test apps and stores that use
// billing: a settable clock, a scriptable payment provider and StoreSuite.
package billingtest

import (
	"context"
	"fmt"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/rodrigocelsius/go-nitro/modules/billing/v3"
	nitro "github.com/rodrigocelsius/go-nitro/v3"
)

// Clock is a settable clock (billing.WithClock(clock.Now)).
type Clock struct {
	mu  sync.Mutex
	now time.Time
}

// NewClock starts at 2026-01-01 00:00 UTC.
func NewClock() *Clock { return &Clock{now: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)} }

// Now returns the current time.
func (c *Clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

// Advance moves the clock forward.
func (c *Clock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

// Set moves the clock to t.
func (c *Clock) Set(t time.Time) {
	c.mu.Lock()
	c.now = t
	c.mu.Unlock()
}

// Attempt is a charge the Provider received.
type Attempt struct {
	InvoiceID string
	Attempt   int
	Amount    int64
}

// Provider is a payment provider whose answers the test chooses. It
// charges once per invoice and attempt, as real providers must.
type Provider struct {
	ProviderName string
	mu           sync.Mutex
	// Next is the status of the next charges (default billing.ChargePaid).
	Next     string
	Attempts []Attempt
	Refunds  map[string]int64
	done     map[string]billing.ChargeResult
	// Events is what Webhook returns for a body (the test's "signature").
	Events map[string]billing.WebhookEvent
}

// NewProvider returns a Provider named "fake" that pays every charge.
func NewProvider() *Provider {
	return &Provider{ProviderName: "fake", Next: billing.ChargePaid, Refunds: map[string]int64{},
		done: map[string]billing.ChargeResult{}, Events: map[string]billing.WebhookEvent{}}
}

// Name implements billing.Provider.
func (p *Provider) Name() string { return p.ProviderName }

// EnsureCustomer implements billing.Provider.
func (p *Provider) EnsureCustomer(_ context.Context, c billing.Customer) (string, error) {
	return "fake_" + c.ID, nil
}

// SetupURL implements billing.Provider.
func (p *Provider) SetupURL(_ context.Context, c billing.Customer, success, _ string) (string, error) {
	return "https://pay.example/setup/" + c.ID + "?next=" + success, nil
}

// Charge implements billing.Provider.
func (p *Provider) Charge(_ context.Context, _ billing.Customer, inv billing.Invoice) (billing.ChargeResult, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	k := fmt.Sprintf("%s/%d", inv.ID, inv.Attempts)
	if r, ok := p.done[k]; ok {
		return r, nil
	}
	p.Attempts = append(p.Attempts, Attempt{inv.ID, inv.Attempts, inv.Total})
	r := billing.ChargeResult{Status: p.Next, Ref: "pay_" + k}
	switch p.Next {
	case "", billing.ChargePaid:
		r.Status = billing.ChargePaid
	case billing.ChargePending:
		r.URL = "https://pay.example/" + inv.ID
	case billing.ChargeFailed:
		r.Error = "card declined"
	}
	p.done[k] = r
	return r, nil
}

// SetNext sets the status of the next charges.
func (p *Provider) SetNext(status string) {
	p.mu.Lock()
	p.Next = status
	p.mu.Unlock()
}

// Charges counts charge attempts that reached the provider for invoice id
// ("" = all).
func (p *Provider) Charges(id string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	n := 0
	for _, a := range p.Attempts {
		if id == "" || a.InvoiceID == id {
			n++
		}
	}
	return n
}

// PaymentURL implements billing.Provider.
func (p *Provider) PaymentURL(_ context.Context, _ billing.Customer, inv billing.Invoice) (string, error) {
	return "https://pay.example/" + inv.ID, nil
}

// Webhook implements billing.Provider: the body names an event in Events.
func (p *Provider) Webhook(_ context.Context, r billing.WebhookRequest) (billing.WebhookEvent, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	e, ok := p.Events[string(r.Body)]
	if !ok {
		return billing.WebhookEvent{}, billing.ErrBadSignature
	}
	return e, nil
}

// AddEvent registers a webhook body.
func (p *Provider) AddEvent(body string, e billing.WebhookEvent) {
	p.mu.Lock()
	p.Events[body] = e
	p.mu.Unlock()
}

// Refund implements billing.Provider.
func (p *Provider) Refund(_ context.Context, _ billing.Customer, inv billing.Invoice, amount int64) error {
	p.mu.Lock()
	p.Refunds[inv.ID] += amount
	p.mu.Unlock()
	return nil
}

// Events collects delivered events (billing.Hooks{OnEvent: events.Hook}).
type Events struct {
	mu   sync.Mutex
	list []billing.Event
}

// Hook records an event.
func (e *Events) Hook(_ context.Context, ev billing.Event) error {
	e.mu.Lock()
	e.list = append(e.list, ev)
	e.mu.Unlock()
	return nil
}

// Types lists the recorded event types in order.
func (e *Events) Types() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]string, len(e.list))
	for i, ev := range e.list {
		out[i] = ev.Type
	}
	return out
}

// Count counts recorded events of typ.
func (e *Events) Count(typ string) int {
	n := 0
	for _, t := range e.Types() {
		if t == typ {
			n++
		}
	}
	return n
}

// Serve runs app on a loopback listener until the test ends and returns its
// base URL.
func Serve(t testing.TB, app *nitro.App) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("billingtest: listen: %v", err)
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
