package billing_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/rodrigocelsius/go-nitro/modules/billing/v3"
	"github.com/rodrigocelsius/go-nitro/modules/billing/v3/billingtest"
	"github.com/rodrigocelsius/go-nitro/modules/billing/v3/manual"
	nitro "github.com/rodrigocelsius/go-nitro/v3"
)

func TestWebhookRoute(t *testing.T) {
	clock := billingtest.NewClock()
	clock.Set(time.Now().UTC().Truncate(time.Second))
	mp := &manual.Provider{Secret: "s3cret", Now: clock.Now}
	events := &billingtest.Events{}
	b, err := billing.New(billing.Config{}, billing.WithPlans(catalog()), billing.WithProvider(mp), billing.WithClock(clock.Now),
		billing.WithHooks(billing.Hooks{OnEvent: events.Hook}))
	if err != nil {
		t.Fatal(err)
	}
	app := nitro.New(nitro.Config{DisableTelemetry: true})
	b.MountWebhooks(app, "/billing")
	base := billingtest.Serve(t, app)

	if _, err := b.EnsureCustomer(ctx, "t1", billing.CustomerInput{Name: "Ana"}); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Subscribe(ctx, "t1", "basic", billing.Month); err != nil {
		t.Fatal(err)
	}
	clock.Advance(31 * day)
	if _, err := b.RunRound(ctx); err != nil {
		t.Fatal(err)
	}
	invs, _ := b.Invoices(ctx, "t1", "", "", 10)
	inv := invs[0]
	if inv.Status != billing.InvoiceOpen {
		t.Fatalf("manual invoice %+v", inv)
	}

	post := func(provider string, body []byte, sig string) int {
		t.Helper()
		req, _ := http.NewRequest("POST", base+"/billing/webhooks/"+provider, bytes.NewReader(body))
		if sig != "" {
			req.Header.Set(manual.Header, sig)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}
	body := func(id string, amount int64) []byte {
		b, _ := json.Marshal(manual.Webhook{ID: id, InvoiceID: inv.ID, Paid: true, Amount: amount, Currency: "BRL", Reference: "PIX"})
		return b
	}
	short := body("n1", inv.Total-1)
	if code := post("manual", short, mp.Sign(short)); code != 200 {
		t.Fatalf("short payment: %d", code)
	}
	if got, _ := b.Invoice(ctx, "", inv.ID); got.Status != billing.InvoiceOpen {
		t.Fatal("a short payment settled the invoice")
	}
	ok := body("n2", inv.Total)
	for code, req := range map[int][2]string{
		401: {string(ok), "t=1,v1=00"},
		422: {"{}", mp.Sign([]byte("{}"))},
	} {
		if got := post("manual", []byte(req[0]), req[1]); got != code {
			t.Fatalf("want %d, got %d", code, got)
		}
	}
	if code := post("stripe", ok, mp.Sign(ok)); code != 404 {
		t.Fatalf("unconfigured provider: %d", code)
	}
	if code := post("../manual", ok, mp.Sign(ok)); code != 404 {
		t.Fatalf("bad provider name: %d", code)
	}
	big := []byte(`{"id":"` + strings.Repeat("x", 300<<10) + `"}`)
	if code := post("manual", big, mp.Sign(big)); code != 413 {
		t.Fatalf("large body: %d", code)
	}
	sig := mp.Sign(ok)
	for range 3 { // replays are acknowledged
		if code := post("manual", ok, sig); code != 200 {
			t.Fatalf("paid: %d", code)
		}
	}
	got, _ := b.Invoice(ctx, "", inv.ID)
	if got.Status != billing.InvoicePaid || got.ProviderRef != "PIX" {
		t.Fatalf("not paid %+v", got)
	}
	if _, err := b.DeliverEvents(ctx); err != nil {
		t.Fatal(err)
	}
	if n := events.Count(billing.EventInvoicePaid); n != 1 {
		t.Fatalf("%d invoice.paid events", n)
	}
	if n := events.Count(billing.EventAudit); n != 1 {
		t.Fatalf("mismatch not audited: %v", events.Types())
	}
}
