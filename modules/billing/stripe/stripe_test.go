package stripe_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rodrigocelsius/go-nitro/modules/billing/v3"
	"github.com/rodrigocelsius/go-nitro/modules/billing/v3/billingtest"
	"github.com/rodrigocelsius/go-nitro/modules/billing/v3/stripe"
)

var ctx = context.Background()

// testKey is built at run time: secret-looking literals are not committed.
var testKey = strings.Join([]string{"sk", "test", "fake"}, "_")

// fakeStripe answers the endpoints the provider uses.
type fakeStripe struct {
	mu       sync.Mutex
	mode     string // "", "decline", "outage", "processing", "nocard"
	intents  map[string]map[string]any
	byKey    map[string]string
	created  int
	refunds  []string
	requests []string
}

func newFake(t *testing.T) (*fakeStripe, *stripe.Provider) {
	f := &fakeStripe{intents: map[string]map[string]any{}, byKey: map[string]string{}}
	srv := httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(srv.Close)
	return f, &stripe.Provider{Key: testKey, WebhookSecret: "whsec_test", BaseURL: srv.URL, HTTPClient: srv.Client()}
}

func (f *fakeStripe) set(mode string) { f.mu.Lock(); f.mode = mode; f.mu.Unlock() }

func (f *fakeStripe) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	user, _, _ := r.BasicAuth()
	if user != testKey || r.Header.Get("Stripe-Version") != stripe.APIVersion {
		w.WriteHeader(401)
		return
	}
	_ = r.ParseForm()
	f.requests = append(f.requests, r.Method+" "+r.URL.Path)
	reply := func(code int, v any) {
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(v)
	}
	switch {
	case r.Method == "POST" && r.URL.Path == "/v1/customers":
		reply(200, map[string]any{"id": "cus_" + r.PostForm.Get("metadata[customer_id]")})
	case r.Method == "GET" && strings.HasSuffix(r.URL.Path, "/payment_methods"):
		if f.mode == "nocard" {
			reply(200, map[string]any{"data": []any{}})
			return
		}
		reply(200, map[string]any{"data": []any{map[string]any{"id": "pm_1"}}})
	case r.Method == "POST" && r.URL.Path == "/v1/payment_intents":
		key := r.Header.Get("Idempotency-Key")
		if id, ok := f.byKey[key]; ok {
			reply(200, f.intents[id])
			return
		}
		if f.mode == "outage" {
			reply(500, map[string]any{"error": map[string]any{"type": "api_error", "message": "down"}})
			return
		}
		f.created++
		id := fmt.Sprintf("pi_%d", f.created)
		pi := map[string]any{"id": id, "status": "succeeded", "amount": atoi(r.PostForm.Get("amount")), "currency": r.PostForm.Get("currency"),
			"metadata": map[string]string{"invoice_id": r.PostForm.Get("metadata[invoice_id]")}}
		f.byKey[key] = id
		switch f.mode {
		case "decline":
			pi["status"] = "requires_payment_method"
			f.intents[id] = pi
			reply(402, map[string]any{"error": map[string]any{"type": "card_error", "code": "card_declined", "decline_code": "insufficient_funds",
				"payment_intent": map[string]any{"id": id, "status": "requires_payment_method"}}})
			return
		case "processing":
			pi["status"] = "processing"
		}
		f.intents[id] = pi
		reply(200, pi)
	case r.Method == "GET" && strings.HasPrefix(r.URL.Path, "/v1/payment_intents/"):
		pi, ok := f.intents[strings.TrimPrefix(r.URL.Path, "/v1/payment_intents/")]
		if !ok {
			reply(404, map[string]any{"error": map[string]any{"type": "invalid_request_error"}})
			return
		}
		reply(200, pi)
	case r.Method == "POST" && r.URL.Path == "/v1/refunds":
		f.refunds = append(f.refunds, r.PostForm.Get("payment_intent")+":"+r.PostForm.Get("amount")+":"+r.Header.Get("Idempotency-Key"))
		reply(200, map[string]any{"id": "re_1"})
	case r.Method == "POST" && r.URL.Path == "/v1/checkout/sessions":
		if r.PostForm.Get("mode") != "setup" || r.PostForm.Get("customer") == "" {
			reply(400, map[string]any{"error": map[string]any{"type": "invalid_request_error"}})
			return
		}
		reply(200, map[string]any{"url": "https://checkout.stripe.test/c/1"})
	case r.Method == "POST" && r.URL.Path == "/v1/billing_portal/sessions":
		reply(200, map[string]any{"url": "https://billing.stripe.test/p/1"})
	default:
		reply(404, map[string]any{"error": map[string]any{"type": "invalid_request_error"}})
	}
}

func (f *fakeStripe) setStatus(id, status string) {
	f.mu.Lock()
	f.intents[id]["status"] = status
	f.mu.Unlock()
}

func TestCharge(t *testing.T) {
	f, p := newFake(t)
	c := billing.Customer{ID: "c1", Provider: "stripe", ProviderID: "cus_c1", Currency: "BRL"}
	inv := billing.Invoice{ID: "inv_1", Number: "INV-1", Total: 4900, Currency: "BRL"}
	r, err := p.Charge(ctx, c, inv)
	if err != nil || r.Status != billing.ChargePaid || r.Ref != "pi_1" {
		t.Fatalf("paid %+v %v", r, err)
	}
	if again, _ := p.Charge(ctx, c, inv); again.Ref != "pi_1" || f.created != 1 {
		t.Fatal("charged twice for one attempt")
	}
	f.set("decline")
	inv2 := billing.Invoice{ID: "inv_2", Total: 100, Currency: "BRL"}
	r, err = p.Charge(ctx, c, inv2)
	if err != nil || r.Status != billing.ChargeFailed || r.Error != "insufficient funds" || r.Ref == "" {
		t.Fatalf("declined %+v %v", r, err)
	}
	// The next attempt (Attempts 1) is a new PaymentIntent.
	inv2.Attempts, inv2.ProviderRef = 1, r.Ref
	f.set("")
	if r, _ = p.Charge(ctx, c, inv2); r.Status != billing.ChargePaid || f.created != 3 {
		t.Fatalf("retry %+v (%d intents)", r, f.created)
	}
	f.set("outage")
	if _, err := p.Charge(ctx, c, billing.Invoice{ID: "inv_3", Total: 1, Currency: "BRL"}); err == nil || strings.Contains(err.Error(), testKey) {
		t.Fatalf("outage: %v", err)
	}
	f.set("nocard")
	if r, _ := p.Charge(ctx, c, billing.Invoice{ID: "inv_4", Total: 1, Currency: "BRL"}); r.Status != billing.ChargeFailed {
		t.Fatalf("no card %+v", r)
	}
	// A payment in flight is checked, not created again.
	f.set("processing")
	inv5 := billing.Invoice{ID: "inv_5", Total: 1, Currency: "BRL"}
	r, _ = p.Charge(ctx, c, inv5)
	if r.Status != billing.ChargePending {
		t.Fatalf("processing %+v", r)
	}
	n := f.created
	inv5.ProviderRef = r.Ref
	f.setStatus(r.Ref, "succeeded")
	if r, _ := p.Charge(ctx, c, inv5); r.Status != billing.ChargePaid || f.created != n {
		t.Fatalf("in flight %+v", r)
	}
	if err := p.Refund(ctx, c, billing.Invoice{ID: "inv_1", ProviderRef: "pi_1", Refunded: 100}, 500); err != nil || len(f.refunds) != 1 ||
		f.refunds[0] != "pi_1:500:refund-inv_1-100-500" {
		t.Fatalf("refund %v %v", f.refunds, err)
	}
	if u, err := p.SetupURL(ctx, c, "https://app.example/ok", ""); err != nil || u == "" {
		t.Fatal(u, err)
	}
	if u, err := p.PaymentURL(ctx, c, inv); err != nil || !strings.Contains(u, "billing.stripe.test") {
		t.Fatal(u, err)
	}
	if id, err := p.EnsureCustomer(ctx, billing.Customer{ID: "c9", Name: "Ana"}); err != nil || id != "cus_c9" {
		t.Fatal(id, err)
	}
}

func event(id, typ, pi string, amount int64, cur, invoice string) []byte {
	b, _ := json.Marshal(map[string]any{"id": id, "type": typ, "data": map[string]any{"object": map[string]any{
		"id": pi, "object": "payment_intent", "amount_received": amount, "currency": cur, "metadata": map[string]string{"invoice_id": invoice},
		"last_payment_error": map[string]string{"code": "card_declined"}}}})
	return b
}

func signed(p *stripe.Provider, body []byte) billing.WebhookRequest {
	h := http.Header{}
	h.Set("Stripe-Signature", p.Sign(body))
	return billing.WebhookRequest{Header: h, Body: body}
}

func TestWebhook(t *testing.T) {
	_, p := newFake(t)
	ev, err := p.Webhook(ctx, signed(p, event("evt_1", "payment_intent.succeeded", "pi_1", 4900, "brl", "inv_1")))
	if err != nil || ev.Kind != billing.WebhookPaid || ev.Amount != 4900 || ev.Currency != "BRL" || ev.InvoiceID != "inv_1" || ev.ID != "evt_1" {
		t.Fatalf("paid %+v %v", ev, err)
	}
	ev, _ = p.Webhook(ctx, signed(p, event("evt_2", "payment_intent.payment_failed", "pi_1", 0, "brl", "inv_1")))
	if ev.Kind != billing.WebhookFailed || ev.Error != "card declined" {
		t.Fatalf("failed %+v", ev)
	}
	if ev, _ = p.Webhook(ctx, signed(p, event("evt_3", "customer.created", "", 0, "", ""))); ev.Kind != billing.WebhookIgnore {
		t.Fatalf("other %+v", ev)
	}
	body := event("evt_4", "payment_intent.succeeded", "pi_1", 4900, "brl", "inv_1")
	r := signed(p, body)
	r.Body = event("evt_4", "payment_intent.succeeded", "pi_1", 1, "brl", "inv_1")
	if _, err := p.Webhook(ctx, r); !errors.Is(err, billing.ErrBadSignature) {
		t.Fatalf("tampered: %v", err)
	}
	old := *p
	old.Now = func() time.Time { return time.Now().Add(-time.Hour) }
	if _, err := p.Webhook(ctx, signed(&old, body)); !errors.Is(err, billing.ErrBadSignature) {
		t.Fatalf("old: %v", err)
	}
	if _, err := p.Webhook(ctx, billing.WebhookRequest{Header: http.Header{}, Body: body}); !errors.Is(err, billing.ErrBadSignature) {
		t.Fatalf("unsigned: %v", err)
	}
}

// The billing flow over the fake API: a paid period, an outage that is
// retried without dunning, and a declined card.
func TestFlow(t *testing.T) {
	f, p := newFake(t)
	clock := billingtest.NewClock()
	p.Now = clock.Now
	b, err := billing.New(billing.Config{}, billing.WithPlans(billing.Define(billing.Plan("pro", billing.Monthly("BRL", 49_00)))),
		billing.WithProvider(p), billing.WithClock(clock.Now))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.EnsureCustomer(ctx, "t1", billing.CustomerInput{Name: "Ana"}); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Subscribe(ctx, "t1", "pro", billing.Month); err != nil {
		t.Fatal(err)
	}
	clock.Advance(31 * 24 * time.Hour)
	f.set("outage")
	if _, err := b.RunRound(ctx); err != nil {
		t.Fatal(err)
	}
	invs, _ := b.Invoices(ctx, "t1", "", "", 10)
	c, _ := b.Customer(ctx, "t1")
	if invs[0].Status != billing.InvoiceOpen || invs[0].Attempts != 0 || c.Status != billing.CustomerActive || c.ProviderID != "cus_"+c.ID {
		t.Fatalf("outage: %+v %+v", invs[0], c)
	}
	f.set("")
	clock.Advance(time.Hour)
	if res, _ := b.RunRound(ctx); res.Paid != 1 {
		t.Fatalf("retry %+v", res)
	}
	// A webhook for the same payment afterwards changes nothing.
	if err := b.HandleWebhook(ctx, "stripe", signed(p, event("evt_9", "payment_intent.succeeded", "pi_1", 49_00, "brl", invs[0].ID))); err != nil {
		t.Fatal(err)
	}
	if inv, _ := b.Invoice(ctx, "t1", invs[0].ID); inv.Status != billing.InvoicePaid || f.created != 1 {
		t.Fatalf("after webhook %+v", inv)
	}
}

// TestStripeMock runs the provider against stripe-mock when
// STRIPE_MOCK_URL is set (docker run -p 12111:12111 stripe/stripe-mock).
func TestStripeMock(t *testing.T) {
	base := os.Getenv("STRIPE_MOCK_URL")
	if base == "" {
		t.Skip("STRIPE_MOCK_URL not set")
	}
	p := &stripe.Provider{Key: testKey, BaseURL: base}
	id, err := p.EnsureCustomer(ctx, billing.Customer{ID: "c1", Name: "Ana", Email: "ana@example.com"})
	if err != nil || id == "" {
		t.Fatal(id, err)
	}
	c := billing.Customer{ID: "c1", Provider: "stripe", ProviderID: id, Currency: "BRL"}
	r, err := p.Charge(ctx, c, billing.Invoice{ID: "inv_1", Number: "INV-1", Total: 4900, Currency: "BRL"})
	if err != nil || r.Ref == "" {
		t.Fatalf("charge %+v %v", r, err)
	}
	if u, err := p.SetupURL(ctx, c, "https://app.example/ok", ""); err != nil || u == "" {
		t.Fatal(u, err)
	}
}

func atoi(s string) int64 {
	var n int64
	_, _ = fmt.Sscan(s, &n)
	return n
}

// FuzzWebhook: any signed body either is refused or yields an event with an
// id; a payment always carries a positive amount and a currency.
func FuzzWebhook(f *testing.F) {
	f.Add([]byte(`{"id":"evt_1","type":"payment_intent.succeeded","data":{"object":{"id":"pi_1","amount_received":100,"currency":"brl","metadata":{"invoice_id":"inv_1"}}}}`))
	f.Add([]byte(`{"id":"evt_1","type":"payment_intent.succeeded","data":{"object":{"amount_received":-5,"currency":"xx"}}}`))
	f.Add([]byte(`{}`))
	p := &stripe.Provider{Key: testKey, WebhookSecret: "whsec_fuzz"}
	f.Fuzz(func(t *testing.T, body []byte) {
		h := http.Header{}
		h.Set("Stripe-Signature", p.Sign(body))
		ev, err := p.Webhook(context.Background(), billing.WebhookRequest{Header: h, Body: body})
		if err != nil || ev.Kind == billing.WebhookIgnore {
			return
		}
		if ev.ID == "" || ev.Kind == billing.WebhookPaid && (ev.Amount <= 0 || ev.Currency == "") {
			t.Fatalf("malformed event %+v from %q", ev, body)
		}
	})
}
