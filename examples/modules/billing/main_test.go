package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/rodrigocelsius/go-nitro/modules/billing/v3"
	"github.com/rodrigocelsius/go-nitro/modules/billing/v3/billingtest"
	"github.com/rodrigocelsius/go-nitro/modules/billing/v3/manual"
	"github.com/rodrigocelsius/go-nitro/modules/identity/v3"
	"github.com/rodrigocelsius/go-nitro/modules/identity/v3/identitytest"
	nitro "github.com/rodrigocelsius/go-nitro/v3"
)

const pw = "correct horse battery"

// TestPlansGuardRoutesAndInvoicesArePaid: free allows one project and no
// export; pro (trial) allows both; after the trial an invoice is issued and
// a signed notification from the manual provider pays it.
func TestPlansGuardRoutesAndInvoicesArePaid(t *testing.T) {
	ctx := context.Background()
	clock := billingtest.NewClock()
	clock.Set(time.Now().UTC())
	prov := &manual.Provider{Secret: strings.Repeat("k", 32), Now: clock.Now}
	ik := identitytest.New(t, identity.Config{Development: true})
	b, err := New(billing.Config{}, billing.WithProvider(prov), billing.WithClock(clock.Now))
	if err != nil {
		t.Fatal(err)
	}
	app := nitro.New(nitro.Config{DisableTelemetry: true})
	Routes(app, ik.ID, b, NewProjects())
	base := identitytest.Serve(t, app)

	c := identitytest.NewClient(t, base)
	if r := c.Do("POST", "/auth/register", map[string]any{"email": "ana@example.com", "password": pw, "name": "Ana"}); r.Status >= 300 {
		t.Fatalf("register: %d %s", r.Status, r.Raw)
	}
	ik.ID.Flush() // identity mails in the background
	if r := c.Do("POST", "/auth/verify-email", map[string]any{"token": ik.Mailer.Token("ana@example.com", "verify_email")}); r.Status >= 300 {
		t.Fatalf("verify: %d %s", r.Status, r.Raw)
	}
	r := c.Do("POST", "/auth/login", map[string]any{"email": "ana@example.com", "password": pw, "mode": "token"})
	if r.Status != 200 {
		t.Fatalf("login: %d %s", r.Status, r.Raw)
	}
	c.Headers["Authorization"] = "Bearer " + r.Str("access_token")

	if r := c.Do("GET", "/billing/plans", nil); r.Status != 200 || !strings.Contains(string(r.Raw), `"pro"`) {
		t.Fatalf("plans: %d %s", r.Status, r.Raw)
	}
	// free: one project, no export.
	if r := c.Do("POST", "/projects", map[string]any{"name": "one"}); r.Status != 201 {
		t.Fatalf("first project: %d %s", r.Status, r.Raw)
	}
	if r := c.Do("POST", "/projects", map[string]any{"name": "two"}); r.Status != 403 || !strings.Contains(string(r.Raw), "PLAN_LIMIT_REACHED") {
		t.Fatalf("second project on free: %d %s", r.Status, r.Raw)
	}
	if r := c.Do("GET", "/export", nil); r.Status != 403 || !strings.Contains(string(r.Raw), "PLAN_UPGRADE_REQUIRED") {
		t.Fatalf("export on free: %d %s", r.Status, r.Raw)
	}
	// pro (trial).
	if r := c.Do("POST", "/billing/subscription", map[string]any{"plan": "pro"}); r.Status >= 300 {
		t.Fatalf("subscribe: %d %s", r.Status, r.Raw)
	}
	if r := c.Do("POST", "/projects", map[string]any{"name": "two"}); r.Status != 201 {
		t.Fatalf("second project on pro: %d %s", r.Status, r.Raw)
	}
	if r := c.Do("GET", "/export", nil); r.Status != 200 {
		t.Fatalf("export on pro: %d %s", r.Status, r.Raw)
	}
	// Without a session nothing is visible.
	if r := identitytest.NewClient(t, base).Do("GET", "/billing", nil); r.Status != 401 {
		t.Fatalf("anonymous summary: %d", r.Status)
	}

	// The trial ends and the first month closes: one invoice of R$ 49,00.
	clock.Advance(14*24*time.Hour + time.Minute)
	if _, err := b.RunRound(ctx); err != nil {
		t.Fatal(err)
	}
	clock.Advance(31 * 24 * time.Hour)
	if _, err := b.RunRound(ctx); err != nil {
		t.Fatal(err)
	}
	r = c.Do("GET", "/billing/invoices", nil)
	var list struct {
		Items []billing.Invoice `json:"invoices"`
	}
	if err := json.Unmarshal(r.Raw, &list); err != nil || len(list.Items) == 0 {
		t.Fatalf("invoices: %d %s", r.Status, r.Raw)
	}
	inv := list.Items[0]
	if inv.Total != 49_00 || inv.Status != billing.InvoiceOpen {
		t.Fatalf("invoice %+v", inv)
	}

	// The manual provider's notification, signed, pays it; a replay or a
	// forged one changes nothing.
	body := []byte(fmt.Sprintf(`{"id":"n1","invoice_id":%q,"paid":true,"amount":4900,"currency":"BRL","reference":"PIX-1"}`, inv.ID))
	post := func(sig string) int {
		req, _ := http.NewRequest("POST", base+"/billing/webhooks/manual", strings.NewReader(string(body)))
		req.Header.Set("X-Billing-Signature", sig)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	if s := post("t=1,v1=00"); s != 401 {
		t.Fatalf("forged notification: %d", s)
	}
	for range 2 {
		if s := post(prov.Sign(body)); s != 200 {
			t.Fatalf("notification: %d", s)
		}
	}
	acc, err := ik.ID.AccountByEmail(ctx, "ana@example.com")
	if err != nil {
		t.Fatal(err)
	}
	got, err := b.Invoice(ctx, acc.ID, inv.ID)
	if err != nil || got.Status != billing.InvoicePaid {
		t.Fatalf("after payment %+v %v", got, err)
	}
}
