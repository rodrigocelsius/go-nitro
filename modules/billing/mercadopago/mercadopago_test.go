package mercadopago_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rodrigocelsius/go-nitro/modules/billing/v3"
	"github.com/rodrigocelsius/go-nitro/modules/billing/v3/billingtest"
	"github.com/rodrigocelsius/go-nitro/modules/billing/v3/mercadopago"
)

var ctx = context.Background()

var token = strings.Join([]string{"TEST", "0000", "fake"}, "-")

type fakeMP struct {
	mu       sync.Mutex
	payments map[string]map[string]any
	prefs    []map[string]any
	idem     []string
}

func newFake(t *testing.T) (*fakeMP, *mercadopago.Provider) {
	f := &fakeMP{payments: map[string]map[string]any{}}
	srv := httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(srv.Close)
	return f, &mercadopago.Provider{AccessToken: token, WebhookSecret: "test-secret", BaseURL: srv.URL, HTTPClient: srv.Client(),
		NotificationURL: "https://app.example/billing/webhooks/mercadopago", ReturnURL: "https://app.example/billing"}
}

func (f *fakeMP) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	reply := func(code int, v any) { w.WriteHeader(code); _ = json.NewEncoder(w).Encode(v) }
	if r.Header.Get("Authorization") != "Bearer "+token {
		reply(401, map[string]string{"error": "unauthorized"})
		return
	}
	var in map[string]any
	_ = json.NewDecoder(r.Body).Decode(&in)
	switch {
	case r.Method == "POST" && r.URL.Path == "/checkout/preferences":
		f.prefs = append(f.prefs, in)
		f.idem = append(f.idem, r.Header.Get("X-Idempotency-Key"))
		reply(201, map[string]string{"id": "pref_1", "init_point": "https://www.mercadopago.test/checkout?pref_id=pref_1"})
	case r.Method == "GET" && r.URL.Path == "/v1/payments/search":
		out := []any{}
		for _, p := range f.payments {
			if p["external_reference"] == r.URL.Query().Get("external_reference") {
				out = append(out, p)
			}
		}
		reply(200, map[string]any{"results": out})
	case r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/refunds"):
		f.idem = append(f.idem, r.Header.Get("X-Idempotency-Key"))
		reply(201, map[string]any{"id": 1})
	case r.Method == "GET" && strings.HasPrefix(r.URL.Path, "/v1/payments/"):
		p, ok := f.payments[strings.TrimPrefix(r.URL.Path, "/v1/payments/")]
		if !ok {
			reply(404, map[string]string{"error": "not_found"})
			return
		}
		reply(200, p)
	default:
		reply(404, nil)
	}
}

func (f *fakeMP) pay(id, ref, status string, amount float64, cur string) {
	f.mu.Lock()
	n, _ := json.Marshal(amount)
	f.payments[id] = map[string]any{"id": json.Number(id), "status": status, "transaction_amount": json.Number(n), "currency_id": cur,
		"external_reference": ref}
	f.mu.Unlock()
}

func TestSignatureVector(t *testing.T) {
	// Computed independently: HMAC-SHA256("test-secret", "id:123456;request-id:…;ts:1742505638683;").
	const want = "9183876b0461ce2d229394a1feef35d6e4c76e09358e7d4583705b7d14183a6a"
	rid := "bb56a2f1-6aae-46ac-982e-9dcd3581d08e"
	if got := mercadopago.Sign("test-secret", "1742505638683", rid, "123456"); got != want {
		t.Fatalf("sign = %s", got)
	}
	h := "ts=1742505638683,v1=" + want
	if !mercadopago.Verify("test-secret", h, rid, "123456") {
		t.Fatal("valid signature refused")
	}
	for name, c := range map[string][4]string{
		"secret":     {"other", h, rid, "123456"},
		"request id": {"test-secret", h, "x", "123456"},
		"data id":    {"test-secret", h, rid, "123457"},
		"no v1":      {"test-secret", "ts=1742505638683", rid, "123456"},
		"no secret":  {"", h, rid, "123456"},
	} {
		if mercadopago.Verify(c[0], c[1], c[2], c[3]) {
			t.Errorf("%s accepted", name)
		}
	}
}

func notification(p *mercadopago.Provider, id string, sign bool) billing.WebhookRequest {
	h := http.Header{}
	if sign {
		ts := fmt.Sprint(time.Now().UnixMilli())
		h.Set("x-request-id", "req-1")
		h.Set("x-signature", "ts="+ts+",v1="+mercadopago.Sign(p.WebhookSecret, ts, "req-1", id))
	}
	return billing.WebhookRequest{Header: h, Query: url.Values{"type": {"payment"}, "data.id": {id}},
		Body: []byte(`{"action":"payment.updated","type":"payment","data":{"id":"` + id + `"}}`)}
}

func TestChargeAndWebhook(t *testing.T) {
	f, p := newFake(t)
	c := billing.Customer{ID: "c1", Email: "ana@example.com", Currency: "BRL"}
	inv := billing.Invoice{ID: "inv_1", Number: "INV-1", Total: 4990, Currency: "BRL", DueAt: time.Now().Add(7 * 24 * time.Hour)}
	r, err := p.Charge(ctx, c, inv)
	if err != nil || r.Status != billing.ChargePending || !strings.Contains(r.URL, "pref_1") {
		t.Fatalf("charge %+v %v", r, err)
	}
	item := f.prefs[0]["items"].([]any)[0].(map[string]any)
	if item["unit_price"] != 49.9 || f.prefs[0]["external_reference"] != "inv_1:0" || f.idem[0] != "pref-inv_1:0" {
		t.Fatalf("preference %+v %v", f.prefs[0], f.idem)
	}
	f.pay("111", "inv_1:0", "approved", 49.9, "BRL")
	if r, _ := p.Charge(ctx, c, inv); r.Status != billing.ChargePaid || r.Ref != "111" {
		t.Fatalf("approved %+v", r)
	}
	// Past the due date without a payment the attempt fails.
	late := billing.Invoice{ID: "inv_2", Total: 100, Currency: "BRL", DueAt: time.Now().Add(-time.Hour)}
	if r, _ := p.Charge(ctx, c, late); r.Status != billing.ChargeFailed {
		t.Fatalf("overdue %+v", r)
	}

	ev, err := p.Webhook(ctx, notification(p, "111", true))
	if err != nil || ev.Kind != billing.WebhookPaid || ev.Amount != 4990 || ev.Currency != "BRL" || ev.InvoiceID != "inv_1" ||
		ev.ID != "payment:111:approved" {
		t.Fatalf("signed %+v %v", ev, err)
	}
	if ev, err := p.Webhook(ctx, notification(p, "111", false)); err != nil || ev.Kind != billing.WebhookPaid {
		t.Fatalf("unsigned (looked up) %+v %v", ev, err)
	}
	strict := *p
	strict.RequireSignature = true
	if _, err := strict.Webhook(ctx, notification(p, "111", false)); !errors.Is(err, billing.ErrBadSignature) {
		t.Fatalf("unsigned with RequireSignature: %v", err)
	}
	bad := notification(p, "111", true)
	bad.Query.Set("data.id", "112")
	if _, err := p.Webhook(ctx, bad); !errors.Is(err, billing.ErrBadSignature) {
		t.Fatalf("signature for another id: %v", err)
	}
	f.pay("113", "inv_3:0", "pending", 10, "BRL")
	if ev, _ := p.Webhook(ctx, notification(p, "113", true)); ev.Kind != billing.WebhookIgnore {
		t.Fatalf("pending %+v", ev)
	}
	if ev, err := p.Webhook(ctx, notification(p, "404", true)); err != nil || ev.Kind != billing.WebhookIgnore {
		t.Fatalf("unknown payment %+v %v", ev, err)
	}
	if _, err := p.Webhook(ctx, notification(p, "../x", false)); err == nil {
		t.Fatal("bad id accepted")
	}
	if err := p.Refund(ctx, c, billing.Invoice{ID: "inv_1", ProviderRef: "111"}, 500); err != nil || f.idem[len(f.idem)-1] != "refund-inv_1-0-500" {
		t.Fatal(f.idem, err)
	}
}

// The billing flow: a real webhook pays the invoice; a payment with another
// amount does not.
func TestFlow(t *testing.T) {
	f, p := newFake(t)
	clock := billingtest.NewClock()
	p.Now = clock.Now
	b, err := billing.New(billing.Config{}, billing.WithPlans(billing.Define(billing.Plan("pro", billing.Monthly("BRL", 49_00)))),
		billing.WithProvider(p), billing.WithClock(clock.Now))
	if err != nil {
		t.Fatal(err)
	}
	for _, o := range []string{"t1", "t2"} {
		if _, err := b.EnsureCustomer(ctx, o, billing.CustomerInput{Name: "Ana", Email: o + "@example.com"}); err != nil {
			t.Fatal(err)
		}
		if _, err := b.Subscribe(ctx, o, "pro", billing.Month); err != nil {
			t.Fatal(err)
		}
	}
	clock.Advance(31 * 24 * time.Hour)
	if _, err := b.RunRound(ctx); err != nil {
		t.Fatal(err)
	}
	i1, _ := b.Invoices(ctx, "t1", "", "", 1)
	i2, _ := b.Invoices(ctx, "t2", "", "", 1)
	f.pay("201", i1[0].ID+":0", "approved", 49, "BRL")
	f.pay("202", i2[0].ID+":0", "approved", 1, "BRL")
	for _, id := range []string{"201", "202", "201"} {
		if err := b.HandleWebhook(ctx, "mercadopago", notification(p, id, true)); err != nil {
			t.Fatal(err)
		}
	}
	if got, _ := b.Invoice(ctx, "t1", i1[0].ID); got.Status != billing.InvoicePaid || got.ProviderRef != "201" {
		t.Fatalf("t1 %+v", got)
	}
	if got, _ := b.Invoice(ctx, "t2", i2[0].ID); got.Status != billing.InvoiceOpen {
		t.Fatalf("t2 paid with another amount %+v", got)
	}
}

// FuzzVerify: arbitrary signature headers never panic, and none passes for
// another data id.
func FuzzVerify(f *testing.F) {
	f.Add("ts=1742505638683,v1=9183876b0461ce2d229394a1feef35d6e4c76e09358e7d4583705b7d14183a6a", "123456")
	f.Add("ts=,v1=", "")
	f.Add(",,,=,v1", "x")
	f.Fuzz(func(t *testing.T, header, id string) {
		ok := mercadopago.Verify("test-secret", header, "bb56a2f1-6aae-46ac-982e-9dcd3581d08e", id)
		if ok && id != "123456" && !strings.EqualFold(id, "123456") {
			t.Fatalf("verified %q for %q", header, id)
		}
	})
}
