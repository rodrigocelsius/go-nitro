package manual_test

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/rodrigocelsius/go-nitro/modules/billing/v3"
	"github.com/rodrigocelsius/go-nitro/modules/billing/v3/manual"
)

var ctx = context.Background()

func req(p *manual.Provider, body string) billing.WebhookRequest {
	h := http.Header{}
	h.Set(manual.Header, p.Sign([]byte(body)))
	return billing.WebhookRequest{Header: h, Body: []byte(body)}
}

func TestCharge(t *testing.T) {
	inv := billing.Invoice{ID: "inv_1", Total: 100}
	p := &manual.Provider{PayURL: "https://app.example/pay/"}
	for _, name := range []string{"Ana +pay", "Ana +fail", "Ana"} {
		r, err := p.Charge(ctx, billing.Customer{Name: name}, inv)
		if err != nil || r.Status != billing.ChargePending || r.URL != "https://app.example/pay/inv_1" {
			t.Fatalf("%s outside development: %+v %v", name, r, err)
		}
	}
	p.Development = true
	for name, want := range map[string]string{"Ana +pay": billing.ChargePaid, "x": billing.ChargePending} {
		if r, _ := p.Charge(ctx, billing.Customer{Name: name}, inv); r.Status != want {
			t.Fatalf("%s: %+v", name, r)
		}
	}
	if r, _ := p.Charge(ctx, billing.Customer{Email: "ana+FAIL@example.com"}, inv); r.Status != billing.ChargeFailed || r.Error == "" {
		t.Fatalf("+fail: %+v", r)
	}
}

func TestWebhook(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	p := &manual.Provider{Secret: "s3cret", Now: func() time.Time { return now }}
	ev, err := p.Webhook(ctx, req(p, `{"id":"n1","invoice_id":"inv_1","paid":true,"amount":4900,"currency":"BRL","reference":"PIX 1"}`))
	if err != nil || ev.Kind != billing.WebhookPaid || ev.Amount != 4900 || ev.Currency != "BRL" || ev.ID != "n1" || ev.Ref != "PIX 1" {
		t.Fatalf("paid %+v %v", ev, err)
	}
	ev, err = p.Webhook(ctx, req(p, `{"id":"n2","invoice_id":"inv_1","paid":false,"error":"boleto expired"}`))
	if err != nil || ev.Kind != billing.WebhookFailed || ev.Error != "boleto expired" {
		t.Fatalf("failed %+v %v", ev, err)
	}
	for _, body := range []string{`{"invoice_id":"inv_1","paid":true,"amount":1,"currency":"BRL"}`, `{"id":"x","paid":true}`,
		`{"id":"x","invoice_id":"i","paid":true,"currency":"BRL"}`, `{"id":"x","invoice_id":"i","paid":true,"amount":1}`, `nope`} {
		if _, err := p.Webhook(ctx, req(p, body)); err == nil || errors.Is(err, billing.ErrBadSignature) {
			t.Fatalf("accepted %s: %v", body, err)
		}
	}
	signed := req(p, `{"id":"n1","invoice_id":"inv_1","paid":true,"amount":4900,"currency":"BRL"}`)
	signed.Body = []byte(`{"id":"n1","invoice_id":"inv_1","paid":true,"amount":1,"currency":"BRL"}`)
	if _, err := p.Webhook(ctx, signed); !errors.Is(err, billing.ErrBadSignature) {
		t.Fatalf("tampered: %v", err)
	}
	late := req(p, `{"id":"n3","invoice_id":"inv_1","paid":false}`)
	now = now.Add(10 * time.Minute)
	if _, err := p.Webhook(ctx, late); !errors.Is(err, billing.ErrBadSignature) {
		t.Fatalf("old signature: %v", err)
	}
	if _, err := (&manual.Provider{}).Webhook(ctx, req(&manual.Provider{}, `{}`)); !errors.Is(err, billing.ErrBadSignature) {
		t.Fatalf("no secret: %v", err)
	}
}
