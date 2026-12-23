package main

// T-01 (authorization matrix) and T-03 (sudo) of the threat model
// (docs/security/threat-model-modules.md).

import (
	"context"
	"strings"
	"testing"
	"time"

	nitrobilling "github.com/rodrigocelsius/go-nitro/modules/billing/v3"
	nitronotify "github.com/rodrigocelsius/go-nitro/modules/notify/v3"
)

// Route policies. Every route the app mounts must be listed: a new route
// fails TestAuthorizationMatrix until its policy is written down here.
const (
	public  = "public"   // anyone
	self    = "self"     // any signed-in account, acting on itself
	org     = "org"      // identity's organization routes (/auth/orgs/:org/…) needing orgs/members/api_keys.manage
	orgRead = "org.read" // an organization's own data, readable by its members
	// orgOwner: only a former owner of a deleted organization finds it;
	// everyone else gets 404.
	orgOwner = "org.owner"
)

var routePolicy = map[string]string{
	"GET /health": public, "GET /ready": public, "GET /live": public,
	"GET /.well-known/jwks.json": public,

	"POST /auth/register": public, "POST /auth/verify-email": public, "POST /auth/verify-email/resend": public,
	"POST /auth/login": public, "POST /auth/login/mfa": public, "POST /auth/refresh": public,
	"POST /auth/password/forgot": public, "POST /auth/password/reset": public, "POST /auth/email/confirm": public,
	"POST /auth/invitations/info": public, "POST /auth/invitations/register": public,

	"POST /auth/logout": self, "POST /auth/logout-all": self, "GET /auth/me": self, "PATCH /auth/me": self,
	"DELETE /auth/me": self, "POST /auth/password/change": self, "POST /auth/email/change": self,
	"POST /auth/confirm-password": self, "GET /auth/me/activity": self, "GET /auth/me/export": self, "POST /auth/tenant": self,
	"GET /auth/mfa": self, "POST /auth/mfa/totp": self, "POST /auth/mfa/totp/confirm": self,
	"DELETE /auth/mfa/totp": self, "POST /auth/mfa/recovery-codes": self, "GET /auth/sessions": self,
	"DELETE /auth/sessions/:id": self, "POST /auth/orgs": self, "GET /auth/orgs": self, "GET /auth/orgs/deleted": self,
	"POST /auth/invitations/accept": self,

	"GET /auth/orgs/:org": orgRead, "PATCH /auth/orgs/:org": org, "GET /auth/orgs/:org/members": orgRead,
	"DELETE /auth/orgs/:org": org, "POST /auth/orgs/:org/restore": orgOwner,
	"DELETE /auth/orgs/:org/members/:account": org, "POST /auth/orgs/:org/members/:account/roles": org,
	"DELETE /auth/orgs/:org/members/:account/roles/:role": org, "GET /auth/orgs/:org/invitations": org,
	"POST /auth/orgs/:org/invitations": org, "DELETE /auth/orgs/:org/invitations/:id": org,
	"GET /auth/orgs/:org/api-keys": org, "POST /auth/orgs/:org/api-keys": org, "DELETE /auth/orgs/:org/api-keys/:id": org,

	"GET /admin/accounts": "users.manage", "GET /admin/accounts/:id": "users.manage",
	"POST /admin/accounts/:id/roles": "users.manage", "DELETE /admin/accounts/:id/roles/:role": "users.manage",
	"POST /admin/accounts/:id/disable": "users.manage", "POST /admin/accounts/:id/enable": "users.manage",

	"GET /notifications/unsubscribe": public, "POST /notifications/unsubscribe": public,
	"GET /notifications": self, "GET /notifications/unread-count": self, "POST /notifications/read-all": self,
	"GET /notifications/stream": self, "GET /notifications/preferences": self, "PUT /notifications/preferences": self,
	"GET /notifications/devices": self, "GET /notifications/devices/config": self, "POST /notifications/devices": self,
	"DELETE /notifications/devices/:id": self, "POST /notifications/:id/read": self, "DELETE /notifications/:id": self,
	"GET /notifications/chat-targets": "notifications.manage", "POST /notifications/chat-targets": "notifications.manage",
	"DELETE /notifications/chat-targets/:id": "notifications.manage", "GET /notifications/deliveries": "notifications.manage",
	"POST /notifications/deliveries/:id/resend": "notifications.manage",

	"GET /webhooks/event-types": "webhooks.read", "GET /webhooks/endpoints": "webhooks.read",
	"GET /webhooks/endpoints/:id": "webhooks.read", "GET /webhooks/messages": "webhooks.read",
	"GET /webhooks/messages/:id": "webhooks.read", "GET /webhooks/messages/:id/attempts": "webhooks.read",
	"POST /webhooks/endpoints": "webhooks.manage", "PATCH /webhooks/endpoints/:id": "webhooks.manage",
	"DELETE /webhooks/endpoints/:id": "webhooks.manage", "POST /webhooks/endpoints/:id/rotate-secret": "webhooks.manage",
	"POST /webhooks/endpoints/:id/enable": "webhooks.manage", "POST /webhooks/endpoints/:id/disable": "webhooks.manage",
	"POST /webhooks/endpoints/:id/test": "webhooks.manage", "POST /webhooks/endpoints/:id/recover": "webhooks.manage",
	"POST /webhooks/messages/:id/resend": "webhooks.manage",

	"GET /billing/plans": public, "POST /billing/webhooks/:provider": public,
	"GET /billing": "billing.read", "GET /billing/invoices": "billing.read", "GET /billing/invoices/:id": "billing.read",
	"GET /billing/usage":    "billing.read",
	"PUT /billing/customer": "billing.manage", "POST /billing/subscription": "billing.manage",
	"POST /billing/subscription/cancel": "billing.manage", "POST /billing/subscription/resume": "billing.manage",
	"POST /billing/coupon": "billing.manage", "POST /billing/payment-method": "billing.manage",
	"POST /billing/invoices/:id/pay": "billing.manage",
	"GET /admin/billing/customers":   "billing.admin", "GET /admin/billing/customers/:owner": "billing.admin",
	"PUT /admin/billing/customers/:owner/spend-limit": "billing.admin", "POST /admin/billing/customers/:owner/credits": "billing.admin",
	"PUT /admin/billing/customers/:owner/status":   "billing.admin",
	"POST /admin/billing/customers/:owner/charges": "billing.admin", "POST /admin/billing/customers/:owner/invoice-now": "billing.admin",
	"GET /admin/billing/invoices": "billing.admin", "GET /admin/billing/invoices/:id": "billing.admin",
	"POST /admin/billing/invoices/:id/mark-paid": "billing.admin", "POST /admin/billing/invoices/:id/void": "billing.admin",
	"POST /admin/billing/invoices/:id/refund": "billing.admin", "GET /admin/billing/coupons": "billing.admin",
	"POST /admin/billing/coupons": "billing.admin", "POST /admin/billing/round": "billing.admin",
}

// routeBody is a valid body for routes that validate it before looking the
// resource up, so the matrix sees the authorization answer.
var routeBody = map[string]any{
	"POST /webhooks/endpoints/:id/recover": map[string]any{"since": time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)},
}

// memberPerms are the permissions of the "member" role (internal/auth/roles.go).
var memberPerms = map[string]bool{orgRead: true, "reports.read": true, "billing.read": true, "webhooks.read": true}

// tenantA is organization A with one of each resource, so the matrix can
// ask for real ids of A as someone else.
type tenantA struct {
	owner, member, key *client
	ids                map[string]string // route parameter → id of A's resource, per route prefix
}

func seedTenantA(t *testing.T, e *env) *tenantA {
	t.Helper()
	ctx := context.Background()
	a := e.user("ana@example.com")
	a.newOrg("Acme")
	m := e.invite(a, "max@example.com", "member")
	k := e.apiKey(a, "reports.read")
	acc, err := e.s.id.AccountByEmail(ctx, a.email)
	if err != nil {
		t.Fatal(err)
	}

	ep := a.send("POST", "/webhooks/endpoints", map[string]any{"url": "http://127.0.0.1:9/hook"}).must(t, "endpoint")
	msg, err := e.s.wh.Publish(ctx, a.org, "example.created", map[string]any{"id": "ex_1"})
	if err != nil {
		t.Fatal(err)
	}
	ct := a.send("POST", "/notifications/chat-targets", map[string]any{"kind": "slack", "url": "https://hooks.slack.com/services/T0/B0/abc"}).must(t, "chat target")
	ns, err := e.s.ntf.Send(ctx, "example.created", []nitronotify.Recipient{{ID: acc.ID, TenantID: a.org, Email: a.email}}, map[string]any{"id": "ex_1", "name": "First"})
	if err != nil || len(ns) == 0 {
		t.Fatalf("send: %v", err)
	}
	e.flush()
	dl, err := e.s.ntf.Deliveries(ctx, nitronotify.DeliveryQuery{TenantID: a.org}, "")
	if err != nil || len(dl.Deliveries) == 0 {
		t.Fatalf("deliveries: %v %v", dl, err)
	}
	if _, err := e.s.b.EnsureCustomer(ctx, a.org, nitrobilling.CustomerInput{Name: "Acme", Email: a.email}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.b.AddCharge(ctx, a.org, nitrobilling.ChargeInput{Description: "setup", Amount: 10_00, Actor: "test"}); err != nil {
		t.Fatal(err)
	}
	inv, err := e.s.b.InvoiceNow(ctx, a.org)
	if err != nil {
		t.Fatal(err)
	}
	a.sudo()
	invite := a.send("POST", "/auth/orgs/"+a.org+"/invitations", map[string]any{"email": "zed@example.com", "role": "member"}).must(t, "invite")
	keys := a.send("GET", "/auth/orgs/"+a.org+"/api-keys", nil).must(t, "keys")
	keyID := ""
	if list, _ := keys.body["api_keys"].([]any); len(list) > 0 {
		keyID, _ = list[0].(map[string]any)["id"].(string)
	}
	str := func(m map[string]any) string { s, _ := m["id"].(string); return s }
	return &tenantA{owner: a, member: m, key: k, ids: map[string]string{
		"/webhooks/endpoints/":         str(ep.obj("endpoint")),
		"/webhooks/messages/":          msg.ID,
		"/notifications/chat-targets/": str(ct.obj("chat_target")),
		"/notifications/deliveries/":   dl.Deliveries[0].ID,
		"/notifications/":              ns[0].ID,
		"/billing/invoices/":           inv.ID,
		"/admin/billing/invoices/":     inv.ID,
		"/auth/orgs/:org/invitations/": str(invite.obj("invitation")),
		"/auth/orgs/:org/api-keys/":    keyID,
		":account":                     acc.ID, // the owner: a member may only remove itself
		"/admin/accounts/":             acc.ID,
		":org":                         a.org,
		":owner":                       a.org,
		":role":                        "member",
		":provider":                    "manual",
	}}
}

// path fills the route's parameters with A's ids: by the route up to the
// parameter ("/webhooks/endpoints/"), else by the parameter's name.
func (ta *tenantA) path(route string) string {
	tpl := strings.Split(route, "/")
	out := append([]string(nil), tpl...)
	for i, p := range tpl {
		if !strings.HasPrefix(p, ":") {
			continue
		}
		id, ok := ta.ids[strings.Join(tpl[:i], "/")+"/"]
		if !ok {
			id = ta.ids[p]
		}
		if id == "" {
			id = "01a25f84-74c9-7b52-a4b2-1ac9f8805075"
		}
		out[i] = id
	}
	return strings.Join(out, "/")
}

// TestAuthorizationMatrix (T-01): every route × anonymous / API key without
// permissions / member / owner of another tenant / owner. A's ids asked by
// another tenant are always 404; missing permissions are 403; no session
// is 401.
func TestAuthorizationMatrix(t *testing.T) {
	eachEngine(t, func(t *testing.T, engine string) {
		e := newEnv(t, engine, envOpts{})
		ta := seedTenantA(t, e)
		b := e.user("bia@example.com")
		b.newOrg("Beta")
		anon := e.anon()

		routes := e.s.app.Routes()
		seen := map[string]bool{}
		for _, r := range routes {
			key := r.Method + " " + r.Path
			if r.Method == "HEAD" || r.Method == "OPTIONS" || seen[key] {
				continue
			}
			seen[key] = true
			pol, ok := routePolicy[key]
			if !ok {
				t.Errorf("%s: no policy in routePolicy (new route?)", key)
				continue
			}
			if r.Path == "/notifications/stream" {
				continue // long-lived: TestDisabledAccountLosesFeedAndStream
			}
			path := ta.path(r.Path)
			body := routeBody[key]
			hasID := strings.Contains(r.Path, ":") && !strings.Contains(r.Path, ":provider")

			// Anonymous: 401 unless public.
			if pol != public {
				if got := anon.send(r.Method, path, body); got.status != 401 {
					t.Errorf("anonymous %s → %s, want 401", key, got)
				}
			}
			if pol == public || pol == self {
				continue
			}
			// An API key holding only reports.read: never through.
			if got := ta.key.send(r.Method, path, body); got.status != 403 {
				t.Errorf("API key (reports.read) %s → %s, want 403", key, got)
			}
			// The owner of another tenant asking for A's ids: 404 (403 for
			// operator routes it has no permission for).
			got := b.send(r.Method, path, body)
			switch {
			case strings.HasPrefix(r.Path, "/admin/"):
				if got.status != 403 {
					t.Errorf("other tenant %s → %s, want 403", key, got)
				}
			case pol == org || pol == orgRead || pol == orgOwner || hasID:
				if got.status != 404 {
					t.Errorf("other tenant %s → %s, want 404", key, got)
				}
			default:
				if got.status == 401 || got.status == 403 {
					t.Errorf("other tenant (owner of its own) %s → %s", key, got)
				}
			}
			// The member: 403 without the permission; through with it.
			got = ta.member.send(r.Method, path, body)
			switch {
			case pol == orgOwner:
				if got.status != 404 {
					t.Errorf("member %s → %s, want 404", key, got)
				}
			case pol == org || !memberPerms[pol]:
				if got.status != 403 {
					t.Errorf("member %s → %s, want 403", key, got)
				}
			case got.status == 401 || got.status == 403:
				t.Errorf("member (has %s) %s → %s", pol, key, got)
			}
			// The owner reads everything of A (GET only: the matrix leaves A as is).
			if r.Method == "GET" && !strings.HasPrefix(r.Path, "/admin/") {
				if got := ta.owner.send(r.Method, path, nil); got.status >= 300 {
					t.Errorf("owner %s → %s", key, got)
				}
			}
		}
		for key := range routePolicy {
			if !seen[key] {
				t.Errorf("routePolicy lists %s, which the app does not mount", key)
			}
		}
	})
}

// TestSudo (T-03): billing's money actions and identity's sensitive routes
// need a recent password confirmation; an API key never has one.
func TestSudo(t *testing.T) {
	eachEngine(t, func(t *testing.T, engine string) {
		e := newEnv(t, engine, envOpts{vars: map[string]string{"IDENTITY_SUDO_TTL": "1s"}})
		ctx := context.Background()
		a := e.user("ana@example.com")
		a.newOrg("Acme")
		op := e.user("ops@example.com")
		acc, _ := e.s.id.AccountByEmail(ctx, op.email)
		if err := e.s.id.AssignRole(ctx, acc.ID, "admin", ""); err != nil {
			t.Fatal(err)
		}
		op.login()
		if _, err := e.s.b.EnsureCustomer(ctx, a.org, nitrobilling.CustomerInput{Name: "Acme", Email: a.email}); err != nil {
			t.Fatal(err)
		}
		time.Sleep(1100 * time.Millisecond) // the login's sudo window ends

		money := []struct {
			method, path string
			body         map[string]any
		}{
			{"POST", "/admin/billing/customers/" + a.org + "/credits", map[string]any{"amount": 500, "reason": "x"}},
			{"POST", "/admin/billing/customers/" + a.org + "/charges", map[string]any{"amount": 500, "description": "x"}},
			{"POST", "/admin/billing/coupons", map[string]any{"code": "FREE", "percent_off": 100}},
			{"POST", "/admin/billing/invoices/inv_x/mark-paid", map[string]any{"reference": "x"}},
			{"POST", "/admin/billing/invoices/inv_x/refund", map[string]any{"amount": 1}},
			{"POST", "/admin/billing/invoices/inv_x/void", map[string]any{}},
			{"POST", "/admin/accounts/" + acc.ID + "/roles", map[string]any{"role": "admin"}},
			{"POST", "/auth/orgs/" + a.org + "/api-keys", map[string]any{"name": "k", "permissions": []string{"reports.read"}}},
			{"POST", "/auth/orgs/" + a.org + "/invitations", map[string]any{"email": "zed@example.com", "role": "member"}},
		}
		for _, r := range money {
			c := op
			if strings.HasPrefix(r.path, "/auth/orgs/") {
				c = a
			}
			if got := c.send(r.method, r.path, r.body); got.status != 403 || got.code() != "REAUTH_REQUIRED" {
				t.Errorf("stale session %s %s → %s, want 403 REAUTH_REQUIRED", r.method, r.path, got)
			}
		}
		// After confirming the password the same action goes through.
		op.sudo()
		if got := op.send("POST", "/admin/billing/customers/"+a.org+"/credits", map[string]any{"amount": 500, "reason": "goodwill"}); got.status >= 300 {
			t.Errorf("credit after sudo: %s", got)
		}
		// An API key, even holding billing.admin, cannot do money actions.
		op.newOrg("Ops")
		k := e.apiKey(op, "billing.admin")
		if got := k.send("GET", "/admin/billing/customers", nil); got.status != 200 {
			t.Fatalf("API key with billing.admin reading: %s", got)
		}
		if got := k.send("POST", "/admin/billing/customers/"+a.org+"/credits", map[string]any{"amount": 500, "reason": "x"}); got.status != 403 {
			t.Errorf("API key money action → %s, want 403", got)
		}
	})
}
