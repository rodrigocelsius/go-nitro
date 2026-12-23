package casbinauthz_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/casbin/casbin/v2"
	"github.com/casbin/casbin/v2/model"
	"github.com/rodrigocelsius/go-nitro/modules/identity/authz/casbinauthz/v3"
	"github.com/rodrigocelsius/go-nitro/modules/identity/v3/authz"
)

var perms = authz.Define(
	authz.Resource("posts", "read", "write", "delete"),
	authz.Resource("reports", "export"),
)

// Roles are still declared for identity (assignment, Covers); with the
// engine they do not decide.
var roles = authz.Roles{"editor": {"posts.*"}, "viewer": {"posts.read"}, "auditor": {"reports.export"}}

func setup(t *testing.T, opts ...casbinauthz.Option) (*authz.Authorizer, *casbin.SyncedEnforcer) {
	t.Helper()
	e, err := casbinauthz.NewEnforcer(nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range [][]string{
		{"viewer", "*", "posts", "read"},
		{"editor", "*", "posts", "*"},
		{"auditor", "acme", "reports", "export"}, // only in tenant acme
		{"user-42", "*", "reports", "export"},    // one account
	} {
		if _, err := e.AddPolicy(p); err != nil {
			t.Fatal(err)
		}
	}
	// chief inherits editor in tenant acme.
	if _, err := e.AddGroupingPolicy("chief", "editor", "acme"); err != nil {
		t.Fatal(err)
	}
	az := authz.MustNew(perms, roles, authz.BypassRoles("root"), authz.WithEngine(casbinauthz.New(e, opts...)))
	return az, e
}

func allowed(t *testing.T, az *authz.Authorizer, s *authz.Subject, perm string) bool {
	t.Helper()
	ok, err := az.Allowed(context.Background(), s, perm, nil)
	if err != nil {
		t.Fatalf("%s: %v", perm, err)
	}
	return ok
}

func TestDecisions(t *testing.T) {
	az, _ := setup(t)
	cases := []struct {
		name   string
		s      *authz.Subject
		perm   string
		expect bool
	}{
		{"viewer reads", az.Subject("u1", "", "acme", []string{"viewer"}, nil), "posts.read", true},
		{"viewer cannot write", az.Subject("u1", "", "acme", []string{"viewer"}, nil), "posts.write", false},
		{"editor any action", az.Subject("u1", "", "", []string{"editor"}, nil), "posts.delete", true},
		{"editor not reports", az.Subject("u1", "", "", []string{"editor"}, nil), "reports.export", false},
		{"auditor in its tenant", az.Subject("u1", "", "acme", []string{"auditor"}, nil), "reports.export", true},
		{"auditor in another tenant", az.Subject("u1", "", "globex", []string{"auditor"}, nil), "reports.export", false},
		{"auditor without tenant", az.Subject("u1", "", "", []string{"auditor"}, nil), "reports.export", false},
		{"policy on the account", az.Subject("user-42", "", "globex", nil, nil), "reports.export", true},
		{"second role decides", az.Subject("u1", "", "acme", []string{"viewer", "auditor"}, nil), "reports.export", true},
		{"inherited in its tenant", az.Subject("u1", "", "acme", []string{"chief"}, nil), "posts.write", true},
		{"not inherited elsewhere", az.Subject("u1", "", "globex", []string{"chief"}, nil), "posts.write", false},
		{"no roles", az.Subject("u1", "", "acme", nil, nil), "posts.read", false},
		{"bypass", az.Subject("u1", "", "", []string{"root"}, nil), "reports.export", true},
	}
	for _, c := range cases {
		if got := allowed(t, az, c.s, c.perm); got != c.expect {
			t.Errorf("%s: %s = %v, want %v", c.name, c.perm, got, c.expect)
		}
	}
	if _, err := az.Allowed(context.Background(), az.Subject("u1", "", "", []string{"editor"}, nil), "posts.publish", nil); err == nil {
		t.Fatal("undefined permission reached the engine")
	}
}

func TestScopedSubjects(t *testing.T) {
	az, _ := setup(t)
	key := az.PermissionSubject("api_key:1", "acme", []string{"posts.read"})
	if !allowed(t, az, key, "posts.read") || allowed(t, az, key, "posts.write") {
		t.Fatal("a key must hold exactly its permissions")
	}
	// A policy for the key's id does not widen it.
	az2, e := setup(t)
	if _, err := e.AddPolicy("api_key:1", "*", "posts", "*"); err != nil {
		t.Fatal(err)
	}
	if allowed(t, az2, az2.PermissionSubject("api_key:1", "acme", []string{"posts.read"}), "posts.delete") {
		t.Fatal("policy widened a scoped subject")
	}
}

func TestWithoutSubjectID(t *testing.T) {
	az, _ := setup(t, casbinauthz.WithoutSubjectID())
	if allowed(t, az, az.Subject("user-42", "", "", nil, nil), "reports.export") {
		t.Fatal("account policy used without the id")
	}
}

func TestCustomRequest(t *testing.T) {
	type doc struct{ Owner string }
	m := `
[request_definition]
r = sub, obj, act, owner

[policy_definition]
p = sub, obj, act

[policy_effect]
e = some(where (p.eft == allow))

[matchers]
m = (r.sub == p.sub && r.obj == p.obj && r.act == p.act) || (r.act == "write" && r.owner == r.sub)
`
	e, err := casbin.NewSyncedEnforcer(mustModel(t, m))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.AddPolicy("viewer", "posts", "read"); err != nil {
		t.Fatal(err)
	}
	req := func(name string, s *authz.Subject, res, act string, obj any) []any {
		owner := ""
		if d, ok := obj.(*doc); ok {
			owner = d.Owner
		}
		return []any{name, res, act, owner}
	}
	az := authz.MustNew(perms, roles, authz.WithEngine(casbinauthz.New(e, casbinauthz.WithRequest(req))))
	s := az.Subject("ana", "", "", []string{"viewer"}, nil)
	ctx := context.Background()
	if ok, _ := az.Allowed(ctx, s, "posts.write", &doc{Owner: "ana"}); !ok {
		t.Fatal("owner may write")
	}
	if ok, _ := az.Allowed(ctx, s, "posts.write", &doc{Owner: "bia"}); ok {
		t.Fatal("non-owner wrote")
	}
	if ok, _ := az.Allowed(ctx, s, "posts.read", nil); !ok {
		t.Fatal("viewer reads")
	}
}

func TestEnforcerErrors(t *testing.T) {
	// A request the model does not take is an error, not an allow.
	az, _ := setup(t, casbinauthz.WithRequest(func(name string, _ *authz.Subject, res, act string, _ any) []any {
		return []any{name, res}
	}))
	_, err := az.Allowed(context.Background(), az.Subject("u", "", "", []string{"viewer"}, nil), "posts.read", nil)
	if err == nil || !strings.Contains(err.Error(), "casbinauthz") {
		t.Fatalf("err = %v", err)
	}
}

func TestValidate(t *testing.T) {
	_, e := setup(t)
	if err := casbinauthz.Validate(e, perms); err != nil {
		t.Fatal(err)
	}
	if _, err := e.AddPolicy("viewer", "*", "posts/*", "read"); err != nil {
		t.Fatal(err)
	}
	if err := casbinauthz.Validate(e, perms); err != nil {
		t.Fatalf("patterns are not checked: %v", err)
	}
	if _, err := e.AddPolicy("viewer", "*", "posts", "publish"); err != nil {
		t.Fatal(err)
	}
	if err := casbinauthz.Validate(e, perms); err == nil || !strings.Contains(err.Error(), "posts.publish") {
		t.Fatalf("undefined permission: %v", err)
	}
}

func TestPoliciesChangeConcurrently(t *testing.T) {
	az, e := setup(t)
	s := az.Subject("u1", "", "acme", []string{"auditor"}, nil)
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 50 {
				if i == 0 {
					_, _ = e.AddPolicy("auditor", "globex", "reports", "export")
					_, _ = e.RemovePolicy("auditor", "globex", "reports", "export")
					continue
				}
				if _, err := az.Allowed(context.Background(), s, "reports.export", nil); err != nil {
					t.Error(err)
					return
				}
			}
		}()
	}
	wg.Wait()
}

func TestNilEnforcerPanics(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("no panic")
		}
	}()
	casbinauthz.New(nil)
}

func TestUnauthenticated(t *testing.T) {
	az, _ := setup(t)
	if _, err := az.Allowed(context.Background(), nil, "posts.read", nil); !errors.Is(err, authz.ErrUnauthenticated) {
		t.Fatalf("nil subject: %v", err)
	}
}

func mustModel(t *testing.T, text string) model.Model {
	t.Helper()
	m, err := model.NewModelFromString(text)
	if err != nil {
		t.Fatal(err)
	}
	return m
}
