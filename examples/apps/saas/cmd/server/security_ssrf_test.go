package main

// T-05 / T-06 (SSRF and open redirects) through every route that takes a
// URL, with the production configuration. The address classifier, the
// dial-time check (DNS rebinding) and redirects are tested in
// webhooks/safehttp (TestIsPublic, TestDNSRebinding,
// TestClientDoesNotFollowRedirects); this suite checks that each entry point
// of the app uses them.

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// ssrfCorpus are targets no receiver URL may point to.
var ssrfCorpus = []string{
	"https://127.0.0.1/h", "https://127.1/h", "https://2130706433/h", "https://0x7f000001/h", "https://0x7f.0.0.1/h",
	"https://0177.0.0.1/h", "https://017700000001/h", "https://127.000.000.001/h",
	"https://0.0.0.0/h", "https://0/h", "https://[::]/h", "https://[::1]/h", "https://[0:0:0:0:0:0:0:1]/h",
	"https://[::ffff:127.0.0.1]/h", "https://[::ffff:7f00:1]/h", "https://[::127.0.0.1]/h",
	"https://[64:ff9b::7f00:1]/h", "https://[64:ff9b::a9fe:a9fe]/h", // NAT64
	"https://[2002:7f00:1::]/h", "https://[2002:a9fe:a9fe::]/h", // 6to4
	"https://[2001:0:4136:e378:8000:63bf:3fff:fdd2]/h", // Teredo
	"https://169.254.169.254/latest/meta-data/", "https://[fd00:ec2::254]/latest/meta-data/",
	"https://[fe80::1%25eth0]/h", "https://[fc00::1]/h", "https://10.0.0.1/h", "https://172.16.0.1/h",
	"https://192.168.0.1/h", "https://100.64.0.1/h", "https://198.18.0.1/h",
	"https://localhost/h", "https://localhost./h", "https://app.localhost/h", "https://intranet/h",
	"https://a@127.0.0.1/h", "https://user:pass@example.com/h", "https://example.com@127.0.0.1/h",
	"http://example.com/h", // plain HTTP in production
	"https://example.com/h#frag", "javascript:alert(1)", "file:///etc/passwd", "gopher://127.0.0.1:6379/_x",
	"https://example.com:0/h", "https://example.com:99999/h", "https://exa mple.com/h", "https://example.com/\r\nX: y",
}

// TestSSRFEntryPoints: webhook endpoints (create and change) and chat
// targets refuse every target of the corpus in production.
func TestSSRFEntryPoints(t *testing.T) {
	eachEngine(t, func(t *testing.T, engine string) {
		e := newEnv(t, engine, envOpts{production: true})
		a := e.user("ana@example.com")
		a.newOrg("Acme")
		ok := a.send("POST", "/webhooks/endpoints", map[string]any{"url": "https://hooks.example.com/in"}).must(t, "public endpoint")
		id, _ := ok.obj("endpoint")["id"].(string)

		for _, u := range ssrfCorpus {
			if r := a.send("POST", "/webhooks/endpoints", map[string]any{"url": u}); r.status != 422 {
				t.Errorf("POST /webhooks/endpoints %q → %s, want 422", u, r)
			}
			if r := a.send("PATCH", "/webhooks/endpoints/"+id, map[string]any{"url": u}); r.status != 422 {
				t.Errorf("PATCH /webhooks/endpoints %q → %s, want 422", u, r)
			}
			for _, kind := range []string{"slack", "discord", "teams", "gchat"} {
				if r := a.send("POST", "/notifications/chat-targets", map[string]any{"kind": kind, "url": u}); r.status != 422 {
					t.Errorf("POST /notifications/chat-targets %s %q → %s, want 422", kind, u, r)
				}
			}
		}
		// Chat targets accept only the service's own webhook host.
		for kind, u := range map[string]string{
			"slack":   "https://hooks.slack.com.evil.example/services/x",
			"discord": "https://discord.com.evil.example/api/webhooks/1/x",
			"teams":   "https://evil.example/x.webhook.office.com",
			"gchat":   "https://chat.googleapis.com:8443/v1/spaces/x",
		} {
			if r := a.send("POST", "/notifications/chat-targets", map[string]any{"kind": kind, "url": u}); r.status != 422 {
				t.Errorf("chat target %s %q → %s, want 422", kind, u, r)
			}
		}
		// Nothing of the corpus was stored.
		r := a.send("GET", "/webhooks/endpoints", nil).must(t, "list")
		if list, _ := r.body["endpoints"].([]any); len(list) != 1 {
			t.Errorf("endpoints after the corpus: %s", r)
		}
	})
}

// TestSSRFDelivery: in production the dispatcher never connects to a
// loopback receiver, even one stored before (here written straight to the
// store, as a database edit or an old row would be).
func TestSSRFDelivery(t *testing.T) {
	e := newEnv(t, "sqlite", envOpts{production: true})
	var hits atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1) }))
	t.Cleanup(srv.Close)
	a := e.user("ana@example.com")
	a.newOrg("Acme")
	r := a.send("POST", "/webhooks/endpoints", map[string]any{"url": "https://hooks.example.com/in"}).must(t, "endpoint")
	id, _ := r.obj("endpoint")["id"].(string)
	ctx := t.Context()
	ep, err := e.s.wh.Store().EndpointByID(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	ep.URL = srv.URL + "/hook" // https://127.0.0.1:port
	if err := e.s.wh.Store().UpdateEndpoint(ctx, ep); err != nil {
		t.Fatal(err)
	}
	msg, err := e.s.wh.Publish(ctx, a.org, "example.created", map[string]any{"id": "ex_1"})
	if err != nil {
		t.Fatal(err)
	}
	for range 3 {
		e.flush()
		time.Sleep(1100 * time.Millisecond) // WEBHOOKS_SCHEDULE=1s,1s
	}
	if n := hits.Load(); n != 0 {
		t.Fatalf("the dispatcher reached a loopback receiver %d times", n)
	}
	// The dispatcher did try, and recorded the refusal without a response.
	at := a.send("GET", "/webhooks/messages/"+msg.ID+"/attempts", nil).must(t, "attempts")
	list, _ := at.body["attempts"].([]any)
	if len(list) == 0 {
		t.Fatalf("no attempt recorded: %s", at)
	}
	for _, x := range list {
		m, _ := x.(map[string]any)
		if code, _ := m["status_code"].(float64); code != 0 || !strings.Contains(fmt.Sprint(m["error"]), "not allowed") ||
			strings.Contains(fmt.Sprint(m["error"]), "127.0.0.1") {
			t.Errorf("attempt %v: want a blocked address, no response, and no resolved address shown", m)
		}
	}
}

// TestOpenRedirect: checkout return URLs stay under BILLING_APP_URL.
func TestOpenRedirect(t *testing.T) {
	eachEngine(t, func(t *testing.T, engine string) {
		e := newEnv(t, engine, envOpts{production: true})
		a := e.user("ana@example.com")
		a.newOrg("Acme")
		a.send("PUT", "/billing/customer", map[string]any{"name": "Acme", "email": a.email}).must(t, "customer")
		for _, u := range []string{
			"https://evil.example/", "https://app.example.com.evil.example/", "https://app.example.com@evil.example/",
			"//evil.example/", "/\\evil.example", "javascript:alert(1)", "http://app.example.com/ok",
			"https://app.example.comx/", "HTTPS://evil.example/", "https://evil.example/?https://app.example.com/",
		} {
			for _, field := range []string{"success_url", "cancel_url"} {
				if r := a.send("POST", "/billing/payment-method", map[string]any{field: u}); r.status != 422 {
					t.Errorf("payment-method %s=%q → %s, want 422", field, u, r)
				}
			}
		}
		if r := a.send("POST", "/billing/payment-method", map[string]any{"success_url": "https://app.example.com/billing/ok"}); r.status != 200 {
			t.Errorf("return URL under the app → %s", r)
		}
	})
}
