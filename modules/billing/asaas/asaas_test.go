package asaas_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rodrigocelsius/go-nitro/modules/billing/v3"
	"github.com/rodrigocelsius/go-nitro/modules/billing/v3/asaas"
	"github.com/rodrigocelsius/go-nitro/modules/billing/v3/billingtest"
)

var ctx = context.Background()

// apiKey is built at run time: secret-looking literals are not committed.
var apiKey = strings.Join([]string{"aact", "test", "fake"}, "_")

type fakeAsaas struct {
	mu        sync.Mutex
	customers map[string]map[string]any // by id
	payments  map[string]map[string]any
	created   int
	refunds   []string
	down      bool
}

func newFake(t *testing.T) (*fakeAsaas, *asaas.Provider) {
	f := &fakeAsaas{customers: map[string]map[string]any{}, payments: map[string]map[string]any{}}
	srv := httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(srv.Close)
	return f, &asaas.Provider{APIKey: apiKey, WebhookToken: "hook-token", BaseURL: srv.URL, HTTPClient: srv.Client()}
}

func (f *fakeAsaas) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	reply := func(code int, v any) { w.WriteHeader(code); _ = json.NewEncoder(w).Encode(v) }
	if r.Header.Get("access_token") != apiKey || r.Header.Get("User-Agent") == "" {
		reply(401, map[string]any{"errors": []any{map[string]string{"code": "invalid_access_token"}}})
		return
	}
	if f.down {
		reply(503, nil)
		return
	}
	var in map[string]any
	_ = json.NewDecoder(r.Body).Decode(&in)
	q := r.URL.Query()
	list := func(src map[string]map[string]any, match func(map[string]any) bool) {
		out := []any{}
		for _, v := range src {
			if match(v) {
				out = append(out, v)
			}
		}
		reply(200, map[string]any{"data": out})
	}
	switch {
	case r.Method == "GET" && r.URL.Path == "/customers":
		list(f.customers, func(c map[string]any) bool { return c["externalReference"] == q.Get("externalReference") })
	case r.Method == "POST" && r.URL.Path == "/customers":
		id := fmt.Sprintf("cus_%d", len(f.customers)+1)
		in["id"] = id
		f.customers[id] = in
		reply(200, in)
	case r.Method == "GET" && r.URL.Path == "/payments":
		list(f.payments, func(p map[string]any) bool {
			if ref := q.Get("externalReference"); ref != "" {
				return p["externalReference"] == ref
			}
			return p["customer"] == q.Get("customer") && p["billingType"] == q.Get("billingType") && p["status"] == q.Get("status")
		})
	case r.Method == "POST" && r.URL.Path == "/payments":
		f.created++
		id := fmt.Sprintf("pay_%d", f.created)
		in["id"], in["status"], in["invoiceUrl"] = id, "PENDING", "https://www.asaas.test/i/"+id
		if tok, _ := in["creditCardToken"].(string); tok != "" {
			if tok == "tok_declined" {
				reply(400, map[string]any{"errors": []any{map[string]string{"code": "invalid_creditCard", "description": "declined"}}})
				return
			}
			in["status"] = "CONFIRMED"
		}
		f.payments[id] = in
		reply(200, in)
	case r.Method == "GET" && strings.HasPrefix(r.URL.Path, "/payments/") && strings.HasSuffix(r.URL.Path, "/pixQrCode"):
		reply(200, map[string]string{"encodedImage": "iVBOR", "payload": "00020126"})
	case r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/refund"):
		f.refunds = append(f.refunds, r.URL.Path+":"+fmt.Sprint(in["value"]))
		reply(200, map[string]any{})
	case r.Method == "GET" && strings.HasPrefix(r.URL.Path, "/payments/"):
		p, ok := f.payments[strings.TrimPrefix(r.URL.Path, "/payments/")]
		if !ok {
			reply(404, map[string]any{"errors": []any{map[string]string{"code": "not_found"}}})
			return
		}
		reply(200, p)
	default:
		reply(404, nil)
	}
}

func (f *fakeAsaas) set(id, status string, card string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.payments[id]["status"] = status
	if card != "" {
		f.payments[id]["billingType"] = "CREDIT_CARD"
		f.payments[id]["creditCard"] = map[string]string{"creditCardToken": card}
	}
}

func hook(body, token string) billing.WebhookRequest {
	h := http.Header{}
	h.Set("asaas-access-token", token)
	return billing.WebhookRequest{Header: h, Body: []byte(body)}
}

func TestChargeAndWebhook(t *testing.T) {
	f, p := newFake(t)
	c := billing.Customer{ID: "c1", Name: "Ana", TaxID: "12345678909", Currency: "BRL"}
	id, err := p.EnsureCustomer(ctx, c)
	if err != nil || id != "cus_1" {
		t.Fatal(id, err)
	}
	if again, _ := p.EnsureCustomer(ctx, c); again != id || len(f.customers) != 1 {
		t.Fatal("customer created twice")
	}
	c.Provider, c.ProviderID = "asaas", id
	inv := billing.Invoice{ID: "inv_1", Number: "INV-1", Total: 4990, Currency: "BRL", DueAt: time.Now().AddDate(0, 0, 7)}
	r, err := p.Charge(ctx, c, inv)
	if err != nil || r.Status != billing.ChargePending || r.Ref != "pay_1" || !strings.Contains(r.URL, "pay_1") {
		t.Fatalf("charge %+v %v", r, err)
	}
	if f.payments["pay_1"]["value"] != 49.9 || f.payments["pay_1"]["billingType"] != "UNDEFINED" {
		t.Fatalf("payment %+v", f.payments["pay_1"])
	}
	if r2, _ := p.Charge(ctx, c, inv); r2.Ref != "pay_1" || f.created != 1 {
		t.Fatal("a retried attempt created another payment")
	}
	if img, payload, err := p.PixQRCode(ctx, "pay_1"); err != nil || img == "" || payload == "" {
		t.Fatal(img, payload, err)
	}
	// Webhooks: token checked, state read back from the API.
	body := `{"id":"evt_1","event":"PAYMENT_RECEIVED","payment":{"id":"pay_1","status":"RECEIVED","value":0.01}}`
	for _, tok := range []string{"", "wrong", "hook-token "} {
		if _, err := p.Webhook(ctx, hook(body, tok)); !errors.Is(err, billing.ErrBadSignature) {
			t.Fatalf("token %q: %v", tok, err)
		}
	}
	ev, err := p.Webhook(ctx, hook(body, "hook-token"))
	if err != nil || ev.Kind != billing.WebhookIgnore {
		t.Fatalf("still pending at the API: %+v %v", ev, err)
	}
	f.set("pay_1", "RECEIVED", "tok_1")
	ev, err = p.Webhook(ctx, hook(body, "hook-token"))
	if err != nil || ev.Kind != billing.WebhookPaid || ev.Amount != 4990 || ev.InvoiceID != "inv_1" || ev.ID != "evt_1" || ev.Currency != "BRL" {
		t.Fatalf("paid %+v %v", ev, err)
	}
	if ev, _ := p.Webhook(ctx, hook(`{"event":"PAYMENT_RECEIVED","payment":{"id":"pay_404"}}`, "hook-token")); ev.Kind != "" {
		t.Fatalf("unknown payment %+v", ev)
	}
	if ev, _ := p.Webhook(ctx, hook(`{"event":"TRANSFER_DONE"}`, "hook-token")); ev.Kind != billing.WebhookIgnore {
		t.Fatal("other events are ignored")
	}
	// With a saved card the next invoice is charged at once.
	f.set("pay_1", "CONFIRMED", "tok_1")
	r, err = p.Charge(ctx, c, billing.Invoice{ID: "inv_2", Total: 4990, Currency: "BRL", DueAt: time.Now()})
	if err != nil || r.Status != billing.ChargePaid || f.payments[r.Ref]["creditCardToken"] != "tok_1" {
		t.Fatalf("saved card %+v %v", r, err)
	}
	f.set("pay_1", "CONFIRMED", "tok_declined")
	f.set(r.Ref, "REFUNDED", "")
	if r, _ := p.Charge(ctx, c, billing.Invoice{ID: "inv_3", Total: 100, Currency: "BRL"}); r.Status != billing.ChargeFailed {
		t.Fatalf("declined card %+v", r)
	}
	if err := p.Refund(ctx, c, billing.Invoice{ID: "inv_1", Number: "INV-1", ProviderRef: "pay_1"}, 1050); err != nil || f.refunds[0] != "/payments/pay_1/refund:10.5" {
		t.Fatal(f.refunds, err)
	}
	if r, _ := p.Charge(ctx, c, billing.Invoice{ID: "inv_4", Total: 100, Currency: "USD"}); r.Status != billing.ChargeFailed {
		t.Fatal("non-BRL invoice")
	}
	f.down = true
	if _, err := p.Charge(ctx, c, billing.Invoice{ID: "inv_5", Total: 100, Currency: "BRL"}); err == nil || strings.Contains(err.Error(), apiKey) {
		t.Fatalf("outage: %v", err)
	}
}

// The billing flow: the invoice waits for PIX, a forged webhook changes
// nothing, the real one pays it once.
func TestFlow(t *testing.T) {
	f, p := newFake(t)
	clock := billingtest.NewClock()
	b, err := billing.New(billing.Config{}, billing.WithPlans(billing.Define(billing.Plan("pro", billing.Monthly("BRL", 49_00)))),
		billing.WithProvider(p), billing.WithClock(clock.Now))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.EnsureCustomer(ctx, "t1", billing.CustomerInput{Name: "Ana", TaxID: "12345678909"}); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Subscribe(ctx, "t1", "pro", billing.Month); err != nil {
		t.Fatal(err)
	}
	clock.Advance(31 * 24 * time.Hour)
	if _, err := b.RunRound(ctx); err != nil {
		t.Fatal(err)
	}
	invs, _ := b.Invoices(ctx, "t1", "", "", 10)
	inv := invs[0]
	if inv.Status != billing.InvoiceOpen || inv.ProviderRef != "pay_1" || inv.PaymentURL == "" {
		t.Fatalf("pending %+v", inv)
	}
	body := `{"id":"evt_9","event":"PAYMENT_RECEIVED","payment":{"id":"pay_1"}}`
	if err := b.HandleWebhook(ctx, "asaas", hook(body, "guess")); !errors.Is(err, billing.ErrBadSignature) {
		t.Fatal(err)
	}
	f.set("pay_1", "RECEIVED", "")
	for range 2 {
		if err := b.HandleWebhook(ctx, "asaas", hook(body, "hook-token")); err != nil {
			t.Fatal(err)
		}
	}
	if got, _ := b.Invoice(ctx, "t1", inv.ID); got.Status != billing.InvoicePaid {
		t.Fatalf("not paid %+v", got)
	}
}

// FuzzWebhook: any event body with the right token, and any payment
// the API returns for it, is refused or yields a well-formed event.
func FuzzWebhook(f *testing.F) {
	f.Add([]byte(`{"id":"evt_1","event":"PAYMENT_RECEIVED","payment":{"id":"pay_1"}}`),
		[]byte(`{"id":"pay_1","status":"RECEIVED","value":49.9,"externalReference":"inv_1"}`))
	f.Add([]byte(`{"event":"PAYMENT_OVERDUE","payment":{"id":"pay_1"}}`), []byte(`{"id":"pay_1","status":"OVERDUE","value":-1}`))
	f.Add([]byte(`{"event":"PAYMENT_RECEIVED","payment":{"id":"../x"}}`), []byte(`{"status":"CONFIRMED","value":1e300}`))
	var mu sync.Mutex
	var reply []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		_, _ = w.Write(reply)
	}))
	f.Cleanup(srv.Close)
	p := &asaas.Provider{APIKey: apiKey, WebhookToken: "hook-token", BaseURL: srv.URL, HTTPClient: srv.Client()}
	f.Fuzz(func(t *testing.T, body, payment []byte) {
		mu.Lock()
		reply = payment
		mu.Unlock()
		ev, err := p.Webhook(ctx, hook(string(body), "hook-token"))
		if err != nil {
			return
		}
		if ev.Kind == billing.WebhookPaid && (ev.Amount <= 0 || ev.Currency == "" || ev.ID == "") {
			t.Fatalf("malformed event %+v from %q / %q", ev, body, payment)
		}
	})
}
