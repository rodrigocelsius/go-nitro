package billing

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/rodrigocelsius/go-nitro/modules/billing/v3/domain"
)

// CustomerInput creates or updates the customer of an owner.
type CustomerInput struct {
	Name  string
	Email string
	TaxID string
	// Currency at creation (default Config.Currency); fixed afterwards.
	Currency string
	// Provider by name (default: the first configured).
	Provider string
}

// EnsureCustomer returns the owner's customer, creating it or updating its
// name, e-mail and tax id. The currency cannot change.
func (b *Billing) EnsureCustomer(ctx context.Context, ownerID string, in CustomerInput) (*Customer, error) {
	var out *Customer
	err := b.inTx(ctx, func(ctx context.Context) error {
		c, err := b.store.CustomerByOwner(ctx, ownerID)
		switch {
		case err == nil:
			if in.Currency != "" {
				if cur, cerr := domain.ParseCurrency(in.Currency); cerr != nil || cur != c.Currency {
					return ErrConflict.With("the customer pays in " + string(c.Currency))
				}
			}
			changed := false
			for _, f := range []struct {
				dst *string
				v   string
			}{{&c.Name, in.Name}, {&c.Email, in.Email}, {&c.TaxID, in.TaxID}} {
				if f.v != "" && *f.dst != f.v {
					*f.dst, changed = f.v, true
				}
			}
			if err := domain.ValidateCustomer(*c); err != nil {
				return err
			}
			out = c
			if !changed {
				return nil
			}
			return b.store.UpdateCustomer(ctx, c)
		case !errors.Is(err, ErrNotFound):
			return err
		}
		cur := b.cfg.currency
		if in.Currency != "" {
			if cur, err = domain.ParseCurrency(in.Currency); err != nil {
				return err
			}
		}
		prov := in.Provider
		if prov != "" {
			if _, ok := b.providers[prov]; !ok {
				return domain.Invalid("unknown provider " + prov)
			}
		} else if b.provider != nil {
			prov = b.provider.Name()
		}
		c = &Customer{ID: newID("cus"), OwnerID: ownerID, Name: strings.TrimSpace(in.Name), Email: strings.TrimSpace(in.Email),
			TaxID: strings.TrimSpace(in.TaxID), Currency: cur, Status: CustomerActive, Provider: prov, CreatedAt: b.clock()}
		if err := domain.ValidateCustomer(*c); err != nil {
			return err
		}
		out = c
		return b.store.CreateCustomer(ctx, c)
	})
	return out, err
}

// Customer is the owner's customer (ErrNotFound when it has none).
func (b *Billing) Customer(ctx context.Context, ownerID string) (*Customer, error) {
	return b.store.CustomerByOwner(ctx, ownerID)
}

// Customers lists customers (status "" = all), after a cursor.
func (b *Billing) Customers(ctx context.Context, status, after string, limit int) ([]*Customer, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	return b.store.Customers(ctx, status, after, limit)
}

// SetSpendLimit caps a period's usage in minor units (0 removes the cap):
// customer.spend_limit_reached goes out once per period when reached.
func (b *Billing) SetSpendLimit(ctx context.Context, ownerID string, amount int64) (*Customer, error) {
	var c *Customer
	err := b.inTx(ctx, func(ctx context.Context) error {
		var err error
		if c, err = b.store.CustomerByOwner(ctx, ownerID); err != nil {
			return err
		}
		c.SpendLimit = amount
		if err := domain.ValidateCustomer(*c); err != nil {
			return err
		}
		return b.store.UpdateCustomer(ctx, c)
	})
	return c, err
}

// SetCustomerStatus changes an owner's standing by hand (active, past_due or
// suspended): an operator suspends a customer outside dunning or lifts a
// suspension. It emits customer.status_changed and an audit event by actor;
// the current status is a no-op.
func (b *Billing) SetCustomerStatus(ctx context.Context, ownerID, status, actor string) (*Customer, error) {
	switch status {
	case domain.CustomerActive, domain.CustomerPastDue, domain.CustomerSuspended:
	default:
		return nil, domain.Invalid("status is active, past_due or suspended")
	}
	var c *Customer
	err := b.inTx(ctx, func(ctx context.Context) error {
		var err error
		if c, err = b.store.CustomerByOwner(ctx, ownerID); err != nil {
			return err
		}
		prev := c.Status
		if prev == status {
			return nil
		}
		if err := b.setStatus(ctx, c, status); err != nil {
			return err
		}
		return b.audit(ctx, c, actor, "customer.status_set", map[string]any{"status": status, "previous_status": prev})
	})
	return c, err
}

// PaymentSetupURL is the provider page where the customer saves a payment
// method; it comes back to successURL or cancelURL (absolute URLs under
// Config.AppURL when set).
func (b *Billing) PaymentSetupURL(ctx context.Context, ownerID, successURL, cancelURL string) (string, error) {
	c, err := b.store.CustomerByOwner(ctx, ownerID)
	if err != nil {
		return "", err
	}
	for _, u := range []string{successURL, cancelURL} {
		if !b.allowedReturn(u) {
			if b.cfg.AppURL == "" {
				return "", domain.Invalid("set BILLING_APP_URL: return URLs must be under the app's URL")
			}
			return "", domain.Invalid("return URLs must be under the app's URL (BILLING_APP_URL)")
		}
	}
	p := b.providerOf(c)
	if p == nil {
		return "", ErrNoPaymentMethod.With("no payment provider is configured")
	}
	if err := b.ensureProviderCustomer(ctx, c, p); err != nil {
		return "", err
	}
	return p.SetupURL(ctx, *c, successURL, cancelURL)
}

// allowedReturn keeps provider redirects on the app (no open redirect).
func (b *Billing) allowedReturn(u string) bool {
	if u == "" {
		return true
	}
	if b.cfg.AppURL == "" {
		// Without BILLING_APP_URL there is nothing to keep the redirect on:
		// only development accepts any URL (no open redirect in production).
		return b.cfg.Development && (strings.HasPrefix(u, "https://") || strings.HasPrefix(u, "http://"))
	}
	return u == b.cfg.AppURL || strings.HasPrefix(u, b.cfg.AppURL+"/") || strings.HasPrefix(u, b.cfg.AppURL+"?")
}

func (b *Billing) ensureProviderCustomer(ctx context.Context, c *Customer, p Provider) error {
	if c.ProviderID != "" && c.Provider == p.Name() {
		return nil
	}
	id, err := p.EnsureCustomer(ctx, *c)
	if err != nil {
		b.log.Warn("billing: provider customer", "provider", p.Name(), "err", err)
		return ErrProviderUnavailable
	}
	c.Provider, c.ProviderID = p.Name(), id
	return b.store.UpdateCustomer(ctx, c)
}

// setStatus moves the customer to status and emits the change.
func (b *Billing) setStatus(ctx context.Context, c *Customer, status string) error {
	if c.Status == status {
		return nil
	}
	prev := c.Status
	c.Status = status
	if err := b.store.UpdateCustomer(ctx, c); err != nil {
		return err
	}
	return b.emit(ctx, EventCustomerStatus, c, map[string]string{"status": status, "previous_status": prev})
}

// Summary is a customer's billing at a glance.
type Summary struct {
	Customer     *Customer     `json:"customer"`
	Plan         string        `json:"plan"`
	Subscription *Subscription `json:"subscription,omitempty"`
	// Spent is the current period so far (recurring and usage).
	Spent int64 `json:"spent"`
	Usage Usage `json:"usage"`
	// Credit is the unexpired credit balance.
	Credit       int64      `json:"credit"`
	OpenInvoices []*Invoice `json:"open_invoices"`
	// Upcoming previews the invoice at the period's end.
	Upcoming *Invoice `json:"upcoming,omitempty"`
}

// Summary is the owner's plan, subscription, period so far, credit and
// unpaid invoices.
func (b *Billing) Summary(ctx context.Context, ownerID string) (*Summary, error) {
	if err := b.sync(ctx); err != nil {
		return nil, err
	}
	out := &Summary{Usage: Usage{}, OpenInvoices: []*Invoice{}}
	if d := b.Plans().Default(); d != nil {
		out.Plan = d.Name
	}
	c, err := b.store.CustomerByOwner(ctx, ownerID)
	if errors.Is(err, ErrNotFound) {
		return out, nil
	} else if err != nil {
		return nil, err
	}
	out.Customer = c
	sub, err := b.store.CurrentSubscription(ctx, c.ID)
	switch {
	case err == nil:
		out.Subscription, out.Plan = sub, sub.Plan
		prices, err := b.priceMap(ctx)
		if err != nil {
			return nil, err
		}
		if out.Usage, err = b.store.UsageBetween(ctx, c.ID, sub.PeriodStart, sub.PeriodEnd); err != nil {
			return nil, err
		}
		if out.Spent, err = domain.PeriodAmount(*sub, prices, out.Usage); err != nil {
			return nil, err
		}
		if out.Upcoming, err = b.upcoming(ctx, c, sub, prices, out.Usage); err != nil {
			return nil, err
		}
	case !errors.Is(err, ErrNotFound):
		return nil, err
	}
	credits, err := b.store.Credits(ctx, c.ID)
	if err != nil {
		return nil, err
	}
	now := b.clock()
	for _, cr := range credits {
		if cr.ExpiresAt == nil || now.Before(*cr.ExpiresAt) {
			out.Credit += cr.Remaining
		}
	}
	if out.OpenInvoices, err = b.store.Invoices(ctx, c.ID, InvoiceOpen, "", 100); err != nil {
		return nil, err
	}
	return out, nil
}

// upcoming builds (without storing) the invoice the period's end will issue.
func (b *Billing) upcoming(ctx context.Context, c *Customer, sub *Subscription, prices map[string]Price, usage Usage) (*Invoice, error) {
	charges, err := b.store.PendingCharges(ctx, c.ID)
	if err != nil {
		return nil, err
	}
	credits, err := b.store.Credits(ctx, c.ID)
	if err != nil {
		return nil, err
	}
	coupon, err := b.couponOf(ctx, sub)
	if err != nil {
		return nil, err
	}
	inv, _, _, err := domain.BuildInvoice(domain.Draft{Customer: *c, Subscription: sub, Prices: prices, Usage: usage,
		Charges: deref(charges), Coupon: coupon, Credits: deref(credits), PeriodStart: sub.PeriodStart, PeriodEnd: sub.PeriodEnd, Now: sub.PeriodEnd})
	if err != nil {
		return nil, err
	}
	inv.DueAt = sub.PeriodEnd.AddDate(0, 0, b.cfg.DueDays)
	return &inv, nil
}

func deref[T any](list []*T) []T {
	out := make([]T, len(list))
	for i, p := range list {
		out[i] = *p
	}
	return out
}

func (b *Billing) couponOf(ctx context.Context, sub *Subscription) (*Coupon, error) {
	if sub == nil || sub.CouponID == "" {
		return nil, nil
	}
	cp, err := b.store.Coupon(ctx, sub.CouponID)
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	return cp, err
}

// cachedStatus is a short-lived copy of an owner's plan and status
// (entitlements).
type cachedStatus struct {
	status *Status
	until  time.Time
}

func (b *Billing) invalidate(ownerID string) {
	b.cacheMu.Lock()
	delete(b.cache, ownerID)
	b.cacheMu.Unlock()
}
