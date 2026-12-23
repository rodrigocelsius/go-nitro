package webhooks_test

import (
	"slices"
	"strings"
	"testing"
	"time"

	nitro "github.com/rodrigocelsius/go-nitro/v3"
	"github.com/rodrigocelsius/go-nitro/modules/webhooks/v3"
	"github.com/rodrigocelsius/go-nitro/modules/webhooks/v3/webhookstest"
)

// grants is the stand-in for identity's roles in these tests.
var grants = map[string][]string{
	"viewer": {webhooks.PermRead},
	"admin":  {webhooks.PermRead, webhooks.PermManage},
	"other":  {},
}

// api serves the management API; requests say who they are with
// X-User / X-Tenant / X-Role (what identity's session gives in an app).
func api(t *testing.T, k *webhookstest.Kit) *webhookstest.Client {
	t.Helper()
	app := nitro.New(nitro.Config{DisableTelemetry: true})
	k.WH.Mount(app, "/webhooks",
		webhooks.TenantOf(func(c *nitro.Ctx) (string, error) { return c.Header("X-Tenant"), nil }),
		webhooks.AuthorizeWith(func(c *nitro.Ctx, perm string) error {
			if c.Header("X-User") == "" {
				return webhooks.ErrUnauthenticated
			}
			if !slices.Contains(grants[c.Header("X-Role")], perm) {
				return webhooks.ErrForbidden
			}
			return nil
		}))
	return webhookstest.NewClient(t, webhookstest.Serve(t, app))
}

func as(tenant, role string) []string {
	return []string{"X-User", "u-" + tenant + "-" + role, "X-Tenant", tenant, "X-Role", role}
}

func TestManagementAPI(t *testing.T) {
	k := kit(t, webhooks.Config{})
	rcv := webhookstest.NewReceiver(t)
	c := api(t, k)
	admin := as("t1", "admin")

	r := c.Do("GET", "/webhooks/event-types", nil, admin...)
	if r.Status != 200 || !strings.Contains(string(r.Raw), `"webhook.test"`) || !strings.Contains(string(r.Raw), `"invoice.paid"`) {
		t.Fatalf("event types: %d %s", r.Status, r.Raw)
	}
	r = c.Do("POST", "/webhooks/endpoints", map[string]any{"url": rcv.URL, "description": "ERP", "event_types": []string{"invoice.paid"}}, admin...)
	secret := r.Str("secret")
	if r.Status != 201 || !strings.HasPrefix(secret, "whsec_") || r.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("create: %d %s %v", r.Status, r.Raw, r.Header)
	}
	id := r.Body["endpoint"].(map[string]any)["id"].(string)
	if r := c.Do("POST", "/webhooks/endpoints", map[string]any{"url": "http://127.0.0.1:1/x", "event_types": []string{"nope.nope"}}, admin...); r.Code() != "UNKNOWN_EVENT_TYPE" {
		t.Fatalf("unknown type: %d %s", r.Status, r.Raw)
	}
	if r := c.Do("POST", "/webhooks/endpoints", map[string]any{"url": "ftp://example.com"}, admin...); r.Status != 422 {
		t.Fatalf("bad url: %d %s", r.Status, r.Raw)
	}

	// The secret never comes back on reads.
	for _, path := range []string{"/webhooks/endpoints", "/webhooks/endpoints/" + id} {
		r := c.Do("GET", path, nil, admin...)
		if r.Status != 200 || strings.Contains(string(r.Raw), secret[6:]) || strings.Contains(string(r.Raw), "secret") {
			t.Fatalf("GET %s: %d %s", path, r.Status, r.Raw)
		}
	}
	r = c.Do("PATCH", "/webhooks/endpoints/"+id, map[string]any{"description": "ERP v2"}, admin...)
	if r.Status != 200 || r.Body["endpoint"].(map[string]any)["description"] != "ERP v2" {
		t.Fatalf("patch: %d %s", r.Status, r.Raw)
	}

	// Test message reaches only this endpoint, even though it filters types.
	r = c.Do("POST", "/webhooks/endpoints/"+id+"/test", nil, admin...)
	if r.Status != 202 {
		t.Fatalf("test: %d %s", r.Status, r.Raw)
	}
	flush(t, k)
	if rcv.Count() != 1 || !strings.Contains(string(rcv.Requests()[0].Body), `"webhook.test"`) {
		t.Fatalf("receiver got %d", rcv.Count())
	}
	rcv.Verify(t, secret)

	// Paging: 5 messages, 2 per page.
	for range 5 {
		publish(t, k, "t1", "invoice.paid", map[string]int{"n": 1})
	}
	publish(t, k, "t2", "invoice.paid", nil)
	seen := map[string]bool{}
	cursor := ""
	for page := 0; ; page++ {
		r = c.Do("GET", "/webhooks/messages?event_type=invoice.paid&limit=2&cursor="+cursor, nil, admin...)
		if r.Status != 200 {
			t.Fatalf("messages: %d %s", r.Status, r.Raw)
		}
		for _, m := range r.Body["messages"].([]any) {
			seen[m.(map[string]any)["id"].(string)] = true
		}
		cursor = r.Str("next")
		if cursor == "" {
			break
		}
		if page > 5 {
			t.Fatal("cursor never ends")
		}
	}
	if len(seen) != 5 {
		t.Fatalf("paged %d messages, want 5", len(seen))
	}
	if r := c.Do("GET", "/webhooks/messages?cursor=bogus", nil, admin...); r.Status != 422 {
		t.Fatalf("bad cursor: %d", r.Status)
	}
	if r := c.Do("GET", "/webhooks/messages?since=yesterday", nil, admin...); r.Status != 422 {
		t.Fatalf("bad since: %d", r.Status)
	}
	if r := c.Do("GET", "/webhooks/messages?since="+k.Clock.Now().Add(time.Hour).Format(time.RFC3339), nil, admin...); len(r.Body["messages"].([]any)) != 0 {
		t.Fatalf("since in the future: %s", r.Raw)
	}

	flush(t, k)
	msgID := ""
	for id := range seen {
		msgID = id
		break
	}
	r = c.Do("GET", "/webhooks/messages/"+msgID, nil, admin...)
	if r.Status != 200 || !strings.Contains(string(r.Raw), `"status":"succeeded"`) {
		t.Fatalf("message: %d %s", r.Status, r.Raw)
	}
	r = c.Do("GET", "/webhooks/messages/"+msgID+"/attempts", nil, admin...)
	if r.Status != 200 || len(r.Body["attempts"].([]any)) != 1 {
		t.Fatalf("attempts: %d %s", r.Status, r.Raw)
	}
	before := rcv.Count()
	r = c.Do("POST", "/webhooks/messages/"+msgID+"/resend", map[string]any{"endpoint_id": id}, admin...)
	if r.Status != 202 || r.Body["requeued"] != float64(1) {
		t.Fatalf("resend: %d %s", r.Status, r.Raw)
	}
	flush(t, k)
	if rcv.Count() != before+1 {
		t.Fatal("resend not delivered")
	}

	// Rotation answers the new secret, once, not cached.
	r = c.Do("POST", "/webhooks/endpoints/"+id+"/rotate-secret", nil, admin...)
	if r.Status != 200 || !strings.HasPrefix(r.Str("secret"), "whsec_") || r.Str("secret") == secret || r.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("rotate: %d %s", r.Status, r.Raw)
	}

	// Disable, failures meanwhile, enable, recover.
	if r := c.Do("POST", "/webhooks/endpoints/"+id+"/disable", nil, admin...); r.Status != 200 || !strings.Contains(string(r.Raw), `"disabled"`) {
		t.Fatalf("disable: %d %s", r.Status, r.Raw)
	}
	if r := c.Do("POST", "/webhooks/endpoints/"+id+"/test", nil, admin...); r.Code() != "ENDPOINT_DISABLED" {
		t.Fatalf("test while disabled: %d %s", r.Status, r.Raw)
	}
	if r := c.Do("POST", "/webhooks/endpoints/"+id+"/enable", nil, admin...); r.Status != 200 || !strings.Contains(string(r.Raw), `"active"`) {
		t.Fatalf("enable: %d %s", r.Status, r.Raw)
	}
	if r := c.Do("POST", "/webhooks/endpoints/"+id+"/recover", map[string]any{}, admin...); r.Status != 422 {
		t.Fatalf("recover without since: %d %s", r.Status, r.Raw)
	}
	r = c.Do("POST", "/webhooks/endpoints/"+id+"/recover", map[string]any{"since": k.Clock.Now().Add(-time.Hour)}, admin...)
	if r.Status != 202 {
		t.Fatalf("recover: %d %s", r.Status, r.Raw)
	}
	if r := c.Do("DELETE", "/webhooks/endpoints/"+id, nil, admin...); r.Status != 204 {
		t.Fatalf("delete: %d %s", r.Status, r.Raw)
	}
	if r := c.Do("GET", "/webhooks/endpoints/"+id, nil, admin...); r.Status != 404 {
		t.Fatalf("after delete: %d", r.Status)
	}
	if r := c.Do("POST", "/webhooks/endpoints", "{", admin...); r.Status != 422 {
		t.Fatalf("malformed body: %d %s", r.Status, r.Raw)
	}
}

// TestManagementAPIMatrix checks every route for every caller: no
// authentication (401), a role without the permission (403), another
// tenant (404 on what belongs to t1), and the owner.
func TestManagementAPIMatrix(t *testing.T) {
	k := kit(t, webhooks.Config{})
	rcv := webhookstest.NewReceiver(t)
	c := api(t, k)
	ep := endpoint(t, k, "t1", rcv.URL)
	msg := publish(t, k, "t1", "invoice.paid", nil)
	flush(t, k)

	type route struct {
		method, path string
		body         any
		manage       bool
		owned        bool // names a t1 resource
	}
	e, m := "/webhooks/endpoints/"+ep.ID, "/webhooks/messages/"+msg.ID
	routes := []route{
		{"GET", "/webhooks/event-types", nil, false, false},
		{"GET", "/webhooks/endpoints", nil, false, false},
		{"POST", "/webhooks/endpoints", map[string]any{"url": rcv.URL}, true, false},
		{"GET", e, nil, false, true},
		{"PATCH", e, map[string]any{"description": "x"}, true, true},
		{"POST", e + "/rotate-secret", nil, true, true},
		{"POST", e + "/enable", nil, true, true},
		{"POST", e + "/test", nil, true, true},
		{"POST", e + "/recover", map[string]any{"since": "2020-01-01T00:00:00Z"}, true, true},
		{"GET", "/webhooks/messages", nil, false, false},
		{"GET", m, nil, false, true},
		{"GET", m + "/attempts", nil, false, true},
		{"POST", m + "/resend", nil, true, true},
		{"POST", e + "/disable", nil, true, true},
		{"DELETE", e, nil, true, true},
	}
	for _, rt := range routes {
		name := rt.method + " " + rt.path
		if r := c.Do(rt.method, rt.path, rt.body); r.Status != 401 {
			t.Errorf("%s anonymous: %d", name, r.Status)
		}
		if r := c.Do(rt.method, rt.path, rt.body, as("t1", "other")...); r.Status != 403 {
			t.Errorf("%s without permission: %d", name, r.Status)
		}
		if rt.manage {
			if r := c.Do(rt.method, rt.path, rt.body, as("t1", "viewer")...); r.Status != 403 {
				t.Errorf("%s viewer: %d", name, r.Status)
			}
		}
		if rt.owned {
			if r := c.Do(rt.method, rt.path, rt.body, as("t2", "admin")...); r.Status != 404 {
				t.Errorf("%s other tenant: %d %s", name, r.Status, r.Raw)
			}
		}
		role := "viewer"
		if rt.manage {
			role = "admin"
		}
		if r := c.Do(rt.method, rt.path, rt.body, as("t1", role)...); r.Status >= 300 {
			t.Errorf("%s owner: %d %s", name, r.Status, r.Raw)
		}
	}
	// Another tenant's listings are empty, not t1's.
	r := c.Do("GET", "/webhooks/messages", nil, as("t2", "admin")...)
	if len(r.Body["messages"].([]any)) != 0 {
		t.Fatalf("t2 sees t1's messages: %s", r.Raw)
	}
	// Resending to another tenant's endpoint is refused.
	ep2 := endpoint(t, k, "t2", rcv.URL)
	if r := c.Do("POST", m+"/resend", map[string]any{"endpoint_id": ep2.ID}, as("t1", "admin")...); r.Status != 404 {
		t.Fatalf("resend to t2's endpoint: %d %s", r.Status, r.Raw)
	}
}

func TestMountWithoutIdentity(t *testing.T) {
	k := kit(t, webhooks.Config{})
	app := nitro.New(nitro.Config{DisableTelemetry: true})
	k.WH.Mount(app, "/hooks",
		webhooks.TenantOf(func(c *nitro.Ctx) (string, error) {
			if v := c.Header("X-Account"); v != "" {
				return v, nil
			}
			return "", webhooks.ErrUnauthenticated
		}),
		webhooks.AuthorizeWith(func(c *nitro.Ctx, perm string) error {
			if perm == webhooks.PermManage && c.Header("X-Admin") != "yes" {
				return webhooks.ErrForbidden
			}
			return nil
		}))
	c := webhookstest.NewClient(t, webhookstest.Serve(t, app))
	if r := c.Do("GET", "/hooks/endpoints", nil); r.Status != 401 {
		t.Fatalf("no tenant: %d", r.Status)
	}
	if r := c.Do("POST", "/hooks/endpoints", map[string]any{"url": "http://127.0.0.1:9/x"}, "X-Account", "a1"); r.Status != 403 {
		t.Fatalf("not admin: %d", r.Status)
	}
	if r := c.Do("POST", "/hooks/endpoints", map[string]any{"url": "http://127.0.0.1:9/x"}, "X-Account", "a1", "X-Admin", "yes"); r.Status != 201 {
		t.Fatalf("admin: %d %s", r.Status, r.Raw)
	}
	if list, _ := k.WH.Endpoints(ctx, "a1"); len(list) != 1 {
		t.Fatal("endpoint not in a1")
	}
}

func TestMountRequiresAuth(t *testing.T) {
	k := kit(t, webhooks.Config{})
	defer func() {
		if recover() == nil {
			t.Fatal("Mount without TenantOf/AuthorizeWith served an unguarded API")
		}
	}()
	k.WH.Mount(nitro.New(nitro.Config{DisableTelemetry: true}), "/webhooks", webhooks.TenantOf(func(*nitro.Ctx) (string, error) { return "", nil }))
}
