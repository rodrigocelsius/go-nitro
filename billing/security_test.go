package billing_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/rodrigocelsius/go-nitro/billing/v2"
	"github.com/rodrigocelsius/go-nitro/billing/v2/billingtest"
	"github.com/rodrigocelsius/go-nitro/billing/v2/manual"
)

// manualKit is billing with the manual provider: its notifications are
// verified for real (HMAC, timestamp).
func manualKit(t *testing.T) (*billing.Billing, *manual.Provider, *billingtest.Clock, *billing.MemoryStore) {
	t.Helper()
	clock := billingtest.NewClock()
	store := billing.NewMemoryStore()
	p := &manual.Provider{Secret: strings.Repeat("s", 32), Now: clock.Now}
	b, err := billing.New(billing.Config{}, billing.WithPlans(catalog()), billing.WithStore(store), billing.WithProvider(p),
		billing.WithClock(clock.Now))
	if err != nil {
		t.Fatal(err)
	}
	return b, p, clock, store
}

func manualNote(p *manual.Provider, w manual.Webhook) billing.WebhookRequest {
	body, _ := json.Marshal(w)
	h := http.Header{}
	h.Set(manual.Header, p.Sign(body))
	return billing.WebhookRequest{Header: h, Body: body}
}

// TestSecurityWebhooks: a forged, stale, replayed, short, foreign-currency or
// cross-customer notification never pays an invoice. (Stripe, Asaas and
// Mercado Pago run the same cases in their packages.)
func TestSecurityWebhooks(t *testing.T) {
	b, p, clock, store := manualKit(t)
	for _, o := range []string{"t1", "t2"} {
		if _, err := b.EnsureCustomer(ctx, o, billing.CustomerInput{Name: o, Email: o + "@example.com"}); err != nil {
			t.Fatal(err)
		}
		if _, err := b.Subscribe(ctx, o, "basic", billing.Month); err != nil {
			t.Fatal(err)
		}
	}
	clock.Advance(31 * day)
	if _, err := b.RunRound(ctx); err != nil {
		t.Fatal(err)
	}
	inv, _ := b.Invoices(ctx, "t1", "", "", 1)
	inv1 := inv[0]
	status := func() string {
		got, err := b.Invoice(ctx, "t1", inv1.ID)
		if err != nil {
			t.Fatal(err)
		}
		return got.Status
	}
	ok := manual.Webhook{ID: "n-ok", InvoiceID: inv1.ID, Paid: true, Amount: inv1.Total, Currency: "BRL"}

	forged := manualNote(p, ok)
	forged.Header.Set(manual.Header, strings.Replace(forged.Header.Get(manual.Header), "v1=", "v1=00", 1))
	tampered := manualNote(p, ok)
	tampered.Body = []byte(strings.Replace(string(tampered.Body), `"n-ok"`, `"n-xx"`, 1))
	other := &manual.Provider{Secret: strings.Repeat("x", 32), Now: clock.Now}
	for name, req := range map[string]billing.WebhookRequest{
		"forged":       forged,
		"tampered":     tampered,
		"other secret": manualNote(other, ok),
		"unsigned":     {Header: http.Header{}, Body: forged.Body},
	} {
		if err := b.HandleWebhook(ctx, "manual", req); !errors.Is(err, billing.ErrBadSignature) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// Signed 10 minutes ago: outside the tolerance.
	stale := manualNote(&manual.Provider{Secret: p.Secret, Now: func() time.Time { return clock.Now().Add(-10 * time.Minute) }}, ok)
	if err := b.HandleWebhook(ctx, "manual", stale); !errors.Is(err, billing.ErrBadSignature) {
		t.Errorf("stale: %v", err)
	}
	// Valid signatures with the wrong amount or currency, or another customer's
	// invoice under t1's: ignored (audited), the invoice stays open.
	inv2, _ := b.Invoices(ctx, "t2", "", "", 1)
	for _, w := range []manual.Webhook{
		{ID: "n-short", InvoiceID: inv1.ID, Paid: true, Amount: inv1.Total - 1, Currency: "BRL"},
		{ID: "n-more", InvoiceID: inv1.ID, Paid: true, Amount: inv1.Total + 1, Currency: "BRL"},
		{ID: "n-usd", InvoiceID: inv1.ID, Paid: true, Amount: inv1.Total, Currency: "USD"},
		{ID: "n-max", InvoiceID: inv1.ID, Paid: true, Amount: math.MaxInt64, Currency: "BRL"},
		{ID: "n-t2", InvoiceID: inv2[0].ID, Paid: true, Amount: inv1.Total - 1, Currency: "BRL"},
	} {
		if err := b.HandleWebhook(ctx, "manual", manualNote(p, w)); err != nil && !errors.Is(err, billing.ErrNotFound) {
			t.Errorf("%s: %v", w.ID, err)
		}
		if s := status(); s != billing.InvoiceOpen {
			t.Fatalf("%s paid the invoice (%s)", w.ID, s)
		}
	}
	// Paid once; the replay of a failure with the same id changes nothing.
	if err := b.HandleWebhook(ctx, "manual", manualNote(p, ok)); err != nil || status() != billing.InvoicePaid {
		t.Fatalf("payment: %v %s", err, status())
	}
	replay := ok
	replay.Paid, replay.Error = false, "declined"
	if err := b.HandleWebhook(ctx, "manual", manualNote(p, replay)); err != nil || status() != billing.InvoicePaid {
		t.Fatalf("replay: %v %s", err, status())
	}
	audits := 0
	for _, e := range store.Events() {
		if e.Type == billing.EventAudit && strings.Contains(string(e.Data), "mismatch") {
			audits++
		}
	}
	if audits < 4 {
		t.Errorf("mismatched payments audited %d times, want 4+", audits)
	}
}

// TestSecurityAmounts: amounts entered by the app or operators are capped,
// so invoice sums cannot overflow.
func TestSecurityAmounts(t *testing.T) {
	k := newKit(t)
	k.customer(t, "t1")
	for _, a := range []int64{billing.MaxAmount + 1, -billing.MaxAmount - 1, math.MaxInt64, math.MinInt64} {
		if _, err := k.b.AddCharge(ctx, "t1", billing.ChargeInput{Description: "x", Amount: a}); err == nil {
			t.Errorf("charge %d accepted", a)
		}
		if _, err := k.b.GrantCredit(ctx, "t1", a, "x", nil, "admin"); err == nil {
			t.Errorf("credit %d accepted", a)
		}
		if _, err := k.b.SetSpendLimit(ctx, "t1", a); err == nil {
			t.Errorf("spend limit %d accepted", a)
		}
		if _, err := k.b.CreateCoupon(ctx, billing.Coupon{Code: fmt.Sprintf("C%d", a&0xffff), AmountOff: a, Currency: "BRL", Duration: "once"}, "admin"); err == nil {
			t.Errorf("coupon amount_off %d accepted", a)
		}
	}
	// The largest charges still bill: no overflow in the invoice.
	for range 3 {
		if _, err := k.b.AddCharge(ctx, "t1", billing.ChargeInput{Description: "big", Amount: billing.MaxAmount}); err != nil {
			t.Fatal(err)
		}
	}
	inv, err := k.b.InvoiceNow(ctx, "t1")
	if err != nil || inv.Total != 3*billing.MaxAmount {
		t.Fatalf("invoice %+v %v", inv, err)
	}
	if _, err := k.b.Refund(ctx, inv.ID, -1, "admin"); err == nil {
		t.Error("negative refund accepted")
	}
}

// FuzzManualWebhook: any signed body either is refused or yields a
// well-formed event; nothing panics.
func FuzzManualWebhook(f *testing.F) {
	f.Add([]byte(`{"id":"n1","invoice_id":"inv_1","paid":true,"amount":100,"currency":"BRL"}`))
	f.Add([]byte(`{"id":"n1","invoice_id":"inv_1","paid":true,"amount":-1,"currency":"brl"}`))
	f.Add([]byte(`{"id":"","invoice_id":""}`))
	f.Add([]byte(`[]`))
	p := &manual.Provider{Secret: strings.Repeat("s", 32)}
	f.Fuzz(func(t *testing.T, body []byte) {
		h := http.Header{}
		h.Set(manual.Header, p.Sign(body))
		ev, err := p.Webhook(ctx, billing.WebhookRequest{Header: h, Body: body})
		if err != nil {
			return
		}
		if ev.ID == "" || ev.InvoiceID == "" || ev.Kind == billing.WebhookPaid && (ev.Amount <= 0 || ev.Currency == "") {
			t.Fatalf("malformed event %+v from %q", ev, body)
		}
	})
}
