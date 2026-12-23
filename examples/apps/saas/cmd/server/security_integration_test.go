package main

// Attacks across modules: T-02 (identity regressions through the app),
// T-16 (reset e-mail through notify), T-17 (billing events to webhooks),
// T-18 (secrets in responses) and T-24 (a disabled account loses its feed
// and stream).

import (
	"bufio"
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	billingsql "github.com/rodrigocelsius/go-nitro/modules/billing/sqlstore/v3"
	nitrobilling "github.com/rodrigocelsius/go-nitro/modules/billing/v3"
	"github.com/rodrigocelsius/go-nitro/modules/billing/v3/manual"
	nitrowh "github.com/rodrigocelsius/go-nitro/modules/webhooks/v3"
)

// dbContains reports whether any text column of the app's tables holds s.
func (e *env) dbContains(t *testing.T, s string) []string {
	t.Helper()
	db := billingsql.StdDB(e.db)
	q := "SELECT name FROM sqlite_master WHERE type = 'table'"
	if e.db.Pgx() != nil {
		q = "SELECT table_name FROM information_schema.tables WHERE table_schema = current_schema()"
	}
	tr, err := db.QueryContext(context.Background(), q)
	if err != nil {
		t.Fatal(err)
	}
	var tables []string
	for tr.Next() {
		var n string
		_ = tr.Scan(&n)
		tables = append(tables, n)
	}
	tr.Close()
	var hits []string
	for _, tbl := range tables {
		rows, err := db.QueryContext(context.Background(), "SELECT * FROM "+tbl)
		if err != nil {
			continue // a table this version does not have
		}
		cols, _ := rows.Columns()
		for rows.Next() {
			vals := make([]any, len(cols))
			ptrs := make([]any, len(cols))
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			if err := rows.Scan(ptrs...); err != nil {
				t.Fatal(err)
			}
			for i, v := range vals {
				var str string
				switch x := v.(type) {
				case string:
					str = x
				case []byte:
					str = string(x)
				}
				if strings.Contains(str, s) {
					hits = append(hits, tbl+"."+cols[i])
				}
			}
		}
		rows.Close()
	}
	return hits
}

// TestResetTokenThroughNotify (T-16, T-02): identity's reset link reaches
// the user through notify, works once, and is readable nowhere else: not in
// the delivery log, the feed, nor the database after delivery.
func TestResetTokenThroughNotify(t *testing.T) {
	eachEngine(t, func(t *testing.T, engine string) {
		e := newEnv(t, engine, envOpts{})
		ctx := context.Background()
		a := e.user("ana@example.com")
		a.newOrg("Acme")
		op := e.user("ops@example.com")
		acc, _ := e.s.id.AccountByEmail(ctx, op.email)
		if err := e.s.id.AssignRole(ctx, acc.ID, "admin", ""); err != nil {
			t.Fatal(err)
		}
		op.login()

		e.anon().send("POST", "/auth/password/forgot", map[string]any{"email": a.email}).must(t, "forgot")
		tok := ""
		deadline := time.Now().Add(10 * time.Second)
		for tok == "" && time.Now().Before(deadline) {
			e.flush()
			for _, m := range e.mails(a.email) {
				if strings.Contains(m.Text, "reset") || strings.Contains(m.Subject, "eset") {
					if mm := tokenRE.FindStringSubmatch(m.Text); mm != nil {
						tok = mm[2]
					}
				}
			}
			time.Sleep(20 * time.Millisecond)
		}
		if tok == "" {
			t.Fatal("no reset e-mail")
		}
		e.flush()
		for _, c := range []*client{a, op} {
			for _, path := range []string{"/notifications/deliveries", "/notifications", "/auth/me/activity", "/admin/accounts?email=" + a.email} {
				if r := c.send("GET", path, nil); strings.Contains(string(r.raw), tok) {
					t.Errorf("%s shows the reset token to %s", path, c.email)
				}
			}
		}
		if hits := e.dbContains(t, tok); len(hits) > 0 {
			t.Errorf("the reset token is readable at rest after delivery: %v", hits)
		}
		// It works once.
		if r := e.anon().send("POST", "/auth/password/reset", map[string]any{"token": tok, "password": pw + "!"}); r.status >= 300 {
			t.Fatalf("reset: %s", r)
		}
		if r := e.anon().send("POST", "/auth/password/reset", map[string]any{"token": tok, "password": pw + "?"}); r.status < 400 {
			t.Fatalf("reset token used twice: %s", r)
		}
		// The old access token was revoked with the sessions.
		if r := a.send("GET", "/auth/me", nil); r.status != 401 {
			t.Errorf("session survived the reset: %s", r)
		}
	})
}

// TestBillingEventsReachOnlyTheirOwner (T-17): a paid invoice of tenant A
// is published to A's endpoints only, and its payload names A only.
func TestBillingEventsReachOnlyTheirOwner(t *testing.T) {
	eachEngine(t, func(t *testing.T, engine string) {
		e := newEnv(t, engine, envOpts{})
		ctx := context.Background()
		a := e.user("ana@example.com")
		a.newOrg("Acme")
		b := e.user("bia@example.com")
		b.newOrg("Beta")
		a.send("POST", "/webhooks/endpoints", map[string]any{"url": "http://127.0.0.1:9/a"}).must(t, "endpoint A")
		b.send("POST", "/webhooks/endpoints", map[string]any{"url": "http://127.0.0.1:9/b"}).must(t, "endpoint B")
		invA := openInvoice(t, e, a.org, a.email)
		openInvoice(t, e, b.org, b.email)
		p := &manual.Provider{Secret: e.vars["BILLING_MANUAL_SECRET"]}
		body := []byte(`{"id":"pay-1","invoice_id":"` + invA.ID + `","paid":true,"amount":1000,"currency":"BRL","reference":"PIX"}`)
		if s := e.notifyPayment(p.Sign(body), body); s != 200 {
			t.Fatalf("payment → %d", s)
		}
		e.eventually(func() bool {
			return strings.Contains(string(a.send("GET", "/webhooks/messages", nil).raw), "invoice.paid")
		})

		ra := a.send("GET", "/webhooks/messages", nil).must(t, "A messages")
		rb := b.send("GET", "/webhooks/messages", nil).must(t, "B messages")
		if !strings.Contains(string(ra.raw), "invoice.paid") {
			t.Fatalf("A did not get invoice.paid: %s", ra)
		}
		if strings.Contains(string(rb.raw), "invoice.paid") || strings.Contains(string(rb.raw), invA.ID) {
			t.Errorf("B sees A's payment: %s", rb)
		}
		msgs, err := e.s.wh.Messages(ctx, a.org, nitrowh.MessageFilter{})
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range msgs.Messages {
			d, err := e.s.wh.Message(ctx, a.org, m.ID)
			if err != nil {
				t.Fatal(err)
			}
			raw := string(d.Payload)
			for _, foreign := range []string{b.org, b.email, "bia"} {
				if strings.Contains(raw, foreign) {
					t.Errorf("%s payload carries %q: %s", m.EventType, foreign, raw)
				}
			}
		}
		// The invoice e-mails went to each customer only.
		for _, m := range e.smtp.Messages() {
			if strings.Contains(string(m.Data), invA.Number) && m.To != a.email {
				t.Errorf("A's invoice e-mailed to %s", m.To)
			}
		}
	})
}

// TestSecretsStayHidden (T-18): endpoint secrets are shown once, API key
// secrets once, chat URLs masked, and nothing in the lists or errors.
func TestSecretsStayHidden(t *testing.T) {
	e := newEnv(t, "sqlite", envOpts{})
	a := e.user("ana@example.com")
	a.newOrg("Acme")
	r := a.send("POST", "/webhooks/endpoints", map[string]any{"url": "http://127.0.0.1:9/a"}).must(t, "endpoint")
	secret := r.str("secret")
	id, _ := r.obj("endpoint")["id"].(string)
	k := e.apiKey(a, "webhooks.read")
	chat := "https://hooks.slack.com/services/T0/B0/sup3rs3cr3tpath"
	a.send("POST", "/notifications/chat-targets", map[string]any{"kind": "slack", "url": chat}).must(t, "chat")
	if !strings.HasPrefix(secret, "whsec_") || !strings.HasPrefix(k.token, "nk_") {
		t.Fatalf("secrets %q %q", secret, k.token)
	}
	for _, path := range []string{"/webhooks/endpoints", "/webhooks/endpoints/" + id, "/webhooks/messages", "/notifications/chat-targets",
		"/auth/orgs/" + a.org + "/api-keys", "/auth/me", "/auth/me/activity", "/auth/sessions"} {
		raw := string(a.send("GET", path, nil).raw)
		for _, s := range []string{secret, strings.TrimPrefix(secret, "whsec_"), k.token, "sup3rs3cr3tpath", a.token, a.refresh,
			e.vars["WEBHOOKS_SECRET"], e.vars["NOTIFY_SECRET"], e.vars["IDENTITY_SECRET"], e.vars["BILLING_MANUAL_SECRET"]} {
			if s != "" && strings.Contains(raw, s) {
				t.Errorf("GET %s shows a secret (%.8s…)", path, s)
			}
		}
	}
	for _, hit := range e.dbContains(t, "sup3rs3cr3tpath") {
		t.Errorf("chat URL in clear at %s", hit)
	}
	for _, hit := range e.dbContains(t, strings.TrimPrefix(secret, "whsec_")) {
		t.Errorf("endpoint secret in clear at %s", hit)
	}
	for _, hit := range e.dbContains(t, k.token) {
		t.Errorf("API key in clear at %s", hit)
	}
}

// TestDisabledAccountLosesFeedAndStream (T-24): disabling an account ends
// its sessions, its feed and its open streams.
func TestDisabledAccountLosesFeedAndStream(t *testing.T) {
	eachEngine(t, func(t *testing.T, engine string) {
		e := newEnv(t, engine, envOpts{})
		ctx := context.Background()
		a := e.user("ana@example.com")
		a.newOrg("Acme")
		req, _ := http.NewRequest("GET", e.base+"/notifications/stream", nil)
		req.Header.Set("Authorization", "Bearer "+a.token)
		resp, err := http.DefaultClient.Do(req)
		if err != nil || resp.StatusCode != 200 {
			t.Fatalf("stream: %v %v", resp, err)
		}
		defer resp.Body.Close()
		closed := make(chan struct{})
		go func() {
			sc := bufio.NewScanner(resp.Body)
			for sc.Scan() {
			}
			close(closed)
		}()

		acc, _ := e.s.id.AccountByEmail(ctx, a.email)
		if err := e.s.id.DisableAccount(ctx, acc.ID); err != nil {
			t.Fatal(err)
		}
		for _, path := range []string{"/notifications", "/billing", "/webhooks/endpoints", "/auth/me"} {
			if r := a.send("GET", path, nil); r.status != 401 {
				t.Errorf("disabled account GET %s → %s", path, r)
			}
		}
		if r := a.send("POST", "/auth/refresh", map[string]any{"refresh_token": a.refresh}); r.status < 400 {
			t.Errorf("disabled account refreshed: %s", r)
		}
		select {
		case <-closed:
		case <-time.After(40 * time.Second):
			t.Error("the open stream outlived the account's deactivation by 40s")
		}
	})
}

// TestBillingAdminAcrossTenants: the owner of A, even with billing.manage,
// reaches no operator route and no other owner's data by guessing.
func TestBillingAdminAcrossTenants(t *testing.T) {
	e := newEnv(t, "sqlite", envOpts{})
	a := e.user("ana@example.com")
	a.newOrg("Acme")
	b := e.user("bia@example.com")
	b.newOrg("Beta")
	invB := openInvoice(t, e, b.org, b.email)
	for _, p := range []string{"/billing/invoices/" + invB.ID, "/billing/invoices/" + invB.ID + "?format=html"} {
		if r := a.send("GET", p, nil); r.status != 404 {
			t.Errorf("A GET %s → %s", p, r)
		}
	}
	if r := a.send("POST", "/billing/invoices/"+invB.ID+"/pay", nil); r.status != 404 {
		t.Errorf("A pays B's invoice → %s", r)
	}
	if st, _ := e.s.b.Invoice(context.Background(), b.org, invB.ID); st.Status != nitrobilling.InvoiceOpen {
		t.Errorf("B's invoice %s", st.Status)
	}
}
