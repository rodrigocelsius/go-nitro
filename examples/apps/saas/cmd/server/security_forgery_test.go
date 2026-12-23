package main

// T-07 (forged, stale, replayed and mismatched payment notifications) and
// T-08 (unsubscribe tokens), through the app's public routes. Each
// provider's own signature cases (Stripe, Asaas, Mercado Pago) and inbound
// Standard Webhooks/HMAC verification are tested in their packages
// (billing/*/…_test.go, webhooks/inbound_test.go).

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	nitrobilling "github.com/rodrigocelsius/go-nitro/modules/billing/v3"
	"github.com/rodrigocelsius/go-nitro/modules/billing/v3/manual"
)

// openInvoice gives owner org an open invoice of 10,00 BRL.
func openInvoice(t *testing.T, e *env, org, email string) *nitrobilling.Invoice {
	t.Helper()
	ctx := context.Background()
	if _, err := e.s.b.EnsureCustomer(ctx, org, nitrobilling.CustomerInput{Name: "Acme", Email: email}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.b.AddCharge(ctx, org, nitrobilling.ChargeInput{Description: "setup", Amount: 10_00, Actor: "test"}); err != nil {
		t.Fatal(err)
	}
	inv, err := e.s.b.InvoiceNow(ctx, org)
	if err != nil || inv.Status != nitrobilling.InvoiceOpen {
		t.Fatalf("invoice %+v %v", inv, err)
	}
	return inv
}

func (e *env) notifyPayment(sig string, body []byte) int {
	e.t.Helper()
	req, _ := http.NewRequest("POST", e.base+"/billing/webhooks/manual", strings.NewReader(string(body)))
	req.Header.Set("Content-Type", "application/json")
	if sig != "" {
		req.Header.Set(manual.Header, sig)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	resp.Body.Close()
	return resp.StatusCode
}

// TestPaymentNotificationForgery (T-07): only a fresh, signed notification
// for the right amount and currency pays an invoice, once.
func TestPaymentNotificationForgery(t *testing.T) {
	eachEngine(t, func(t *testing.T, engine string) {
		e := newEnv(t, engine, envOpts{production: true})
		ctx := context.Background()
		a := e.user("ana@example.com")
		a.newOrg("Acme")
		b := e.user("bia@example.com")
		b.newOrg("Beta")
		inv := openInvoice(t, e, a.org, a.email)
		invB := openInvoice(t, e, b.org, b.email)
		secret := e.vars["BILLING_MANUAL_SECRET"]
		good := &manual.Provider{Secret: secret}
		stale := &manual.Provider{Secret: secret, Now: func() time.Time { return time.Now().Add(-10 * time.Minute) }}
		future := &manual.Provider{Secret: secret, Now: func() time.Time { return time.Now().Add(10 * time.Minute) }}
		other := &manual.Provider{Secret: randHex(32)}
		note := func(id, invoice string, amount int64, currency string) []byte {
			raw, _ := json.Marshal(manual.Webhook{ID: id, InvoiceID: invoice, Paid: true, Amount: amount, Currency: currency, Reference: "PIX-1"})
			return raw
		}
		status := func(org, id string) string {
			got, err := e.s.b.Invoice(ctx, org, id)
			if err != nil {
				t.Fatal(err)
			}
			return got.Status
		}

		body := note("n1", inv.ID, inv.Total, "BRL")
		for name, sig := range map[string]string{
			"unsigned":     "",
			"garbage":      "t=1,v1=00",
			"wrong secret": other.Sign(body),
			"stale":        stale.Sign(body),
			"future":       future.Sign(body),
			"no timestamp": "v1=" + strings.SplitN(good.Sign(body), "v1=", 2)[1],
			"other body":   good.Sign(note("n1", inv.ID, inv.Total+1, "BRL")),
		} {
			if s := e.notifyPayment(sig, body); s < 400 {
				t.Errorf("%s notification → %d", name, s)
			}
			if st := status(a.org, inv.ID); st != nitrobilling.InvoiceOpen {
				t.Fatalf("%s notification left the invoice %s", name, st)
			}
		}
		// Signed, but the payment does not match the invoice.
		for name, b := range map[string][]byte{
			"short":         note("n2", inv.ID, inv.Total-1, "BRL"),
			"over":          note("n3", inv.ID, inv.Total+1, "BRL"),
			"other money":   note("n4", inv.ID, inv.Total, "USD"),
			"zero":          note("n5", inv.ID, 0, "BRL"),
			"negative":      note("n6", inv.ID, -inv.Total, "BRL"),
			"huge":          note("n7", inv.ID, 1<<62, "BRL"),
			"unknown":       note("n8", "inv_missing", inv.Total, "BRL"),
			"no invoice id": note("n9", "", inv.Total, "BRL"),
		} {
			_ = e.notifyPayment(good.Sign(b), b)
			if st := status(a.org, inv.ID); st != nitrobilling.InvoiceOpen {
				t.Fatalf("%s payment left the invoice %s", name, st)
			}
		}
		// The genuine one pays it; replays (same id, or same body re-signed)
		// change nothing and publish nothing more.
		if s := e.notifyPayment(good.Sign(body), body); s != 200 {
			t.Fatalf("genuine notification → %d", s)
		}
		if st := status(a.org, inv.ID); st != nitrobilling.InvoicePaid {
			t.Fatalf("after payment: %s", st)
		}
		e.flush()
		events := func() int {
			r := a.send("GET", "/webhooks/messages?event_type=invoice.paid", nil).must(t, "messages")
			n := strings.Count(string(r.raw), `"invoice.paid"`)
			return n
		}
		e.eventually(func() bool { return events() == 1 })
		before := events()
		if before != 1 {
			t.Fatalf("invoice.paid published %d times, want 1", before)
		}
		for range 3 {
			if s := e.notifyPayment(good.Sign(body), body); s != 200 {
				t.Errorf("replay → %d", s)
			}
		}
		again := note("n10", inv.ID, inv.Total, "BRL") // a new id for a paid invoice
		_ = e.notifyPayment(good.Sign(again), again)
		e.flush()
		if after := events(); after != before {
			t.Errorf("replays published invoice.paid again: %d → %d", before, after)
		}
		// A's notification cannot pay B's invoice by naming it with A's amount
		// in another currency, nor be replayed against it.
		cross := note("n1", invB.ID, invB.Total, "BRL") // A's notification id reused for B
		_ = e.notifyPayment(good.Sign(cross), cross)
		if st := status(b.org, invB.ID); st != nitrobilling.InvoiceOpen {
			t.Errorf("a reused notification id paid another owner's invoice: %s", st)
		}
		// An unknown provider is not found; a huge body is refused.
		if s := e.notifyPayment(good.Sign(body), body); s != 200 {
			t.Errorf("idempotent replay → %d", s)
		}
		huge := []byte(`{"id":"` + strings.Repeat("x", 2<<20) + `"}`)
		if s := e.notifyPayment(good.Sign(huge), huge); s != 413 && s != 400 && s != 422 {
			t.Errorf("2 MiB notification → %d", s)
		}
		req, _ := http.NewRequest("POST", e.base+"/billing/webhooks/stripe", strings.NewReader("{}"))
		if resp, err := http.DefaultClient.Do(req); err != nil || resp.StatusCode != 404 {
			t.Errorf("unconfigured provider: %v %v", resp, err)
		}
	})
}

// TestUnsubscribeTokens (T-08): a token turns off one category's e-mail of
// one recipient; edits to it are refused, and required e-mail (identity's
// auth.message) is never stopped.
func TestUnsubscribeTokens(t *testing.T) {
	eachEngine(t, func(t *testing.T, engine string) {
		e := newEnv(t, engine, envOpts{production: true})
		ctx := context.Background()
		a := e.user("ana@example.com")
		a.newOrg("Acme")
		acc, _ := e.s.id.AccountByEmail(ctx, a.email)
		tok := e.s.ntf.UnsubscribeToken(a.org, acc.ID, "example")
		payload, sig, _ := strings.Cut(tok, ".")
		forge := func(tenant, rcpt, cat string) string {
			return base64.RawURLEncoding.EncodeToString([]byte("1\x00"+tenant+"\x00"+rcpt+"\x00"+cat)) + "." + sig
		}
		other := e.s.ntf.UnsubscribeToken("tenant-b", acc.ID, "example")
		flip := []byte(sig)
		flip[3] ^= 1
		for name, bad := range map[string]string{
			"other category":       forge(a.org, acc.ID, "account"),
			"other recipient":      forge(a.org, "someone-else", "example"),
			"other tenant":         forge("tenant-b", acc.ID, "example"),
			"signature flipped":    payload + "." + string(flip),
			"signature of another": payload + "." + strings.SplitN(other, ".", 2)[1],
			"no signature":         payload,
			"padded":               payload + "=." + sig,
			"empty":                "",
			"huge":                 strings.Repeat("A", 4096) + "." + sig,
		} {
			r := e.anon().send("POST", "/notifications/unsubscribe?token="+bad, nil)
			if r.status != 400 {
				t.Errorf("%s token → %d", name, r.status)
			}
		}
		prefs := func() string {
			return string(a.send("GET", "/notifications/preferences", nil).must(t, "prefs").raw)
		}
		before := prefs()
		if before != prefs() {
			t.Fatal("preferences unstable")
		}
		// The genuine token works.
		if r := e.anon().send("POST", "/notifications/unsubscribe?token="+tok, nil); r.status != 200 {
			t.Fatalf("genuine token → %s", r)
		}
		if prefs() == before {
			t.Fatalf("unsubscribe changed nothing: %s", before)
		}
		// A category holding a required type (billing.payment_failed) cannot
		// be turned off, even with a genuine token.
		if r := e.anon().send("POST", "/notifications/unsubscribe?token="+e.s.ntf.UnsubscribeToken(a.org, acc.ID, "billing"), nil); r.status != 400 {
			t.Errorf("unsubscribe from billing (required) → %d", r.status)
		}
		// Even a genuine token for the required category does not stop
		// identity's e-mails (password reset still arrives).
		acct := e.s.ntf.UnsubscribeToken("", "", "account")
		_ = e.anon().send("POST", "/notifications/unsubscribe?token="+acct, nil)
		_ = e.anon().send("POST", "/notifications/unsubscribe?token="+e.s.ntf.UnsubscribeToken(a.org, acc.ID, "account"), nil)
		n := len(e.mails(a.email))
		e.anon().send("POST", "/auth/password/forgot", map[string]any{"email": a.email}).must(t, "forgot")
		deadline := time.Now().Add(5 * time.Second)
		for len(e.mails(a.email)) == n && time.Now().Before(deadline) {
			e.flush()
			time.Sleep(20 * time.Millisecond)
		}
		if len(e.mails(a.email)) == n {
			t.Fatalf("reset e-mail stopped by an unsubscribe (%d mails)", n)
		}
	})
}
