package identity_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/rodrigocelsius/go-nitro/modules/identity/v3"
	"github.com/rodrigocelsius/go-nitro/modules/identity/v3/authz"
	"github.com/rodrigocelsius/go-nitro/modules/identity/v3/identitytest"
	nitrouuid "github.com/rodrigocelsius/go-nitro/core/v3/uuid"
	nitro "github.com/rodrigocelsius/go-nitro/v3"
)

var azPerms = authz.Define(
	authz.Resource("products", "read", "create", "update", "delete", "publish"),
	authz.Resource("users", "manage"),
	authz.Resource("reports", "export"),
)

var azRoles = authz.Roles{
	"admin":   {"*"},
	"manager": {"products.*", "users.manage"},
	"seller":  {"products.read", "products.create"},
	"viewer":  {"products.read"},
}

func okHandler(c *nitro.Ctx) error { return c.OK(nitro.Map{"ok": true}) }

func newAuthzServer(t *testing.T, hooks identity.Hooks, opts ...authz.Option) *server {
	t.Helper()
	az := authz.MustNew(azPerms, azRoles, append([]authz.Option{authz.BypassRoles("super_admin")}, opts...)...)
	k := identitytest.New(t, identity.Config{Development: true, SkipEmailVerification: true, Audit: true},
		identity.WithAuthorizer(az), identity.WithHooks(hooks))
	app := nitro.New(nitro.Config{DisableTelemetry: true})
	k.ID.Mount(app, "/auth")
	k.ID.MountAdmin(app, "/admin", "users.manage")
	api := app.Group("/api", k.ID.Middleware())
	api.Get("/products", okHandler, authz.Can("products.read"))
	api.Post("/products/:id/publish", okHandler, authz.Can("products.publish"))
	api.Get("/reports", okHandler, authz.Can("reports.export"))
	return &server{k: k, app: app, url: identitytest.Serve(t, app)}
}

// account registers addr (verification skipped) and returns its id.
func (s *server) account(t *testing.T, addr string, roles ...[2]string) string {
	t.Helper()
	if err := s.k.ID.Register(context.Background(), identity.RegisterInput{Email: addr, Password: pw}, identity.Meta{}); err != nil {
		t.Fatal(err)
	}
	a, err := s.k.ID.AccountByEmail(context.Background(), addr)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range roles {
		if err := s.k.ID.AssignRole(context.Background(), a.ID, r[0], r[1]); err != nil {
			t.Fatal(err)
		}
	}
	return a.ID
}

func (s *server) token(t *testing.T, c *identitytest.Client, addr string) *identitytest.Response {
	t.Helper()
	r := c.Do("POST", "/auth/login", map[string]any{"email": addr, "password": pw, "mode": "token"})
	if r.Status != 200 {
		t.Fatalf("login %s: %d %s", addr, r.Status, r.Raw)
	}
	return r
}

func bearerOf(r *identitytest.Response) []string {
	return []string{"Authorization", "Bearer " + r.Str("access_token")}
}

func TestTenantRolesAndSwitch(t *testing.T) {
	s := newAuthzServer(t, identity.Hooks{})
	c := identitytest.NewClient(t, s.url)
	s.account(t, "ana@example.com", [2]string{"seller", ""}, [2]string{"manager", "t1"})

	global := bearerOf(s.token(t, c, "ana@example.com"))
	if r := c.Do("GET", "/api/products", nil, global...); r.Status != 200 {
		t.Fatalf("read: %d", r.Status)
	}
	if r := c.Do("POST", "/api/products/p1/publish", nil, global...); r.Status != 403 {
		t.Fatalf("publish without tenant: %d", r.Status)
	}
	r := c.Do("POST", "/auth/tenant", map[string]any{"tenant_id": "t1"}, global...)
	if r.Status != 200 || r.Str("tenant_id") != "t1" || r.Str("access_token") == "" || r.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("switch: %d %s", r.Status, r.Raw)
	}
	t1 := bearerOf(r)
	if r := c.Do("POST", "/api/products/p1/publish", nil, t1...); r.Status != 200 {
		t.Fatalf("publish in t1: %d %s", r.Status, r.Raw)
	}
	r = c.Do("GET", "/auth/me", nil, t1...)
	if r.Str("tenant_id") != "t1" || !strings.Contains(string(r.Raw), `"users.manage"`) || !strings.Contains(string(r.Raw), `"products.publish"`) {
		t.Fatalf("/me in t1: %s", r.Raw)
	}
	if r := c.Do("POST", "/auth/tenant", map[string]any{"tenant_id": "t2"}, t1...); r.Status != 403 || r.Code() != "FORBIDDEN" {
		t.Fatalf("switch to a foreign tenant: %d %s", r.Status, r.Raw)
	}
	if r := c.Do("POST", "/auth/tenant", map[string]any{"tenant_id": "t1\n"}, t1...); r.Status != 422 {
		t.Fatalf("invalid tenant: %d", r.Status)
	}
	r = c.Do("POST", "/auth/tenant", map[string]any{"tenant_id": ""}, t1...)
	if r.Status != 200 || c.Do("POST", "/api/products/p1/publish", nil, bearerOf(r)...).Status != 403 {
		t.Fatalf("back to global: %d %s", r.Status, r.Raw)
	}

	// Cookie sessions keep the tenant on the session.
	cc := identitytest.NewClient(t, s.url)
	if r := cc.Do("POST", "/auth/login", map[string]any{"email": "ana@example.com", "password": pw, "mode": "cookie"}); r.Status != 200 {
		t.Fatalf("cookie login: %d", r.Status)
	}
	if r := cc.Do("POST", "/auth/tenant", map[string]any{"tenant_id": "t1"}); r.Status != 200 || r.Str("access_token") != "" {
		t.Fatalf("cookie switch: %d %s", r.Status, r.Raw)
	}
	if r := cc.Do("POST", "/api/products/p1/publish", nil); r.Status != 200 {
		t.Fatalf("cookie publish in t1: %d", r.Status)
	}
	ev, _ := s.k.Store.ListEvents(context.Background(), s.account0(t, "ana@example.com"), 1)
	if len(ev) != 1 || ev[0].Type != identity.EventTenantSwitched || ev[0].TenantID != "t1" {
		t.Fatalf("event: %+v", ev)
	}
}

func (s *server) account0(t *testing.T, addr string) string {
	t.Helper()
	a, err := s.k.ID.AccountByEmail(context.Background(), addr)
	if err != nil {
		t.Fatal(err)
	}
	return a.ID
}

func TestTenantMemberHook(t *testing.T) {
	s := newAuthzServer(t, identity.Hooks{TenantMember: func(_ context.Context, _, tenant string) (bool, error) {
		if tenant == "broken" {
			return false, errors.New("membership service down")
		}
		return tenant == "org-9", nil
	}})
	c := identitytest.NewClient(t, s.url)
	s.account(t, "ana@example.com", [2]string{"manager", "t1"})
	tok := bearerOf(s.token(t, c, "ana@example.com"))
	for tenant, want := range map[string]int{"org-9": 200, "t1": 403, "broken": 500} {
		if r := c.Do("POST", "/auth/tenant", map[string]any{"tenant_id": tenant}, tok...); r.Status != want {
			t.Errorf("switch to %s = %d, want %d", tenant, r.Status, want)
		}
	}
}

func TestRoleChangesReachLiveTokens(t *testing.T) {
	s := newAuthzServer(t, identity.Hooks{})
	c := identitytest.NewClient(t, s.url)
	ana := s.account(t, "ana@example.com", [2]string{"seller", ""})
	login := s.token(t, c, "ana@example.com")
	tok := bearerOf(login)
	if r := c.Do("GET", "/api/reports", nil, tok...); r.Status != 403 {
		t.Fatalf("before: %d", r.Status)
	}
	// A second replica on the same store, already holding the account state.
	az := s.k.ID.Authorizer()
	replica := identitytest.New(t, identity.Config{Development: true}, identity.WithStore(s.k.Store), identity.WithClock(s.k.Clock), identity.WithAuthorizer(az))
	p, err := replica.ID.AuthenticateBearer(context.Background(), login.Str("access_token"))
	if err != nil || slices.Contains(p.Roles, "admin") {
		t.Fatalf("replica before: %v %v", p, err)
	}

	if err := s.k.ID.AssignRole(context.Background(), ana, "admin", ""); err != nil {
		t.Fatal(err)
	}
	if r := c.Do("GET", "/api/reports", nil, tok...); r.Status != 200 {
		t.Fatalf("same token after AssignRole: %d", r.Status)
	}
	if p, _ := replica.ID.AuthenticateBearer(context.Background(), login.Str("access_token")); slices.Contains(p.Roles, "admin") {
		t.Fatal("replica saw the change before its cache expired")
	}
	s.k.Clock.Advance(16 * time.Second)
	if p, _ := replica.ID.AuthenticateBearer(context.Background(), login.Str("access_token")); !slices.Contains(p.Roles, "admin") {
		t.Fatalf("replica after the cache TTL: %v", p.Roles)
	}
	if err := s.k.ID.UnassignRole(context.Background(), ana, "admin", ""); err != nil {
		t.Fatal(err)
	}
	if r := c.Do("GET", "/api/reports", nil, tok...); r.Status != 403 {
		t.Fatalf("after UnassignRole: %d", r.Status)
	}
	if err := s.k.ID.AssignRole(context.Background(), ana, "ghost", ""); !errors.Is(err, identity.ErrInvalidInput) {
		t.Fatalf("unknown role: %v", err)
	}
	if err := s.k.ID.AssignRole(context.Background(), nitrouuid.NewString(), "admin", ""); !errors.Is(err, identity.ErrNotFound) {
		t.Fatalf("unknown account: %v", err)
	}
	if err := s.k.ID.DisableAccount(context.Background(), ana); err != nil {
		t.Fatal(err)
	}
	if r := c.Do("GET", "/api/products", nil, tok...); r.Status != 401 {
		t.Fatalf("disabled account token: %d", r.Status)
	}
}

func TestMFARoles(t *testing.T) {
	s := newAuthzServer(t, identity.Hooks{}, authz.MFARoles("admin"))
	c := identitytest.NewClient(t, s.url)
	s.account(t, "ana@example.com", [2]string{"admin", ""}, [2]string{"viewer", ""})
	login := s.token(t, c, "ana@example.com")
	if r := c.Do("GET", "/api/reports", nil, bearerOf(login)...); r.Status != 403 {
		t.Fatalf("admin without MFA: %d", r.Status)
	}
	if r := c.Do("GET", "/auth/me", nil, bearerOf(login)...); strings.Contains(string(r.Raw), `"admin"`) {
		t.Fatalf("/me lists the MFA role: %s", r.Raw)
	}
	// F4 records the second factor on the session; simulate it here.
	sid := login.Body["session"].(map[string]any)["id"].(string)
	sess, err := s.k.Store.SessionByID(context.Background(), sid)
	if err != nil {
		t.Fatal(err)
	}
	sess.AMR = append(sess.AMR, "otp")
	if err := s.k.Store.UpdateSession(context.Background(), sess); err != nil {
		t.Fatal(err)
	}
	r := c.Do("POST", "/auth/refresh", map[string]any{"refresh_token": login.Str("refresh_token")})
	if r.Status != 200 {
		t.Fatalf("refresh: %d %s", r.Status, r.Raw)
	}
	if r := c.Do("GET", "/api/reports", nil, bearerOf(r)...); r.Status != 200 {
		t.Fatalf("admin with MFA: %d", r.Status)
	}
}

func TestMountAdmin(t *testing.T) {
	s := newAuthzServer(t, identity.Hooks{})
	c := identitytest.NewClient(t, s.url)
	s.account(t, "root@example.com", [2]string{"super_admin", ""})
	s.account(t, "boss@example.com", [2]string{"manager", "t1"})
	bob := s.account(t, "bob@example.com", [2]string{"viewer", "t1"})
	carol := s.account(t, "carol@example.com", [2]string{"seller", "t2"})

	root := bearerOf(s.token(t, c, "root@example.com"))
	boss := bearerOf(c.Do("POST", "/auth/tenant", map[string]any{"tenant_id": "t1"}, bearerOf(s.token(t, c, "boss@example.com"))...))
	viewer := bearerOf(s.token(t, c, "bob@example.com"))

	expect := func(name string, r *identitytest.Response, want int) *identitytest.Response {
		t.Helper()
		if r.Status != want {
			t.Fatalf("%s = %d %s, want %d", name, r.Status, r.Raw, want)
		}
		return r
	}
	r := expect("root finds bob", c.Do("GET", "/admin/accounts?email=BOB@example.com", nil, root...), 200)
	if !strings.Contains(string(r.Raw), `"tenants":["t1"]`) {
		t.Fatalf("tenants: %s", r.Raw)
	}
	expect("boss finds carol of t2 (IDOR)", c.Do("GET", "/admin/accounts?email=carol@example.com", nil, boss...), 404)
	expect("boss gets carol by id (IDOR)", c.Do("GET", "/admin/accounts/"+carol, nil, boss...), 404)
	expect("boss reads t2 roles", c.Do("GET", "/admin/accounts/"+bob+"?tenant_id=t2", nil, boss...), 403)
	r = expect("boss gets bob", c.Do("GET", "/admin/accounts/"+bob, nil, boss...), 200)
	if !strings.Contains(string(r.Raw), `"roles":["viewer"]`) {
		t.Fatalf("bob view: %s", r.Raw)
	}
	r = expect("boss assigns seller in t1", c.Do("POST", "/admin/accounts/"+bob+"/roles", map[string]any{"role": "seller"}, boss...), 200)
	if !strings.Contains(string(r.Raw), `"roles":["seller","viewer"]`) || !strings.Contains(string(r.Raw), `"tenant_id":"t1"`) {
		t.Fatalf("after assign: %s", r.Raw)
	}
	expect("boss assigns in t2", c.Do("POST", "/admin/accounts/"+bob+"/roles", map[string]any{"role": "seller", "tenant_id": "t2"}, boss...), 403)
	expect("boss escalates to admin", c.Do("POST", "/admin/accounts/"+bob+"/roles", map[string]any{"role": "admin"}, boss...), 403)
	expect("boss hands out super_admin", c.Do("POST", "/admin/accounts/"+bob+"/roles", map[string]any{"role": "super_admin"}, boss...), 403)
	expect("unknown role", c.Do("POST", "/admin/accounts/"+bob+"/roles", map[string]any{"role": "ghost"}, boss...), 422)
	expect("boss disables bob", c.Do("POST", "/admin/accounts/"+bob+"/disable", nil, boss...), 403)
	r = expect("boss removes seller", c.Do("DELETE", "/admin/accounts/"+bob+"/roles/seller", nil, boss...), 200)
	if !strings.Contains(string(r.Raw), `"roles":["viewer"]`) {
		t.Fatalf("after unassign: %s", r.Raw)
	}
	expect("viewer uses admin", c.Do("GET", "/admin/accounts?email=bob@example.com", nil, viewer...), 403)
	expect("anonymous", c.Do("GET", "/admin/accounts?email=bob@example.com", nil), 401)
	expect("root assigns admin in t2", c.Do("POST", "/admin/accounts/"+carol+"/roles", map[string]any{"role": "admin", "tenant_id": "t2"}, root...), 200)
	expect("root disables carol", c.Do("POST", "/admin/accounts/"+carol+"/disable", nil, root...), 200)
	if r := c.Do("POST", "/auth/login", map[string]any{"email": "carol@example.com", "password": pw, "mode": "token"}); r.Status == 200 {
		t.Fatal("disabled account signed in")
	}
	expect("root enables carol", c.Do("POST", "/admin/accounts/"+carol+"/enable", nil, root...), 200)
	expect("root disables itself", c.Do("POST", "/admin/accounts/"+s.account0(t, "root@example.com")+"/disable", nil, root...), 422)
	expect("missing account", c.Do("GET", "/admin/accounts/"+nitrouuid.NewString(), nil, root...), 404)

	ev, _ := s.k.Store.ListEvents(context.Background(), bob, 2)
	if len(ev) != 2 || ev[0].Type != identity.EventRoleUnassigned || ev[1].Type != identity.EventRoleAssigned || ev[1].Reason != "seller" || ev[1].TenantID != "t1" {
		t.Fatalf("audit: %+v", ev)
	}
}

func TestMountAdminMisconfigured(t *testing.T) {
	for name, k := range map[string]*identitytest.Kit{
		"no authorizer":      identitytest.New(t, identity.Config{}),
		"unknown permission": identitytest.New(t, identity.Config{}, identity.WithAuthorizer(authz.MustNew(azPerms, azRoles))),
	} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("%s: MountAdmin did not panic", name)
				}
			}()
			k.ID.MountAdmin(nitro.New(nitro.Config{DisableTelemetry: true}), "/admin", "accounts.manage")
		}()
	}
}

type Invoice struct {
	nitro.TenantModel
	Number string `json:"number"`
}

// TestTenantIsolationOnResource: the token's tenant scopes a Resource, and
// the roles of that tenant authorize it.
func TestTenantIsolationOnResource(t *testing.T) {
	az := authz.MustNew(authz.Define(authz.Resource("invoices", "read", "create", "update", "delete")),
		authz.Roles{"clerk": {"invoices.*"}})
	k := identitytest.New(t, identity.Config{Development: true, SkipEmailVerification: true}, identity.WithAuthorizer(az))
	app := nitro.New(nitro.Config{DisableTelemetry: true})
	k.ID.Mount(app, "/auth")
	app.Resource("/invoices", &Invoice{}, nitro.MemoryRepo[Invoice](), &nitro.ResourceConfig{
		NoCache:    true,
		Middleware: []nitro.Handler{k.ID.Middleware(), authz.ResourceGuard("invoices")},
	})
	s := &server{k: k, app: app, url: identitytest.Serve(t, app)}
	c := identitytest.NewClient(t, s.url)
	tA, tB := nitrouuid.NewString(), nitrouuid.NewString()
	s.account(t, "ana@example.com", [2]string{"clerk", tA})
	s.account(t, "bea@example.com", [2]string{"clerk", tB})
	inTenant := func(addr, tenant string) []string {
		return bearerOf(c.Do("POST", "/auth/tenant", map[string]any{"tenant_id": tenant}, bearerOf(s.token(t, c, addr))...))
	}
	ana, bea := inTenant("ana@example.com", tA), inTenant("bea@example.com", tB)

	r := c.Do("POST", "/invoices", map[string]any{"number": "A-1"}, ana...)
	if r.Status != 201 || r.Str("tenant_id") != tA {
		t.Fatalf("create: %d %s", r.Status, r.Raw)
	}
	id := r.Str("id")
	if r := c.Do("GET", "/invoices/"+id, nil, bea...); r.Status != 404 {
		t.Fatalf("other tenant reads the invoice: %d %s", r.Status, r.Raw)
	}
	if r := c.Do("DELETE", "/invoices/"+id, nil, bea...); r.Status != 404 {
		t.Fatalf("other tenant deletes the invoice: %d", r.Status)
	}
	if r := c.Do("GET", "/invoices/"+id, nil, ana...); r.Status != 200 {
		t.Fatalf("owner tenant: %d", r.Status)
	}
	global := bearerOf(s.token(t, c, "ana@example.com"))
	if r := c.Do("GET", "/invoices", nil, global...); r.Status != 403 {
		t.Fatalf("no tenant, no clerk role: %d %s", r.Status, r.Raw)
	}
}
