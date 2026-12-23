package main

import (
	"context"
	"strings"
	"testing"
	"time"

	sqladapter "github.com/rodrigocelsius/go-nitro/data/adapter/sql/v3"
	"github.com/rodrigocelsius/go-nitro/modules/identity/sqlstore/v3"
	"github.com/rodrigocelsius/go-nitro/modules/identity/v3"
	"github.com/rodrigocelsius/go-nitro/modules/identity/v3/identitytest"
	nitro "github.com/rodrigocelsius/go-nitro/v3"
)

const pw = "correct horse battery"

func TestProductsWithRolesPolicyAndMFA(t *testing.T) {
	t.Run("memory", func(t *testing.T) { run(t) })
	t.Run("sqlite", func(t *testing.T) {
		ctx := context.Background()
		db, err := sqladapter.OpenTestFile(ctx, t.TempDir()+"/identity.db")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(db.Close)
		if err := sqlstore.Migrate(ctx, db); err != nil {
			t.Fatal(err)
		}
		run(t, identity.WithStore(sqlstore.New(db)))
	})
}

func run(t *testing.T, opts ...identity.Option) {
	ctx := context.Background()
	k := identitytest.New(t, identity.Config{Development: true, SkipEmailVerification: true},
		append([]identity.Option{identity.WithAuthorizer(NewAuthorizer())}, opts...)...)
	app := nitro.New(nitro.Config{DisableTelemetry: true})
	Routes(app, k.ID, nitro.NewMemoryRepo[Product]())
	c := identitytest.NewClient(t, identitytest.Serve(t, app))

	ids := map[string]string{}
	for email, role := range map[string]string{"ana": "editor", "bia": "editor", "caio": "viewer", "root": "admin"} {
		if err := k.ID.Register(ctx, identity.RegisterInput{Email: email + "@example.com", Password: pw}, identity.Meta{}); err != nil {
			t.Fatal(err)
		}
		a, err := k.ID.AccountByEmail(ctx, email+"@example.com")
		if err != nil {
			t.Fatal(err)
		}
		ids[email] = a.ID
		if err := k.ID.AssignRole(ctx, a.ID, role, ""); err != nil {
			t.Fatal(err)
		}
	}
	login := func(who string) []string {
		t.Helper()
		r := c.Do("POST", "/auth/login", map[string]any{"email": who + "@example.com", "password": pw, "mode": "token"})
		if r.Status != 200 {
			t.Fatalf("login %s: %d %s", who, r.Status, r.Raw)
		}
		return []string{"Authorization", "Bearer " + r.Str("access_token")}
	}
	ana, bia, caio, root := login("ana"), login("bia"), login("caio"), login("root")
	expect := func(name string, r *identitytest.Response, want int) {
		t.Helper()
		if r.Status != want {
			t.Errorf("%s: %d, want %d — %s", name, r.Status, want, r.Raw)
		}
	}

	expect("anonymous list", c.Do("GET", "/products", nil), 401)
	expect("viewer list", c.Do("GET", "/products", nil, caio...), 200)
	expect("viewer create", c.Do("POST", "/products", map[string]any{"name": "x"}, caio...), 403)

	r := c.Do("POST", "/products", map[string]any{"name": "lamp", "owner_id": ids["bia"]}, ana...)
	expect("editor create", r, 201)
	if r.Str("owner_id") != ids["ana"] || r.Str("status") != "draft" {
		t.Fatalf("owner/status set by the server: %s", r.Raw)
	}
	p := "/products/" + r.Str("id")

	expect("other editor update", c.Do("PATCH", p, map[string]any{"name": "mine"}, bia...), 403)
	expect("other editor publish", c.Do("POST", p+"/publish", nil, bia...), 403)
	expect("other editor delete", c.Do("DELETE", p, nil, bia...), 403)
	expect("viewer update", c.Do("PATCH", p, map[string]any{"name": "x"}, caio...), 403)
	expect("owner update", c.Do("PATCH", p, map[string]any{"name": "lamp 2"}, ana...), 200)
	if r := c.Do("POST", p+"/publish", nil, ana...); r.Status != 200 || r.Str("status") != "published" {
		t.Errorf("owner publish: %d %s", r.Status, r.Raw)
	}

	// admin is an MFA role: with a password only, root has no role at all.
	expect("admin without MFA", c.Do("PATCH", p, map[string]any{"name": "x"}, root...), 403)
	expect("admin API without MFA", c.Do("GET", "/admin/accounts?email=ana@example.com", nil, root...), 403)
	if me := c.Do("GET", "/auth/me", nil, root...); strings.Contains(string(me.Raw), `"admin"`) {
		t.Errorf("admin role in a password-only session: %s", me.Raw)
	}

	r = c.Do("POST", "/auth/mfa/totp", nil, root...)
	secret := r.Str("secret")
	r = c.Do("POST", "/auth/mfa/totp/confirm", map[string]any{"setup_token": r.Str("setup_token"), "code": identitytest.TOTPCode(t, secret, k.Clock.Now())}, root...)
	expect("enable TOTP", r, 200)
	k.Clock.Advance(30 * time.Second)

	r = c.Do("POST", "/auth/login", map[string]any{"email": "root@example.com", "password": pw, "mode": "token"})
	if r.Status != 401 || r.Code() != "MFA_REQUIRED" {
		t.Fatalf("login with TOTP on: %d %s", r.Status, r.Raw)
	}
	r = c.Do("POST", "/auth/login/mfa", map[string]any{"challenge": r.Str("challenge"), "code": identitytest.TOTPCode(t, secret, k.Clock.Now())})
	expect("login/mfa", r, 200)
	rootMFA := []string{"Authorization", "Bearer " + r.Str("access_token")}

	expect("admin update", c.Do("PATCH", p, map[string]any{"name": "by admin"}, rootMFA...), 200)
	expect("admin API", c.Do("GET", "/admin/accounts?email=caio@example.com", nil, rootMFA...), 200)
	expect("promote viewer", c.Do("POST", "/admin/accounts/"+ids["caio"]+"/roles", map[string]any{"role": "editor"}, rootMFA...), 200)
	expect("promoted viewer creates", c.Do("POST", "/products", map[string]any{"name": "desk"}, caio...), 201)
	expect("admin delete", c.Do("DELETE", p, nil, rootMFA...), 204)
}
