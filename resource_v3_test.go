package nitro

import (
	"context"
	"errors"
	"strings"
	"testing"
)

type v3Order struct {
	Model
	Name    string `json:"name" blinq:"index"`
	OwnerID string `json:"owner_id"`
}

type v3Part struct {
	Model
	Name string `json:"name" blinq:"index"`
}

func v3App() *App { return New(Config{DisableDefaults: true, Env: EnvDevelopment}) }

// One *ResourceConfig given to two Resources: neither the caller's value nor
// the second Resource may carry the cache prefix or filters of the first.
func TestResource_SharedConfigIsNotMutated(t *testing.T) {
	app := v3App()
	app.SetCache(MemoryCache(100))
	app.SetDefaultResourceMiddleware(func(c *Ctx) error { return nil })
	cfg := &ResourceConfig{}
	app.Resource(&v3Order{}, NewMemoryRepo[v3Order](), cfg)
	app.Resource(&v3Part{}, NewMemoryRepo[v3Part](), cfg)
	if cfg.CacheBustPattern != "" || cfg.Cache != nil || cfg.NoCache || cfg.Filterable != nil || cfg.Middleware != nil {
		t.Fatalf("caller's config changed: %+v", cfg)
	}
	tc := NewTestClient(app)
	tc.AssertStatus(t, tc.Post(t, "/v3_orders", `{"name":"SECRET"}`), 201)
	tc.Get(t, "/v3_orders") // caches the list
	if r := tc.Get(t, "/v3_parts"); strings.Contains(string(r.Body()), "SECRET") {
		t.Fatalf("/v3_parts answered the cached orders: %s", r.Body())
	}
}

// Roles guard collection commands too (they used to run for anyone).
func TestCommand_RolesOnCollection(t *testing.T) {
	run := func(roles ...string) (int, bool) {
		app, ran := v3App(), false
		cfg := &ResourceConfig{Public: true, Commands: Commands(
			Cmd("purge", func(context.Context) (Map, error) { ran = true; return Map{}, nil }).Roles("admin"))}
		if roles != nil {
			cfg.Middleware = []Handler{func(c *Ctx) error { c.Set("roles", roles); return nil }}
		}
		app.Resource(&v3Order{}, NewMemoryRepo[v3Order](), cfg)
		return NewTestClient(app).Post(t, "/v3_orders/purge", `{}`).StatusCode(), ran
	}
	if code, ran := run(); ran || (code != 401 && code != 403) {
		t.Errorf("anonymous: status %d, ran %v", code, ran)
	}
	if code, ran := run("viewer"); ran || code != 403 {
		t.Errorf("viewer: status %d, ran %v", code, ran)
	}
	if code, ran := run("admin"); !ran || code != 201 {
		t.Errorf("admin: status %d, ran %v", code, ran)
	}
}

func TestResource_BadBusinessFuncsAreConfigErrors(t *testing.T) {
	ok := func(context.Context) (Map, error) { return nil, nil }
	for name, cfg := range map[string]*ResourceConfig{
		"no ctx":             {Commands: Commands(Cmd("x", func(id string) error { return nil }))},
		"no error":           {Commands: Commands(Cmd("x", func(context.Context) Map { return nil }))},
		"nil func":           {Commands: Commands(Cmd("x", nil))},
		"empty name":         {Commands: Commands(Cmd("", ok))},
		"When on collection": {Commands: Commands(Cmd("x", ok).When(func(*v3Order) bool { return true }))},
		"When not bool":      {Commands: Commands(Cmd("x", ok).When(func(*v3Order) string { return "" }))},
		"query without page": {Queries: Queries(Q("x", ok))},
		"nil rule":           {Rules: Rules[v3Order](nil)},
	} {
		app := v3App()
		cfg.Public = true
		app.Resource(&v3Order{}, NewMemoryRepo[v3Order](), cfg)
		if app.Err() == nil {
			t.Errorf("%s: no configuration error", name)
		}
	}
}

func TestTypedHooks(t *testing.T) {
	app := v3App()
	var saved []string
	app.Resource(&v3Order{}, NewMemoryRepo[v3Order](), &ResourceConfig{
		Public:      true,
		BeforeWrite: On(func(_ context.Context, o *v3Order) error { o.Name = strings.ToUpper(o.Name); return nil }),
		BeforeCreate: On(func(ctx context.Context, o *v3Order) error {
			c, _ := RequestFrom(ctx)
			o.OwnerID = c.Header("X-User")
			return nil
		}),
		AfterCommit: OnSaved(func(_ context.Context, action string, o *v3Order) { saved = append(saved, action+":"+o.Name) }),
		OwnerCheck:  Owner(func(c *Ctx, o *v3Order) bool { return o.OwnerID == c.Header("X-User") }),
	})
	ana, bia := NewTestClient(app).WithHeader("X-User", "ana"), NewTestClient(app).WithHeader("X-User", "bia")
	r := ana.Post(t, "/v3_orders", `{"id":"01900000-0000-7000-8000-000000000001","name":"desk"}`)
	ana.AssertStatus(t, r, 201)
	body := string(r.Body())
	if !strings.Contains(body, `"DESK"`) {
		t.Fatalf("BeforeWrite did not run: %s", body)
	}
	id := body[strings.Index(body, `"id":"`)+6:][:36]
	ana.AssertStatus(t, ana.Get(t, "/v3_orders/"+id), 200)
	bia.AssertStatus(t, bia.Get(t, "/v3_orders/"+id), 404)
	bia.AssertStatus(t, bia.Delete(t, "/v3_orders/"+id), 404)
	if r := ana.Delete(t, "/v3_orders/"+id); r.StatusCode() >= 300 {
		t.Fatalf("owner delete: %d", r.StatusCode())
	}
	if strings.Join(saved, ",") != "create:DESK" {
		t.Fatalf("OnSaved calls: %v", saved)
	}
	if err := On(func(context.Context, *v3Part) error { return nil })(context.Background(), &v3Order{}); err == nil {
		t.Fatal("a hook of another model must fail")
	}
}

type downRepo struct{ *MemoryRepository[v3Order] }

func (downRepo) FindByID(context.Context, any) (*v3Order, error) { return nil, errors.New("db down") }

// A database failure while loading the entity is a 500, not "not found".
func TestCommand_RepositoryFailureIsNot404(t *testing.T) {
	app := v3App()
	app.Resource("/v3_orders", &v3Order{}, AdaptRepo[v3Order](downRepo{NewMemoryRepo[v3Order]()}), &ResourceConfig{Public: true,
		Commands: Commands(Cmd("close", func(context.Context, string) (Map, error) { return Map{}, nil }))})
	tc := NewTestClient(app)
	tc.AssertStatus(t, tc.Post(t, "/v3_orders/x/close", `{}`), 500)
}
