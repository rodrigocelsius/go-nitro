package authz_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/rodrigocelsius/go-nitro/core/v3/domain"
	"github.com/rodrigocelsius/go-nitro/modules/identity/v3/authz"
	nitro "github.com/rodrigocelsius/go-nitro/v3"
)

// fakeAuth stands for any JWT middleware: it fills c.Claims() from headers.
func fakeAuth(c *nitro.Ctx) error {
	u := c.Header("X-User")
	if u == "" {
		return nil
	}
	var rs []string
	if r := c.Header("X-Roles"); r != "" {
		rs = strings.Split(strings.Clone(r), ",")
	}
	c.Set("claims", &domain.Claims{UserID: strings.Clone(u), Roles: rs, TenantID: strings.Clone(c.Header("X-Tenant"))})
	if amr := c.Header("X-AMR"); amr != "" {
		c.Set("amr", strings.Split(strings.Clone(amr), ","))
	}
	return nil
}

func as(tc *nitro.TestClient, user, roles string) *nitro.TestClient {
	return tc.WithHeader("X-User", user).WithHeader("X-Roles", roles)
}

func ok(c *nitro.Ctx) error { return c.OK(nitro.Map{"ok": true}) }

func TestMiddlewares(t *testing.T) {
	az := newAZ(t, authz.BypassRoles("super_admin"))
	app := nitro.New(nitro.Config{DisableDefaults: true})
	app.Use(az.Middleware())
	app.Use(fakeAuth)
	app.Get("/export", ok, authz.Can("reports.export"))
	app.Get("/any", ok, authz.CanAny("orders.refund", "products.*"))
	app.Get("/all", ok, authz.CanAll("products.read", "orders.read"))
	app.Get("/mfa", ok, authz.RequireMFA())
	app.Get("/undeclared", ok, authz.Can("products.sell"))
	app.Get("/me", func(c *nitro.Ctx) error {
		s, err := authz.From(c)
		if err != nil {
			return err
		}
		return c.OK(nitro.Map{"id": s.ID, "permissions": s.Permissions()})
	})
	tc := nitro.NewTestClient(app)

	for _, c := range []struct {
		path, roles string
		want        int
	}{
		{"/export", "", 401}, {"/export", "manager", 403}, {"/export", "admin", 200}, {"/export", "super_admin", 200},
		{"/any", "viewer", 403}, {"/any", "manager", 200},
		{"/all", "viewer", 403}, {"/all", "seller", 200}, {"/all", "viewer,seller", 200},
		{"/mfa", "admin", 403}, {"/mfa", "super_admin", 200},
		{"/undeclared", "admin", 500},
	} {
		client := tc
		if c.roles != "" {
			client = as(tc, "u1", c.roles)
		}
		if r := client.Get(t, c.path); r.StatusCode() != c.want {
			t.Errorf("%s as %q = %d %s, want %d", c.path, c.roles, r.StatusCode(), r.Body(), c.want)
		}
	}
	if r := as(tc, "u1", "admin").WithHeader("X-AMR", "pwd,otp").Get(t, "/mfa"); r.StatusCode() != 200 {
		t.Fatalf("mfa session: %d", r.StatusCode())
	}
	r := as(tc, "u1", "admin").Get(t, "/mfa")
	var body map[string]string
	_ = json.Unmarshal(r.Body(), &body)
	if body["code"] != "MFA_REQUIRED" {
		t.Fatalf("mfa body %s", r.Body())
	}
	r = as(tc, "u9", "viewer").Get(t, "/me")
	if r.StatusCode() != 200 || !strings.Contains(string(r.Body()), `"permissions":["products.read"]`) {
		t.Fatalf("/me %s", r.Body())
	}
}

func TestNotInstalledFailsClosed(t *testing.T) {
	app := nitro.New(nitro.Config{DisableDefaults: true})
	app.Use(fakeAuth)
	app.Get("/x", ok, authz.Can("products.read"))
	if r := as(nitro.NewTestClient(app), "u1", "admin").Get(t, "/x"); r.StatusCode() != 500 {
		t.Fatalf("without an Authorizer = %d", r.StatusCode())
	}
	authz.SetDefault(newAZ(t))
	defer authz.SetDefault(nil)
	if r := as(nitro.NewTestClient(app), "u1", "admin").Get(t, "/x"); r.StatusCode() != 200 {
		t.Fatalf("with SetDefault = %d", r.StatusCode())
	}
}

type Item struct {
	nitro.Model
	Name    string `json:"name"`
	OwnerID string `json:"owner_id"`
	Status  string `json:"status"`
}

func TestResourceGuard(t *testing.T) {
	az := newAZ(t, authz.BypassRoles("super_admin"))
	authz.Policy(az, []string{"products.update", "products.delete"}, func(_ context.Context, s *authz.Subject, it *Item) bool {
		return s.Can("products.update") && (it.OwnerID == s.ID || s.HasRole("manager"))
	})
	repo := nitro.NewMemoryRepo[Item]()
	app := nitro.New(nitro.Config{DisableDefaults: true})
	app.Use(az.Middleware())
	app.Use(fakeAuth)
	app.Resource("/items", &Item{}, nitro.AdaptRepo(repo), &nitro.ResourceConfig{
		NoCache:    true,
		Middleware: []nitro.Handler{authz.ResourceGuard("products")},
		BeforeCreate: func(ctx context.Context, e any) error {
			s, err := authz.FromContext(ctx)
			if err != nil {
				return err
			}
			e.(*Item).OwnerID = s.ID
			return nil
		},
		BeforeUpdate: func(ctx context.Context, e any) error { return authz.AuthorizeContext(ctx, "products.update", e) },
		Commands: nitro.Commands(
			nitro.Cmd("publish", func(ctx context.Context, id string) (*Item, error) {
				it, err := repo.FindByID(ctx, id)
				if err != nil {
					return nil, err
				}
				it.Status = "published"
				return it, repo.Update(ctx, it)
			}),
			nitro.Cmd("archive", func(ctx context.Context, in struct {
				Before string `json:"before"`
			}) (*Item, error) {
				return &Item{Status: "archived"}, nil
			}),
		),
	})
	tc := nitro.NewTestClient(app)
	seller, other := as(tc, "u1", "seller"), as(tc, "u2", "seller")

	r := seller.PostJSON(t, "/items", map[string]any{"name": "lamp"})
	if r.StatusCode() != 201 {
		t.Fatalf("create: %d %s", r.StatusCode(), r.Body())
	}
	var created Item
	_ = json.Unmarshal(r.Body(), &created)
	if created.OwnerID != "u1" {
		t.Fatalf("owner = %q", created.OwnerID)
	}
	id := created.ID.String()

	for _, c := range []struct {
		name   string
		client *nitro.TestClient
		do     func(*nitro.TestClient) int
		want   int
	}{
		{"list as viewer", as(tc, "v", "viewer"), func(c *nitro.TestClient) int { return c.Get(t, "/items").StatusCode() }, 200},
		{"get as viewer", as(tc, "v", "viewer"), func(c *nitro.TestClient) int { return c.Get(t, "/items/"+id).StatusCode() }, 200},
		{"anonymous", tc, func(c *nitro.TestClient) int { return c.Get(t, "/items").StatusCode() }, 401},
		{"create as viewer", as(tc, "v", "viewer"), func(c *nitro.TestClient) int {
			return c.PostJSON(t, "/items", map[string]any{"name": "x"}).StatusCode()
		}, 403},
		{"update own", seller, func(c *nitro.TestClient) int {
			return c.PatchJSON(t, "/items/"+id, map[string]any{"name": "lamp 2"}).StatusCode()
		}, 200},
		{"update others (policy)", other, func(c *nitro.TestClient) int {
			return c.PatchJSON(t, "/items/"+id, map[string]any{"name": "mine"}).StatusCode()
		}, 403},
		{"update as manager", as(tc, "m", "manager"), func(c *nitro.TestClient) int {
			return c.PatchJSON(t, "/items/"+id, map[string]any{"name": "lamp 3"}).StatusCode()
		}, 200},
		{"delete as seller", seller, func(c *nitro.TestClient) int { return c.Delete(t, "/items/"+id).StatusCode() }, 403},
		{"publish as seller", seller, func(c *nitro.TestClient) int { return c.Post(t, "/items/"+id+"/publish", "").StatusCode() }, 403},
		{"publish as manager", as(tc, "m", "manager"), func(c *nitro.TestClient) int { return c.Post(t, "/items/"+id+"/publish", "").StatusCode() }, 200},
		{"archive as seller (collection command)", seller, func(c *nitro.TestClient) int { return c.PostJSON(t, "/items/archive", map[string]any{}).StatusCode() }, 403},
		{"archive as manager", as(tc, "m", "manager"), func(c *nitro.TestClient) int { return c.PostJSON(t, "/items/archive", map[string]any{}).StatusCode() }, 201},
		{"delete as super_admin", as(tc, "r", "super_admin"), func(c *nitro.TestClient) int { return c.Delete(t, "/items/"+id).StatusCode() }, 204},
	} {
		if got := c.do(c.client); got != c.want {
			t.Errorf("%s = %d, want %d", c.name, got, c.want)
		}
	}
	it, err := repo.FindByID(context.Background(), id)
	if err == nil && it.Name == "mine" {
		t.Fatal("policy did not block the write")
	}
}
