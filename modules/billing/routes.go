package billing

import (
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"time"

	"github.com/rodrigocelsius/go-nitro/modules/billing/v3/domain"
	nitro "github.com/rodrigocelsius/go-nitro/v3"
)

// Permissions checked through AuthorizeWith. With identity, declare them in
// the app's catalog: authz.Resource("billing", "read", "manage", "admin").
const (
	PermRead   = "billing.read"
	PermManage = "billing.manage"
	PermAdmin  = "billing.admin"
)

// MountOption tunes Mount and MountAdmin.
type MountOption func(*mountOptions)

type mountOptions struct {
	authorize func(c *nitro.Ctx, perm string) error
	mws       []nitro.Handler
	sudo      []nitro.Handler
	customer  func(c *nitro.Ctx) (CustomerInput, error)
	actor     func(c *nitro.Ctx) string
}

// AuthorizeWith checks a permission (PermRead, PermManage, PermAdmin) for
// the request; return an error to refuse. Required by MountAdmin; without
// it Mount lets every signed-in member of the owner read and manage. With
// identity:
//
//	billing.AuthorizeWith(func(c *nitro.Ctx, perm string) error { return authz.Authorize(c, perm, nil) })
func AuthorizeWith(fn func(c *nitro.Ctx, perm string) error) MountOption {
	return func(o *mountOptions) { o.authorize = fn }
}

// Use runs mws (authentication) before every route.
func Use(mws ...nitro.Handler) MountOption {
	return func(o *mountOptions) { o.mws = append(o.mws, mws...) }
}

// Sudo runs mws before the admin's money actions (credits, charges,
// coupons, mark paid, void, refund): with identity, id.RequireSudo().
func Sudo(mws ...nitro.Handler) MountOption {
	return func(o *mountOptions) { o.sudo = append(o.sudo, mws...) }
}

// CustomerOf fills a new customer's name and e-mail from the session when
// a subscription creates it.
func CustomerOf(fn func(c *nitro.Ctx) (CustomerInput, error)) MountOption {
	return func(o *mountOptions) { o.customer = fn }
}

// ActorOf names the administrator in audit events (default "admin").
func ActorOf(fn func(c *nitro.Ctx) string) MountOption {
	return func(o *mountOptions) { o.actor = fn }
}

func cleanPrefix(p string) string {
	p = "/" + strings.Trim(p, "/")
	if p == "/" {
		return ""
	}
	return p
}

func (o *mountOptions) guard(perm string, h nitro.Handler) nitro.Handler {
	return func(c *nitro.Ctx) error {
		if o.authorize != nil {
			if err := o.authorize(c, perm); err != nil {
				return err
			}
		}
		return h(c)
	}
}

// bind decodes a JSON body of up to 64 KiB (an empty body is {}).
func bind(c *nitro.Ctx, v any) error {
	body := c.Body()
	if len(body) > 64<<10 {
		return domain.Invalid("body larger than 64 KiB")
	}
	if len(body) == 0 {
		return nil
	}
	if err := json.Unmarshal(body, v); err != nil {
		return domain.Invalid("malformed request body")
	}
	return nil
}

var idRE = regexp.MustCompile(`^[a-z]{3}_[0-9a-f]{12,64}$`)

// param copies a path parameter out of the request's reused buffers.
func param(c *nitro.Ctx, name string) string { return strings.Clone(c.Param(name)) }

func idParam(c *nitro.Ctx) (string, error) {
	id := param(c, "id")
	if !idRE.MatchString(id) {
		return "", ErrNotFound
	}
	return id, nil
}

// Mount registers the owner's billing under prefix (e.g. "/billing"),
// besides the provider webhooks (MountWebhooks):
//
//	GET  /plans                       the catalog with prices (public)
//	GET  /                            plan, status, period so far, credit, open invoices, next invoice
//	PUT  /customer                    {name, email, tax_id}
//	POST /subscription  ?preview=true {plan, interval, coupon, seats}: subscribe or change plan
//	POST /subscription/cancel         {at_period_end}: default true
//	POST /subscription/resume
//	POST /coupon                      {code}
//	POST /payment-method              {success_url, cancel_url} → {url}
//	GET  /invoices      ?status=&before=&limit=
//	GET  /invoices/:id  ?format=html
//	POST /invoices/:id/pay            → {url}
//	GET  /usage         ?from=&to=    (RFC 3339; default the current period)
//
// The owner comes from WithOwnerOf only: another owner's invoice answers
// 404. Mount panics without WithOwnerOf.
func (b *Billing) Mount(app *nitro.App, prefix string, opts ...MountOption) {
	var o mountOptions
	for _, fn := range opts {
		fn(&o)
	}
	if b.ownerOf == nil {
		panic("billing: Mount needs billing.WithOwnerOf")
	}
	prefix = cleanPrefix(prefix)
	app.Group(prefix).Get("/plans", b.hPlans)
	b.MountWebhooks(app, prefix)

	g := app.Group(prefix, o.mws...)
	read := func(h func(*nitro.Ctx, string) error) nitro.Handler { return o.guard(PermRead, b.withOwner(h)) }
	manage := func(h func(*nitro.Ctx, string) error) nitro.Handler { return o.guard(PermManage, b.withOwner(h)) }
	g.Get("/", read(b.hSummary))
	g.Get("/invoices", read(b.hInvoices))
	g.Get("/invoices/:id", read(b.hInvoice))
	g.Get("/usage", read(b.hUsage))
	g.Put("/customer", manage(b.hCustomer))
	g.Post("/subscription", manage(func(c *nitro.Ctx, owner string) error { return b.hSubscribe(c, owner, o.customer) }))
	g.Post("/subscription/cancel", manage(b.hCancel))
	g.Post("/subscription/resume", manage(b.hResume))
	g.Post("/coupon", manage(b.hCoupon))
	g.Post("/payment-method", manage(b.hPaymentMethod))
	g.Post("/invoices/:id/pay", manage(b.hPay))
}

func (b *Billing) withOwner(h func(*nitro.Ctx, string) error) nitro.Handler {
	return func(c *nitro.Ctx) error {
		owner, err := b.ownerFrom(c)
		if err != nil {
			return err
		}
		c.SetHeader("Cache-Control", "no-store")
		return h(c, owner)
	}
}

// PlanView is a plan as the catalog route shows it.
type PlanView struct {
	Name      string      `json:"name"`
	Title     string      `json:"title"`
	Default   bool        `json:"default,omitempty"`
	TrialDays int         `json:"trial_days,omitempty"`
	Features  []string    `json:"features"`
	Limits    Limits      `json:"limits"`
	Prices    []PriceView `json:"prices"`
	Meters    []MeterView `json:"meters,omitempty"`
}

// PriceView is a recurring price.
type PriceView struct {
	Interval  Interval `json:"interval"`
	Currency  Currency `json:"currency"`
	Amount    int64    `json:"amount"`
	Formatted string   `json:"formatted"`
}

// MeterView is a metered price.
type MeterView struct {
	Meter         string `json:"meter"`
	Unit          string `json:"unit"`
	IncludedUnits int64  `json:"included_units,omitempty"`
	// UnitMicros per currency.
	UnitMicros map[Currency]int64 `json:"unit_micros"`
}

// Catalog is the plans as shown to customers, by rank.
func (b *Billing) Catalog() []PlanView {
	out := []PlanView{}
	for _, p := range b.Plans().All() {
		v := PlanView{Name: p.Name, Title: p.Title, Default: p.Default, TrialDays: p.TrialDays,
			Features: append([]string{}, p.Features...), Limits: Limits{}, Prices: []PriceView{}}
		for k, n := range p.Limits {
			v.Limits[k] = n
		}
		for _, iv := range []Interval{Month, Year} {
			for cur, amount := range p.Recurring[iv] {
				v.Prices = append(v.Prices, PriceView{iv, cur, amount, domain.Format(cur, amount)})
			}
		}
		for _, m := range p.Meters {
			um := map[Currency]int64{}
			for k, n := range m.UnitMicros {
				um[k] = n
			}
			v.Meters = append(v.Meters, MeterView{m.Meter, m.Unit, m.IncludedUnits, um})
		}
		out = append(out, v)
	}
	return out
}

func (b *Billing) hPlans(c *nitro.Ctx) error {
	c.SetHeader("Cache-Control", "public, max-age=60")
	return c.OK(nitro.Map{"plans": b.Catalog()})
}

func (b *Billing) hSummary(c *nitro.Ctx, owner string) error {
	s, err := b.Summary(c.Context(), owner)
	if err != nil {
		return err
	}
	return c.OK(s)
}

func (b *Billing) hCustomer(c *nitro.Ctx, owner string) error {
	var in struct {
		Name  string `json:"name"`
		Email string `json:"email"`
		TaxID string `json:"tax_id"`
	}
	if err := bind(c, &in); err != nil {
		return err
	}
	cu, err := b.EnsureCustomer(c.Context(), owner, CustomerInput{Name: in.Name, Email: in.Email, TaxID: in.TaxID})
	if err != nil {
		return err
	}
	return c.OK(nitro.Map{"customer": cu})
}

func (b *Billing) hSubscribe(c *nitro.Ctx, owner string, info func(*nitro.Ctx) (CustomerInput, error)) error {
	var in struct {
		Plan     string   `json:"plan"`
		Interval Interval `json:"interval"`
		Coupon   string   `json:"coupon"`
		Seats    int64    `json:"seats"`
	}
	if err := bind(c, &in); err != nil {
		return err
	}
	if in.Interval == "" {
		in.Interval = Month
	}
	if in.Seats < 0 || in.Seats > 100_000 {
		return domain.Invalid("seats is 1 to 100000")
	}
	opts := []SubscribeOption{Seats(in.Seats)}
	if in.Coupon != "" {
		opts = append(opts, WithCoupon(in.Coupon))
	}
	preview := c.QueryBool("preview")
	if preview {
		opts = append(opts, Preview())
	}
	ctx := c.Context()
	if _, err := b.store.CustomerByOwner(ctx, owner); err != nil {
		if !errors.Is(err, ErrNotFound) {
			return err
		}
		var ci CustomerInput
		if info != nil {
			if ci, err = info(c); err != nil {
				return err
			}
		}
		if _, err := b.EnsureCustomer(ctx, owner, ci); err != nil {
			return err
		}
	}
	var ch *Change
	_, err := b.Subscription(ctx, owner)
	switch {
	case err == nil:
		ch, err = b.ChangePlan(ctx, owner, in.Plan, in.Interval, opts...)
	case errors.Is(err, ErrNotFound):
		ch, err = b.Subscribe(ctx, owner, in.Plan, in.Interval, opts...)
	}
	if err != nil {
		return err
	}
	if preview {
		return c.OK(ch)
	}
	return c.Created(ch)
}

func (b *Billing) hCancel(c *nitro.Ctx, owner string) error {
	var in struct {
		AtPeriodEnd *bool `json:"at_period_end"`
	}
	if err := bind(c, &in); err != nil {
		return err
	}
	now := in.AtPeriodEnd != nil && !*in.AtPeriodEnd
	sub, err := b.Cancel(c.Context(), owner, now)
	if err != nil {
		return err
	}
	return c.OK(nitro.Map{"subscription": sub})
}

func (b *Billing) hResume(c *nitro.Ctx, owner string) error {
	sub, err := b.Resume(c.Context(), owner)
	if err != nil {
		return err
	}
	return c.OK(nitro.Map{"subscription": sub})
}

func (b *Billing) hCoupon(c *nitro.Ctx, owner string) error {
	var in struct {
		Code string `json:"code"`
	}
	if err := bind(c, &in); err != nil {
		return err
	}
	sub, err := b.ApplyCoupon(c.Context(), owner, in.Code)
	if err != nil {
		return err
	}
	return c.OK(nitro.Map{"subscription": sub})
}

func (b *Billing) hPaymentMethod(c *nitro.Ctx, owner string) error {
	var in struct {
		SuccessURL string `json:"success_url"`
		CancelURL  string `json:"cancel_url"`
	}
	if err := bind(c, &in); err != nil {
		return err
	}
	if in.SuccessURL == "" {
		if b.cfg.AppURL == "" {
			return domain.Invalid("success_url is required")
		}
		in.SuccessURL = b.cfg.AppURL
	}
	u, err := b.PaymentSetupURL(c.Context(), owner, in.SuccessURL, in.CancelURL)
	if err != nil {
		return err
	}
	return c.OK(nitro.Map{"url": u})
}

func (b *Billing) hInvoices(c *nitro.Ctx, owner string) error {
	status := c.Query("status")
	switch status {
	case "", InvoiceOpen, InvoicePaid, InvoiceVoid, InvoiceUncollectible:
	default:
		return domain.Invalid("status is open, paid, void or uncollectible")
	}
	before := strings.Clone(c.Query("before"))
	if before != "" && !idRE.MatchString(before) {
		return domain.Invalid("bad cursor")
	}
	list, err := b.Invoices(c.Context(), owner, status, before, c.QueryIntDefault("limit", 20))
	if err != nil {
		return err
	}
	next := ""
	if len(list) > 0 {
		next = list[len(list)-1].ID
	}
	return c.OK(nitro.Map{"invoices": list, "next": next})
}

func (b *Billing) hInvoice(c *nitro.Ctx, owner string) error {
	id, err := idParam(c)
	if err != nil {
		return err
	}
	inv, err := b.Invoice(c.Context(), owner, id)
	if err != nil {
		return err
	}
	if c.Query("format") == "html" {
		return b.renderInvoice(c, inv)
	}
	return c.OK(nitro.Map{"invoice": inv})
}

func (b *Billing) hPay(c *nitro.Ctx, owner string) error {
	id, err := idParam(c)
	if err != nil {
		return err
	}
	u, err := b.PayURL(c.Context(), owner, id)
	if err != nil {
		return err
	}
	return c.OK(nitro.Map{"url": u})
}

func (b *Billing) hUsage(c *nitro.Ctx, owner string) error {
	var from, to time.Time
	if f, t := c.Query("from"), c.Query("to"); f != "" || t != "" {
		var e1, e2 error
		from, e1 = time.Parse(time.RFC3339, f)
		to, e2 = time.Parse(time.RFC3339, t)
		if e1 != nil || e2 != nil || !to.After(from) || to.Sub(from) > 400*24*time.Hour {
			return domain.Invalid("from and to are RFC 3339 times, to after from, at most 400 days apart")
		}
	}
	u, err := b.Usage(c.Context(), owner, from, to)
	if err != nil {
		return err
	}
	if m := c.Query("meter"); m != "" {
		u = Usage{strings.Clone(m): u[m]}
	}
	return c.OK(nitro.Map{"usage": u})
}
