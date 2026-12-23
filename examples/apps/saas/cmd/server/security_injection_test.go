package main

// T-10 (XSS), T-11 (CRLF), T-12 (mass assignment) and T-13 (malformed,
// deep and oversized JSON). Template escaping per channel is tested in
// notify (TestSecurityEscaping); here the app's data reaches the outputs.

import (
	"context"
	"strings"
	"testing"

	nitrobilling "github.com/rodrigocelsius/go-nitro/modules/billing/v3"
	nitronotify "github.com/rodrigocelsius/go-nitro/modules/notify/v3"
)

const xss = `<script>alert(1)</script><img src=x onerror=alert(2)>"'><svg/onload=alert(3)>`

// TestXSS (T-10): customer data and charge descriptions in the invoice HTML
// are escaped and the page cannot run scripts; the feed is JSON only.
func TestXSS(t *testing.T) {
	eachEngine(t, func(t *testing.T, engine string) {
		e := newEnv(t, engine, envOpts{})
		ctx := context.Background()
		a := e.user("ana@example.com")
		a.newOrg("Acme")
		a.send("PUT", "/billing/customer", map[string]any{"name": xss, "email": a.email, "tax_id": "<b>x</b>"}).must(t, "customer")
		if _, err := e.s.b.AddCharge(ctx, a.org, nitrobilling.ChargeInput{Description: xss, Amount: 10_00, Actor: "test"}); err != nil {
			t.Fatal(err)
		}
		inv, err := e.s.b.InvoiceNow(ctx, a.org)
		if err != nil {
			t.Fatal(err)
		}
		r := a.send("GET", "/billing/invoices/"+inv.ID+"?format=html", nil).must(t, "invoice html")
		page := string(r.raw)
		for _, bad := range []string{"<script", "<img", "<svg"} {
			if strings.Contains(page, bad) {
				t.Errorf("invoice HTML carries %q", bad)
			}
		}
		if !strings.Contains(page, "&lt;script&gt;") {
			t.Errorf("the charge description is missing from the invoice (escaped)")
		}
		csp := r.header.Get("Content-Security-Policy")
		if !strings.Contains(csp, "default-src 'none'") || strings.Contains(csp, "script-src") ||
			r.header.Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("invoice headers: %v", r.header)
		}

		acc, _ := e.s.id.AccountByEmail(ctx, a.email)
		if _, err := e.s.ntf.Send(ctx, "example.created", []nitronotify.Recipient{{ID: acc.ID, TenantID: a.org, Email: a.email}},
			map[string]any{"id": "ex_1", "name": xss}); err != nil {
			t.Fatal(err)
		}
		e.flush()
		f := a.send("GET", "/notifications", nil).must(t, "feed")
		if ct := f.header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") || f.header.Get("X-Content-Type-Options") != "nosniff" && strings.Contains(string(f.raw), "<script") {
			t.Errorf("feed served as %q", ct)
		}
		// The unsubscribe page escapes what the token carries.
		tok := e.s.ntf.UnsubscribeToken(a.org, acc.ID, xss)
		if p := e.anon().send("GET", "/notifications/unsubscribe?token="+tok, nil); strings.Contains(string(p.raw), "<script") {
			t.Errorf("unsubscribe page: %s", p.raw)
		}
	})
}

// TestCRLF (T-11): a customer's name or e-mail with CR/LF cannot add
// headers or recipients to the e-mails sent to it.
func TestCRLF(t *testing.T) {
	eachEngine(t, func(t *testing.T, engine string) {
		e := newEnv(t, engine, envOpts{})
		ctx := context.Background()
		a := e.user("ana@example.com")
		a.newOrg("Acme")
		for _, bad := range []string{"ana@example.com\r\nBcc: evil@example.net", "ana@example.com\nBcc: evil@example.net",
			"evil@example.net, ana@example.com", "ana@example.com%0d%0aBcc:evil@example.net", "<ana@example.com>\r\n"} {
			if r := a.send("PUT", "/billing/customer", map[string]any{"name": "Acme", "email": bad}); r.status != 422 {
				t.Errorf("customer e-mail %q → %s", bad, r)
			}
		}
		if r := a.send("POST", "/auth/register", map[string]any{"email": "x@example.com\r\nBcc: evil@example.net", "password": pw, "name": "x"}); r.status != 422 {
			t.Errorf("register with CRLF e-mail → %s", r)
		}
		name := "Acme\r\nBcc: evil@example.net\r\nX-Injected: 1"
		if r := a.send("PUT", "/billing/customer", map[string]any{"name": name, "email": a.email}); r.status != 422 {
			t.Errorf("customer name with CRLF → %s", r)
		}
		if r := a.send("PATCH", "/auth/me", map[string]any{"name": name}); r.status != 422 {
			t.Errorf("account name with CRLF → %s", r)
		}
		// A real invoice e-mail to the customer: one recipient, no extra headers.
		a.send("PUT", "/billing/customer", map[string]any{"name": `Acme "Ltd" <x@evil.example>`, "email": a.email}).must(t, "customer")
		if _, err := e.s.b.AddCharge(ctx, a.org, nitrobilling.ChargeInput{Description: "Setup", Amount: 10_00, Actor: "test"}); err != nil {
			t.Fatal(err)
		}
		inv, err := e.s.b.InvoiceNow(ctx, a.org)
		if err != nil {
			t.Fatal(err)
		}
		e.eventually(func() bool {
			for _, m := range e.smtp.Messages() {
				if strings.Contains(string(m.Data), inv.Number) {
					return true
				}
			}
			return false
		})
		var invoiceMails int
		for _, m := range e.smtp.Messages() {
			if m.To != a.email && m.To != "app@example.com" {
				t.Errorf("an e-mail went to %q", m.To)
			}
			head, _, _ := strings.Cut(string(m.Data), "\r\n\r\n")
			for _, l := range strings.Split(head, "\r\n") {
				if strings.HasPrefix(strings.ToLower(l), "bcc:") || strings.HasPrefix(strings.ToLower(l), "x-injected:") {
					t.Errorf("injected header %q", l)
				}
			}
			if strings.Contains(string(m.Data), inv.Number) {
				invoiceMails++
			}
		}
		if invoiceMails == 0 {
			t.Error("the invoice e-mail was not sent")
		}
	})
}

// TestMassAssignment (T-12): fields the server owns are ignored in
// management bodies.
func TestMassAssignment(t *testing.T) {
	eachEngine(t, func(t *testing.T, engine string) {
		e := newEnv(t, engine, envOpts{})
		ctx := context.Background()
		a := e.user("ana@example.com")
		a.newOrg("Acme")
		b := e.user("bia@example.com")
		b.newOrg("Beta")

		r := a.send("POST", "/webhooks/endpoints", map[string]any{"url": "http://127.0.0.1:9/h", "tenant_id": b.org, "TenantID": b.org,
			"id": "chosen", "status": "disabled", "secret": "whsec_mine", "created_at": "2000-01-01T00:00:00Z"}).must(t, "endpoint")
		ep := r.obj("endpoint")
		if ep["id"] == "chosen" || ep["status"] != "active" || r.str("secret") == "whsec_mine" || strings.HasPrefix(ep["created_at"].(string), "2000") {
			t.Errorf("endpoint took client fields: %s", r)
		}
		if l := b.send("GET", "/webhooks/endpoints", nil).must(t, "b endpoints"); strings.Contains(string(l.raw), `"id"`) {
			t.Errorf("endpoint created in another tenant: %s", l)
		}
		id, _ := ep["id"].(string)
		if p := a.send("PATCH", "/webhooks/endpoints/"+id, map[string]any{"tenant_id": b.org, "status": "disabled", "secret": "x"}); p.status < 300 {
			if got, _ := e.s.wh.Store().EndpointByID(ctx, id); got.TenantID != a.org || got.Status != "active" {
				t.Errorf("PATCH moved or disabled the endpoint: %+v", got)
			}
		}

		c := a.send("PUT", "/billing/customer", map[string]any{"name": "Acme", "email": a.email, "owner_id": b.org, "status": "active",
			"credit": 1_000_000, "balance": -1_000_000, "provider_id": "cus_x", "currency": "USD", "spend_limit": 0}).must(t, "customer")
		cu := c.obj("customer")
		if cu["owner_id"] == b.org || cu["currency"] == "USD" || cu["provider_id"] == "cus_x" {
			t.Errorf("customer took client fields: %s", c)
		}
		if s, _ := e.s.b.Summary(ctx, a.org); s.Credit != 0 {
			t.Errorf("credit from the body: %+v", s)
		}
		if _, err := e.s.b.Customer(ctx, b.org); err == nil {
			t.Error("a customer was created for the other tenant")
		}
		sub := a.send("POST", "/billing/subscription", map[string]any{"plan": "pro", "status": "active", "price": 0, "amount": 0,
			"trial_end": "2999-01-01T00:00:00Z", "owner_id": b.org, "discount": 100}).must(t, "subscribe")
		if strings.Contains(string(sub.raw), "2999") {
			t.Errorf("subscription took client fields: %s", sub)
		}
		st, _ := e.s.b.Subscription(ctx, a.org)
		if st == nil || st.Plan != "pro" || st.TrialEnd == nil || st.TrialEnd.Year() > 2100 {
			t.Errorf("subscription: %+v", st)
		}

		me := a.send("PATCH", "/auth/me", map[string]any{"name": "Ana", "email": "root@example.com", "roles": []string{"admin"},
			"email_verified": false, "status": "disabled", "mfa": true}).must(t, "me")
		acc, _ := e.s.id.AccountByEmail(ctx, a.email)
		if acc == nil || acc.Status != "active" || !acc.EmailVerified() || strings.Contains(string(me.raw), `"admin"`) {
			t.Errorf("PATCH /auth/me took client fields: %s / %+v", me, acc)
		}
		if roles, _ := e.s.id.RolesOf(ctx, acc.ID, ""); len(roles) != 0 {
			t.Errorf("global roles from the body: %v", roles)
		}
		o := a.send("POST", "/auth/orgs", map[string]any{"name": "Gamma", "id": b.org}).must(t, "org")
		if o.obj("org")["id"] == b.org {
			t.Error("org created with a chosen id")
		}
		ct := a.send("POST", "/notifications/chat-targets", map[string]any{"kind": "slack", "url": "https://hooks.slack.com/services/T/B/x",
			"tenant_id": b.org, "id": "chosen"}).must(t, "chat target")
		if ct.obj("chat_target")["id"] == "chosen" {
			t.Errorf("chat target took client fields: %s", ct)
		}
		if l := b.send("GET", "/notifications/chat-targets", nil).must(t, "b targets"); strings.Contains(string(l.raw), `"id"`) {
			t.Errorf("chat target created in another tenant: %s", l)
		}
	})
}

// TestMalformedBodies (T-13): every route that takes a body answers 4xx,
// never 5xx, to malformed, deep, huge or mistyped JSON, and the app stays
// up.
func TestMalformedBodies(t *testing.T) {
	e := newEnv(t, "sqlite", envOpts{})
	ta := seedTenantA(t, e)
	deep := strings.Repeat("[", 100_000) + strings.Repeat("]", 100_000)
	deepObj := strings.Repeat(`{"a":`, 50_000) + "1" + strings.Repeat("}", 50_000)
	bodies := map[string]string{
		"truncated": `{"url":`, "array": `[]`, "string": `"x"`, "number": `1e999`, "null": `null`,
		"deep array": deep, "deep object": deepObj, "types": `{"url":1,"email":[],"amount":"x","name":{},"plan":true,"permissions":"*"}`,
		"invalid utf8": "{\"name\":\"\xff\xfe\"}", "nul": "{\"name\":\"a\x00b\"}", "dup keys": `{"name":"a","name":"b"}`,
		"huge string": `{"name":"` + strings.Repeat("a", 1<<20) + `"}`,
		"huge":        `{"pad":"` + strings.Repeat("a", 6<<20) + `"}`,
	}
	skip := map[string]bool{ // act without reading the body: they log the caller out
		"POST /auth/logout": true, "POST /auth/logout-all": true,
	}
	for _, r := range e.s.app.Routes() {
		key := r.Method + " " + r.Path
		if (r.Method != "POST" && r.Method != "PUT" && r.Method != "PATCH") || skip[key] {
			continue
		}
		c := ta.owner
		if strings.HasPrefix(r.Path, "/admin/") || routePolicy[key] == public {
			c = e.anon()
		}
		path := ta.path(r.Path)
		for name, body := range bodies {
			got, err := c.try(r.Method, path, body)
			if err != nil {
				if name != "huge" {
					t.Errorf("%s with %s body: %v", key, name, err)
				}
				continue // the server closed the connection on a body over its limit
			}
			if got.status >= 500 {
				t.Errorf("%s with %s body → %d %.200s", key, name, got.status, got.raw)
			}
		}
	}
	if r := e.anon().send("GET", "/health", nil); r.status != 200 {
		t.Fatalf("health after the corpus: %s", r)
	}
}
