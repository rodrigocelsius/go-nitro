package main

import (
	"encoding/json"
	"strings"
	"sync"

	"github.com/rodrigocelsius/go-nitro/modules/billing/v3"
	"github.com/rodrigocelsius/go-nitro/modules/identity/v3"
	nitro "github.com/rodrigocelsius/go-nitro/v3"
)

// Plans: free has one project; pro (R$ 49,00 a month, 14 days of trial)
// has unlimited projects and the export feature.
var Plans = billing.Define(
	billing.Plan("free", billing.Default(), billing.Limits{"projects": 1}),
	billing.Plan("pro", billing.Monthly("BRL", 49_00), billing.Trial(14),
		billing.Features("export"), billing.Limits{"projects": -1}),
)

// New builds billing with the catalog; the owner is the signed-in account.
func New(cfg billing.Config, opts ...billing.Option) (*billing.Billing, error) {
	cfg.Owner = billing.OwnerAccount
	return billing.New(cfg, append([]billing.Option{billing.WithPlans(Plans), billing.WithOwnerOf(owner)}, opts...)...)
}

func owner(c *nitro.Ctx) (string, error) {
	p := identity.PrincipalFrom(c)
	if p == nil || p.AccountID == "" {
		return "", billing.ErrUnauthenticated
	}
	return p.AccountID, nil
}

// Projects is the app's own data: names per account.
type Projects struct {
	mu   sync.Mutex
	byOw map[string][]string
}

func NewProjects() *Projects { return &Projects{byOw: map[string][]string{}} }

func (p *Projects) count(c *nitro.Ctx) (int64, error) {
	o, err := owner(c)
	if err != nil {
		return 0, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return int64(len(p.byOw[o])), nil
}

// Routes mounts identity at /auth, billing at /billing (plans, subscription,
// invoices, payment) and the app's routes:
//
//	POST /projects  — within the plan's "projects" limit
//	GET  /export    — only on plans with "export"
func Routes(app *nitro.App, id *identity.Identity, b *billing.Billing, projects *Projects) {
	id.Mount(app, "/auth")
	auth := id.Middleware()
	b.Mount(app, "/billing", billing.Use(auth), billing.CustomerOf(func(c *nitro.Ctx) (billing.CustomerInput, error) {
		p := identity.PrincipalFrom(c)
		if p == nil {
			return billing.CustomerInput{}, billing.ErrUnauthenticated
		}
		return billing.CustomerInput{Name: p.Email, Email: p.Email}, nil
	}))

	app.Post("/projects", func(c *nitro.Ctx) error {
		o, err := owner(c)
		if err != nil {
			return err
		}
		var in struct {
			Name string `json:"name"`
		}
		if json.Unmarshal(c.Body(), &in) != nil || strings.TrimSpace(in.Name) == "" || len(in.Name) > 100 {
			return nitro.BadRequest("name (up to 100 characters) is required")
		}
		projects.mu.Lock()
		projects.byOw[o] = append(projects.byOw[o], strings.TrimSpace(in.Name))
		n := len(projects.byOw[o])
		projects.mu.Unlock()
		return c.Created(nitro.Map{"projects": n})
	}, auth, b.RequireActive(), b.Within("projects", projects.count))

	app.Get("/export", func(c *nitro.Ctx) error {
		o, err := owner(c)
		if err != nil {
			return err
		}
		projects.mu.Lock()
		defer projects.mu.Unlock()
		return c.OK(nitro.Map{"projects": append([]string{}, projects.byOw[o]...)})
	}, auth, b.Require("export"))
}
