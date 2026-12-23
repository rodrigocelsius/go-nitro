package billing

import (
	"regexp"
	"strings"
	"time"

	"github.com/rodrigocelsius/go-nitro/modules/billing/v3/domain"
	nitro "github.com/rodrigocelsius/go-nitro/v3"
)

var ownerParamRE = regexp.MustCompile(`^[A-Za-z0-9._:@-]{1,128}$`)

// MountAdmin registers the operators' routes under prefix (e.g.
// "/admin/billing"), all behind AuthorizeWith(PermAdmin):
//
//	GET  /customers              ?status=&after=&limit=
//	GET  /customers/:owner       the owner's summary
//	PUT  /customers/:owner/spend-limit  {amount}
//	POST /customers/:owner/credits      {amount, reason, expires_at}   (sudo)
//	POST /customers/:owner/charges      {description, amount}          (sudo)
//	POST /customers/:owner/invoice-now
//	GET  /invoices               ?owner=&status=&before=&limit=
//	GET  /invoices/:id           ?format=html
//	POST /invoices/:id/mark-paid {reference}                           (sudo)
//	POST /invoices/:id/void      {uncollectible}                       (sudo)
//	POST /invoices/:id/refund    {amount}                              (sudo)
//	GET  /coupons                POST /coupons {...}                   (sudo)
//	POST /round                  runs the billing round now
//
// Money actions run the Sudo middlewares and are audited with ActorOf.
// MountAdmin panics without AuthorizeWith.
func (b *Billing) MountAdmin(app *nitro.App, prefix string, opts ...MountOption) {
	o := mountOptions{actor: func(*nitro.Ctx) string { return "admin" }}
	for _, fn := range opts {
		fn(&o)
	}
	if o.authorize == nil {
		panic("billing: MountAdmin needs billing.AuthorizeWith")
	}
	g := app.Group(cleanPrefix(prefix), o.mws...)
	a := func(h nitro.Handler) nitro.Handler {
		return o.guard(PermAdmin, func(c *nitro.Ctx) error {
			c.SetHeader("Cache-Control", "no-store")
			return h(c)
		})
	}
	sudo := func(h func(*nitro.Ctx, string) error) nitro.Handler {
		return a(func(c *nitro.Ctx) error {
			for _, mw := range o.sudo {
				if err := mw(c); err != nil {
					return err
				}
			}
			return h(c, clip(o.actor(c), 200))
		})
	}
	g.Get("/customers", a(b.aCustomers))
	g.Get("/customers/:owner", a(b.aCustomer))
	g.Put("/customers/:owner/spend-limit", a(b.aSpendLimit))
	g.Put("/customers/:owner/status", sudo(b.aSetStatus))
	g.Post("/customers/:owner/credits", sudo(b.aCredit))
	g.Post("/customers/:owner/charges", sudo(b.aCharge))
	g.Post("/customers/:owner/invoice-now", a(b.aInvoiceNow))
	g.Get("/invoices", a(b.aInvoices))
	g.Get("/invoices/:id", a(b.aInvoice))
	g.Post("/invoices/:id/mark-paid", sudo(b.aMarkPaid))
	g.Post("/invoices/:id/void", sudo(b.aVoid))
	g.Post("/invoices/:id/refund", sudo(b.aRefund))
	g.Get("/coupons", a(b.aCoupons))
	g.Post("/coupons", sudo(b.aCreateCoupon))
	g.Post("/round", a(b.aRound))
}

func ownerParam(c *nitro.Ctx) (string, error) {
	o := param(c, "owner")
	if !ownerParamRE.MatchString(o) {
		return "", ErrNotFound
	}
	return o, nil
}

func (b *Billing) aCustomers(c *nitro.Ctx) error {
	after := strings.Clone(c.Query("after"))
	list, err := b.Customers(c.Context(), strings.Clone(c.Query("status")), after, c.QueryIntDefault("limit", 50))
	if err != nil {
		return err
	}
	next := ""
	if len(list) > 0 {
		next = list[len(list)-1].ID
	}
	return c.OK(nitro.Map{"customers": list, "next": next})
}

func (b *Billing) aCustomer(c *nitro.Ctx) error {
	owner, err := ownerParam(c)
	if err != nil {
		return err
	}
	s, err := b.Summary(c.Context(), owner)
	if err != nil {
		return err
	}
	if s.Customer == nil {
		return ErrNotFound
	}
	return c.OK(s)
}

func (b *Billing) aSpendLimit(c *nitro.Ctx) error {
	owner, err := ownerParam(c)
	if err != nil {
		return err
	}
	var in struct {
		Amount int64 `json:"amount"`
	}
	if err := bind(c, &in); err != nil {
		return err
	}
	cu, err := b.SetSpendLimit(c.Context(), owner, in.Amount)
	if err != nil {
		return err
	}
	return c.OK(nitro.Map{"customer": cu})
}

func (b *Billing) aSetStatus(c *nitro.Ctx, actor string) error {
	owner, err := ownerParam(c)
	if err != nil {
		return err
	}
	var in struct {
		Status string `json:"status"`
	}
	if err := bind(c, &in); err != nil {
		return err
	}
	cu, err := b.SetCustomerStatus(c.Context(), owner, in.Status, actor)
	if err != nil {
		return err
	}
	return c.OK(nitro.Map{"customer": cu})
}

func (b *Billing) aCredit(c *nitro.Ctx, actor string) error {
	owner, err := ownerParam(c)
	if err != nil {
		return err
	}
	var in struct {
		Amount    int64      `json:"amount"`
		Reason    string     `json:"reason"`
		ExpiresAt *time.Time `json:"expires_at"`
	}
	if err := bind(c, &in); err != nil {
		return err
	}
	cr, err := b.GrantCredit(c.Context(), owner, in.Amount, in.Reason, in.ExpiresAt, actor)
	if err != nil {
		return err
	}
	return c.Created(nitro.Map{"credit": cr})
}

func (b *Billing) aCharge(c *nitro.Ctx, actor string) error {
	owner, err := ownerParam(c)
	if err != nil {
		return err
	}
	var in struct {
		Description string `json:"description"`
		Amount      int64  `json:"amount"`
	}
	if err := bind(c, &in); err != nil {
		return err
	}
	ch, err := b.AddCharge(c.Context(), owner, ChargeInput{Description: in.Description, Amount: in.Amount, Actor: actor})
	if err != nil {
		return err
	}
	return c.Created(nitro.Map{"charge": ch})
}

func (b *Billing) aInvoiceNow(c *nitro.Ctx) error {
	owner, err := ownerParam(c)
	if err != nil {
		return err
	}
	inv, err := b.InvoiceNow(c.Context(), owner)
	if err != nil {
		return err
	}
	return c.Created(nitro.Map{"invoice": inv})
}

func (b *Billing) aInvoices(c *nitro.Ctx) error {
	owner := strings.Clone(c.Query("owner"))
	if owner != "" && !ownerParamRE.MatchString(owner) {
		return domain.Invalid("bad owner")
	}
	before := strings.Clone(c.Query("before"))
	if before != "" && !idRE.MatchString(before) {
		return domain.Invalid("bad cursor")
	}
	list, err := b.Invoices(c.Context(), owner, strings.Clone(c.Query("status")), before, c.QueryIntDefault("limit", 20))
	if err != nil {
		return err
	}
	next := ""
	if len(list) > 0 {
		next = list[len(list)-1].ID
	}
	return c.OK(nitro.Map{"invoices": list, "next": next})
}

func (b *Billing) aInvoice(c *nitro.Ctx) error {
	id, err := idParam(c)
	if err != nil {
		return err
	}
	inv, err := b.Invoice(c.Context(), "", id)
	if err != nil {
		return err
	}
	if c.Query("format") == "html" {
		return b.renderInvoice(c, inv)
	}
	return c.OK(nitro.Map{"invoice": inv})
}

func (b *Billing) aMarkPaid(c *nitro.Ctx, actor string) error {
	id, err := idParam(c)
	if err != nil {
		return err
	}
	var in struct {
		Reference string `json:"reference"`
	}
	if err := bind(c, &in); err != nil {
		return err
	}
	inv, err := b.MarkPaid(c.Context(), id, in.Reference, actor)
	if err != nil {
		return err
	}
	return c.OK(nitro.Map{"invoice": inv})
}

func (b *Billing) aVoid(c *nitro.Ctx, actor string) error {
	id, err := idParam(c)
	if err != nil {
		return err
	}
	var in struct {
		Uncollectible bool `json:"uncollectible"`
	}
	if err := bind(c, &in); err != nil {
		return err
	}
	inv, err := b.Void(c.Context(), id, in.Uncollectible, actor)
	if err != nil {
		return err
	}
	return c.OK(nitro.Map{"invoice": inv})
}

func (b *Billing) aRefund(c *nitro.Ctx, actor string) error {
	id, err := idParam(c)
	if err != nil {
		return err
	}
	var in struct {
		Amount int64 `json:"amount"`
	}
	if err := bind(c, &in); err != nil {
		return err
	}
	inv, err := b.Refund(c.Context(), id, in.Amount, actor)
	if err != nil {
		return err
	}
	return c.OK(nitro.Map{"invoice": inv})
}

func (b *Billing) aCoupons(c *nitro.Ctx) error {
	list, err := b.Coupons(c.Context())
	if err != nil {
		return err
	}
	return c.OK(nitro.Map{"coupons": list})
}

func (b *Billing) aCreateCoupon(c *nitro.Ctx, actor string) error {
	var in Coupon
	if err := bind(c, &in); err != nil {
		return err
	}
	cp, err := b.CreateCoupon(c.Context(), in, actor)
	if err != nil {
		return err
	}
	return c.Created(nitro.Map{"coupon": cp})
}

func (b *Billing) aRound(c *nitro.Ctx) error {
	res, err := b.RunRound(c.Context())
	if err != nil {
		return err
	}
	return c.OK(res)
}
