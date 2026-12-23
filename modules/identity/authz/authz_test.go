package authz_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/rodrigocelsius/go-nitro/modules/identity/v3/authz"
)

var ctx = context.Background()

var perms = authz.Define(
	authz.Resource("products", "read", "create", "update", "delete", "publish", "archive"),
	authz.Resource("orders", "read", "refund"),
	authz.Resource("reports", "export"),
)

var roles = authz.Roles{
	"admin":   {"*"},
	"manager": {"products.*", "orders.read", "orders.refund"},
	"seller":  {"products.read", "products.create", "products.update", "orders.read"},
	"viewer":  {"products.read"},
}

func newAZ(t *testing.T, opts ...authz.Option) *authz.Authorizer {
	t.Helper()
	az, err := authz.New(perms, roles, opts...)
	if err != nil {
		t.Fatal(err)
	}
	return az
}

func TestBootValidation(t *testing.T) {
	_, err := authz.New(perms, authz.Roles{"seller": {"products.read", "products.sell"}, "x": {"invoices.*"}})
	if err == nil || !strings.Contains(err.Error(), `role "seller" grants unknown permission "products.sell"`) ||
		!strings.Contains(err.Error(), `"invoices.*"`) {
		t.Fatalf("err = %v", err)
	}
	bad := authz.Define(authz.Resource("Products", "read"), authz.Resource("orders"), authz.Resource("users", "Read!"))
	if _, err := authz.New(bad, nil); err == nil || strings.Count(err.Error(), "\n") < 2 {
		t.Fatalf("invalid names accepted: %v", err)
	}
	if _, err := authz.New(authz.Permissions{}, nil); err == nil {
		t.Fatal("undefined catalog accepted")
	}
	if _, err := authz.New(perms, roles, authz.MFARoles("ghost")); err == nil {
		t.Fatal("unknown MFA role accepted")
	}
	if _, err := authz.New(perms, authz.Roles{"Bad Role": {"*"}}); err == nil {
		t.Fatal("invalid role name accepted")
	}
	defer func() {
		if recover() == nil {
			t.Fatal("MustNew did not panic")
		}
	}()
	authz.MustNew(perms, authz.Roles{"x": {"nope.read"}})
}

func TestWildcardsAndPermissions(t *testing.T) {
	az := newAZ(t)
	admin := az.Subject("1", "", "", []string{"admin"}, nil)
	manager := az.Subject("2", "", "", []string{"manager"}, nil)
	seller := az.Subject("3", "", "", []string{"seller", "viewer"}, nil)
	nobody := az.Subject("4", "", "", nil, nil)

	cases := []struct {
		s    *authz.Subject
		perm string
		want bool
	}{
		{admin, "reports.export", true}, {admin, "*", true}, {admin, "orders.*", true},
		{manager, "products.publish", true}, {manager, "products.*", true}, {manager, "orders.refund", true},
		{manager, "orders.*", false}, {manager, "reports.export", false}, {manager, "*", false},
		{seller, "products.update", true}, {seller, "products.delete", false}, {seller, "products.*", false},
		{nobody, "products.read", false},
	}
	for _, c := range cases {
		if got := c.s.Can(c.perm); got != c.want {
			t.Errorf("%v Can(%q) = %v", c.s.Roles, c.perm, got)
		}
	}
	if !seller.CanAny("products.delete", "orders.read") || seller.CanAll("products.read", "products.delete") || seller.CanAll() {
		t.Fatal("CanAny/CanAll")
	}
	want := []string{"orders.read", "products.create", "products.read", "products.update"}
	if got := seller.Permissions(); !slices.Equal(got, want) {
		t.Fatalf("Permissions = %v", got)
	}
	if got := len(admin.Permissions()); got != len(perms.All()) {
		t.Fatalf("admin has %d of %d", got, len(perms.All()))
	}
	if !seller.HasRole("viewer") || seller.HasRole("admin") {
		t.Fatal("HasRole")
	}
	var nilSubject *authz.Subject
	if nilSubject.Can("products.read") || nilSubject.MFA() || nilSubject.Permissions() != nil {
		t.Fatal("nil subject has rights")
	}
}

func TestBypassAndMFA(t *testing.T) {
	az := newAZ(t, authz.BypassRoles("super_admin"), authz.MFARoles("admin", "super_admin"))
	root := az.Subject("1", "", "", []string{"super_admin"}, nil)
	if !root.Can("reports.export") || !root.Bypass() || !az.HasRole("super_admin") || !az.IsBypass("super_admin") {
		t.Fatal("bypass")
	}
	if !az.RequiresMFA("admin") || az.RequiresMFA("seller") {
		t.Fatal("RequiresMFA")
	}
	if az.Subject("1", "", "", nil, []string{"pwd"}).MFA() || !az.Subject("1", "", "", nil, []string{"pwd", "otp"}).MFA() {
		t.Fatal("MFA from AMR")
	}
	if names := az.RoleNames(); !slices.Equal(names, []string{"admin", "manager", "seller", "super_admin", "viewer"}) {
		t.Fatalf("RoleNames = %v", names)
	}
	if g := az.Grants("super_admin"); !slices.Equal(g, []string{"*"}) {
		t.Fatalf("Grants = %v", g)
	}
}

func TestSetRolesInvalidatesCache(t *testing.T) {
	az := newAZ(t)
	if az.Subject("1", "", "", []string{"viewer"}, nil).Can("orders.read") {
		t.Fatal("viewer reads orders")
	}
	next := authz.Roles{"viewer": {"products.read", "orders.read"}}
	if err := az.SetRoles(next); err != nil {
		t.Fatal(err)
	}
	next["viewer"] = append(next["viewer"], "orders.refund") // caller's map is copied
	if s := az.Subject("1", "", "", []string{"viewer"}, nil); !s.Can("orders.read") || s.Can("orders.refund") {
		t.Fatal("SetRoles not applied (or not copied)")
	}
	if err := az.SetRoles(authz.Roles{"viewer": {"nope.read"}}); err == nil {
		t.Fatal("invalid SetRoles accepted")
	}
	if !az.Subject("1", "", "", []string{"viewer"}, nil).Can("orders.read") {
		t.Fatal("failed SetRoles changed the roles")
	}
	if az.HasRole("seller") {
		t.Fatal("SetRoles kept removed roles")
	}
}

type product struct {
	ID, OwnerID string
}

func TestPolicies(t *testing.T) {
	az := newAZ(t, authz.BypassRoles("super_admin"))
	authz.Policy(az, []string{"products.update", "products.delete"}, func(_ context.Context, s *authz.Subject, p *product) bool {
		return s.Can("products.update") && (p.OwnerID == s.ID || s.HasRole("manager"))
	})
	owner := az.Subject("u1", "", "", []string{"seller"}, nil)
	other := az.Subject("u2", "", "", []string{"seller"}, nil)
	manager := az.Subject("u3", "", "", []string{"manager"}, nil)
	root := az.Subject("u4", "", "", []string{"super_admin"}, nil)
	p := &product{ID: "p1", OwnerID: "u1"}

	check := func(s *authz.Subject, perm string, obj any, want bool) {
		t.Helper()
		got, err := az.Allowed(ctx, s, perm, obj)
		if err != nil || got != want {
			t.Fatalf("%s %s on %v = %v, %v; want %v", s.ID, perm, obj, got, err, want)
		}
	}
	check(owner, "products.update", p, true)
	check(owner, "products.update", *p, true) // value and pointer share the policy
	check(other, "products.update", p, false)
	check(other, "products.delete", p, false)
	check(manager, "products.delete", p, true)
	check(root, "products.delete", &product{OwnerID: "x"}, true)
	check(other, "products.read", p, true)                 // no policy for read: roles decide
	check(other, "products.update", "not a product", true) // other types: roles decide
	check(owner, "products.update", (*product)(nil), false)

	if _, err := az.Allowed(ctx, owner, "products.sell", p); err == nil {
		t.Fatal("undeclared permission allowed")
	}
	if _, err := az.Allowed(ctx, nil, "products.read", nil); !errors.Is(err, authz.ErrUnauthenticated) {
		t.Fatalf("nil subject: %v", err)
	}
	for _, bad := range [][]string{{"products.sell"}, {"products.*"}, {}} {
		func() {
			defer func() {
				if recover() == nil {
					t.Fatalf("Policy on %v did not panic", bad)
				}
			}()
			authz.Policy(az, bad, func(context.Context, *authz.Subject, *product) bool { return true })
		}()
	}
}

type fakeEngine struct{ calls []string }

func (e *fakeEngine) Can(_ context.Context, s *authz.Subject, perm string, _ any) (bool, error) {
	e.calls = append(e.calls, s.ID+":"+perm)
	if perm == "orders.refund" {
		return false, errors.New("engine down")
	}
	return s.ID == "allowed", nil
}

func TestEngine(t *testing.T) {
	e := &fakeEngine{}
	az := newAZ(t, authz.WithEngine(e), authz.BypassRoles("super_admin"))
	if ok, _ := az.Allowed(ctx, az.Subject("allowed", "", "", nil, nil), "reports.export", nil); !ok {
		t.Fatal("engine allow ignored")
	}
	if ok, _ := az.Allowed(ctx, az.Subject("x", "", "", []string{"admin"}, nil), "products.read", nil); ok {
		t.Fatal("roles used despite the engine")
	}
	if _, err := az.Allowed(ctx, az.Subject("x", "", "", nil, nil), "orders.refund", nil); err == nil {
		t.Fatal("engine error swallowed")
	}
	if ok, _ := az.Allowed(ctx, az.Subject("root", "", "", []string{"super_admin"}, nil), "orders.read", nil); !ok || len(e.calls) != 3 {
		t.Fatalf("bypass should skip the engine: %v", e.calls)
	}
}

func TestCoversPreventsEscalation(t *testing.T) {
	az := newAZ(t, authz.BypassRoles("super_admin"))
	manager := az.Subject("m", "", "", []string{"manager"}, nil)
	// manager holds products.* and orders.read: it covers seller, not admin.
	if !az.Covers(manager, "viewer") || !az.Covers(manager, "seller") || az.Covers(manager, "admin") ||
		az.Covers(manager, "super_admin") || az.Covers(manager, "ghost") {
		t.Fatal("manager can hand out roles above its own")
	}
	if !az.Covers(az.Subject("r", "", "", []string{"super_admin"}, nil), "super_admin") {
		t.Fatal("bypass subject cannot assign")
	}
	if !az.Covers(az.Subject("a", "", "", []string{"admin"}, nil), "manager") || az.Covers(az.Subject("a", "", "", []string{"admin"}, nil), "super_admin") {
		t.Fatal("admin covers")
	}
}
