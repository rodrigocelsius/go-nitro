package billing

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/rodrigocelsius/go-nitro/modules/billing/v3/domain"
	nitrodomain "github.com/rodrigocelsius/go-nitro/core/v3/domain"
)

// claimFor is how long a collection holds an invoice.
const claimFor = 10 * time.Minute

// closePeriod invoices a subscription's ended period and moves it to the
// next one, applies a pending change, or ends it.
func (b *Billing) closePeriod(ctx context.Context, subID string) (bool, error) {
	prices, err := b.priceMap(ctx)
	if err != nil {
		return false, err
	}
	closed := false
	err = b.inTx(ctx, func(ctx context.Context) error {
		sub, err := b.store.Subscription(ctx, subID)
		if err != nil {
			return err
		}
		now := b.clock()
		if sub.Status == SubCanceled || sub.PeriodEnd.After(now) {
			return nil // another round closed it
		}
		c, err := b.store.Customer(ctx, sub.CustomerID)
		if err != nil {
			return err
		}
		usage, err := b.store.UsageBetween(ctx, c.ID, sub.PeriodStart, sub.PeriodEnd)
		if err != nil {
			return err
		}
		coupon, err := b.couponOf(ctx, sub)
		if err != nil {
			return err
		}
		inv, err := b.issue(ctx, c, sub, prices, usage, coupon, sub.PeriodStart, sub.PeriodEnd)
		if err != nil {
			return err
		}
		if coupon != nil && inv.Discount > 0 {
			sub.CouponPeriods++
		}
		event := ""
		switch {
		case sub.CancelAtPeriodEnd:
			sub.Status, event = SubCanceled, EventSubscriptionCanceled
		case sub.PendingPlan != "":
			pd, ok := b.Plans().Get(sub.PendingPlan)
			if !ok {
				return fmt.Errorf("billing: pending plan %s is not in the catalog", sub.PendingPlan)
			}
			items, _, err := b.items(ctx, c, pd, sub.PendingInterval, firstQuantity(sub.Items))
			if err != nil {
				return err
			}
			sub.Plan, sub.Interval, sub.Items, sub.Anchor = pd.Name, sub.PendingInterval, items, sub.PeriodEnd
			sub.PendingPlan, sub.PendingInterval = "", ""
			sub.PeriodStart, sub.PeriodEnd = sub.PeriodEnd, domain.AddPeriod(sub.PeriodEnd, sub.Interval, 1)
			sub.Status, event = SubActive, EventSubscriptionChanged
		default:
			sub.PeriodStart, sub.PeriodEnd = domain.NextPeriod(sub.Anchor, sub.PeriodEnd, sub.Interval)
			if sub.Status == SubTrialing {
				sub.Status, event = SubActive, EventSubscriptionChanged
			}
		}
		if err := b.store.UpdateSubscription(ctx, sub); err != nil {
			return err
		}
		closed = true
		if event != "" {
			return b.emit(ctx, event, c, map[string]any{"subscription": sub})
		}
		return nil
	})
	if errors.Is(err, ErrConflict) {
		return false, nil // the period was invoiced by a concurrent close
	}
	return closed, err
}

func firstQuantity(items []Item) int64 {
	if len(items) > 0 {
		return items[0].Quantity
	}
	return 1
}

// issue builds, stores and finalizes an invoice with the customer's
// pending charges and credits, inside the caller's transaction.
func (b *Billing) issue(ctx context.Context, c *Customer, sub *Subscription, prices map[string]Price, usage Usage, coupon *Coupon, from, to time.Time) (*Invoice, error) {
	charges, err := b.store.PendingCharges(ctx, c.ID)
	if err != nil {
		return nil, err
	}
	credits, err := b.store.Credits(ctx, c.ID)
	if err != nil {
		return nil, err
	}
	now := b.clock()
	inv, spent, balance, err := domain.BuildInvoice(domain.Draft{Customer: *c, Subscription: sub, Prices: prices, Usage: usage,
		Charges: deref(charges), Coupon: coupon, Credits: deref(credits), PeriodStart: from, PeriodEnd: to, Now: now})
	if err != nil {
		return nil, err
	}
	seq, err := b.store.NextInvoiceSeq(ctx, b.cfg.InvoicePrefix, now.Year())
	if err != nil {
		return nil, err
	}
	inv.ID, inv.Number = newID("inv"), domain.InvoiceNumber(b.cfg.InvoicePrefix, now.Year(), seq)
	inv.DueAt = now.AddDate(0, 0, b.cfg.DueDays)
	if inv.Total == 0 {
		inv.Status, inv.PaidAt = InvoicePaid, &now
	} else {
		inv.Status, inv.NextAttemptAt = InvoiceOpen, &now
	}
	if err := b.store.CreateInvoice(ctx, &inv); err != nil {
		return nil, err
	}
	if balance > 0 {
		// More was credited back than charged: the rest stays as credit.
		if err := b.store.AddCredit(ctx, &Credit{ID: newID("cre"), CustomerID: c.ID, Currency: c.Currency, Amount: balance,
			Remaining: balance, Reason: "Balance of invoice " + inv.Number, CreatedAt: now}); err != nil {
			return nil, err
		}
	}
	ids := make([]string, len(charges))
	for i, ch := range charges {
		ids[i] = ch.ID
	}
	if err := b.store.BillCharges(ctx, ids, inv.ID); err != nil {
		return nil, err
	}
	for _, cr := range credits {
		if use := spent[cr.ID]; use > 0 {
			cr.Remaining -= use
			if err := b.store.UpdateCredit(ctx, cr); err != nil {
				return nil, err
			}
		}
	}
	if err := b.emit(ctx, EventInvoiceFinalized, c, map[string]any{"invoice": inv}); err != nil {
		return nil, err
	}
	countAfterCommit(ctx, "billing.invoices.issued", 1, "currency", string(inv.Currency))
	if inv.Status == InvoicePaid {
		return &inv, b.emit(ctx, EventInvoicePaid, c, map[string]any{"invoice": inv})
	}
	return &inv, nil
}

// InvoiceNow issues an invoice now with the owner's pending charges (an
// add-on, a setup fee) and tries to collect it.
func (b *Billing) InvoiceNow(ctx context.Context, ownerID string) (*Invoice, error) {
	var inv *Invoice
	err := b.inTx(ctx, func(ctx context.Context) error {
		if err := b.store.LockOwner(ctx, ownerID); err != nil {
			return err
		}
		c, err := b.store.CustomerByOwner(ctx, ownerID)
		if err != nil {
			return err
		}
		pending, err := b.store.PendingCharges(ctx, c.ID)
		if err != nil {
			return err
		}
		if len(pending) == 0 {
			return ErrState.With("no pending charges")
		}
		now := b.clock()
		inv, err = b.issue(ctx, c, nil, nil, nil, nil, now, now)
		return err
	})
	if err != nil || inv.Status != InvoiceOpen {
		return inv, err
	}
	if _, err := b.collect(ctx, inv.ID); err != nil {
		return inv, err
	}
	return b.store.Invoice(ctx, inv.ID)
}

// Collection outcomes.
const (
	outcomePaid      = "paid"
	outcomePending   = "pending"
	outcomeFailed    = "failed"
	outcomeSuspended = "suspended"
	outcomeSkipped   = "skipped"
)

// collect claims an open invoice and tries to charge it once.
func (b *Billing) collect(ctx context.Context, id string) (out string, err error) {
	ctx, sp := span(ctx, "collect")
	sp.SetAttribute("billing.invoice_id", id)
	defer func() {
		r := out
		if err != nil {
			r = "error"
		}
		sp.SetAttribute("billing.result", r)
		sp.End()
		if r != outcomeSkipped {
			nitrodomain.DefaultMeter().Counter("billing.charges").Add(1, "result", r)
		}
	}()
	return b.collectOnce(ctx, id)
}

func (b *Billing) collectOnce(ctx context.Context, id string) (string, error) {
	now := b.clock()
	ok, err := b.store.ClaimInvoice(ctx, id, now, now.Add(claimFor))
	if err != nil || !ok {
		return outcomeSkipped, err
	}
	inv, err := b.store.Invoice(ctx, id)
	if err != nil {
		return "", err
	}
	c, err := b.store.Customer(ctx, inv.CustomerID)
	if err != nil {
		return "", err
	}
	p := b.providerOf(c)
	if p == nil {
		// No provider: the invoice waits for MarkPaid; check daily.
		next := now.AddDate(0, 0, 1)
		inv.NextAttemptAt = &next
		return outcomePending, b.store.UpdateInvoice(ctx, inv, InvoiceOpen)
	}
	if err := b.ensureProviderCustomer(ctx, c, p); err != nil {
		next := now.Add(time.Hour)
		inv.NextAttemptAt = &next
		return outcomePending, b.store.UpdateInvoice(ctx, inv, InvoiceOpen)
	}
	res, err := p.Charge(ctx, *c, *inv)
	if err != nil {
		// An outage is not a declined payment: retry the same attempt (same
		// idempotency key) in an hour, without dunning.
		b.log.Warn("billing: charge", "provider", p.Name(), "invoice", inv.Number, "err", err)
		next := now.Add(time.Hour)
		inv.NextAttemptAt = &next
		if err := b.store.UpdateInvoice(ctx, inv, InvoiceOpen); err != nil && !errors.Is(err, ErrState) {
			return "", err
		}
		return outcomePending, nil
	}
	var out string
	err = b.inTx(ctx, func(ctx context.Context) error {
		cur, err := b.store.Invoice(ctx, inv.ID)
		if err != nil {
			return err
		}
		if cur.Status != InvoiceOpen {
			out = cur.Status // a webhook or an operator settled it meanwhile
			return nil
		}
		if res.Ref != "" {
			cur.ProviderRef = res.Ref
		}
		if res.URL != "" {
			cur.PaymentURL = res.URL
		}
		cust, err := b.store.Customer(ctx, c.ID)
		if err != nil {
			return err
		}
		switch res.Status {
		case ChargePaid:
			out = outcomePaid
			return b.markPaid(ctx, cust, cur)
		case ChargePending:
			out = outcomePending
			next := b.clock().AddDate(0, 0, 1)
			cur.NextAttemptAt = &next
			return b.store.UpdateInvoice(ctx, cur, InvoiceOpen)
		}
		final, err := b.markFailed(ctx, cust, cur, res.Error)
		out = outcomeFailed
		if final {
			out = outcomeSuspended
		}
		return err
	})
	return out, err
}

func (b *Billing) markPaid(ctx context.Context, c *Customer, inv *Invoice) error {
	now := b.clock()
	inv.Status, inv.PaidAt, inv.NextAttemptAt, inv.LastError = InvoicePaid, &now, nil, ""
	if err := b.store.UpdateInvoice(ctx, inv, InvoiceOpen); err != nil {
		return err
	}
	if err := b.emit(ctx, EventInvoicePaid, c, map[string]any{"invoice": inv}); err != nil {
		return err
	}
	countAfterCommit(ctx, "billing.revenue", inv.Total, "currency", string(inv.Currency))
	return b.reinstateIfClear(ctx, c)
}

// reinstateIfClear makes a past-due or suspended customer active once no
// unpaid invoice is left.
func (b *Billing) reinstateIfClear(ctx context.Context, c *Customer) error {
	if c.Status == CustomerActive {
		return nil
	}
	open, err := b.store.Invoices(ctx, c.ID, InvoiceOpen, "", 1)
	if err != nil || len(open) > 0 {
		return err
	}
	return b.setStatus(ctx, c, CustomerActive)
}

// markFailed records a failed attempt and schedules the retry; after the
// last the customer is suspended. Reports whether it was the last.
func (b *Billing) markFailed(ctx context.Context, c *Customer, inv *Invoice, reason string) (bool, error) {
	inv.Attempts++
	inv.LastError = clip(reason, 300)
	next, final := domain.NextAttempt(b.cfg.retryDays, inv.Attempts, b.clock())
	if final {
		inv.NextAttemptAt = nil
	} else {
		inv.NextAttemptAt = &next
	}
	if err := b.store.UpdateInvoice(ctx, inv, InvoiceOpen); err != nil {
		return final, err
	}
	if err := b.emit(ctx, EventInvoicePaymentFailed, c, map[string]any{"invoice": inv, "final": final}); err != nil {
		return final, err
	}
	status := CustomerPastDue
	if final {
		status = CustomerSuspended
	}
	return final, b.setStatus(ctx, c, status)
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

// HandleWebhook verifies and applies a provider notification: once per
// event id, only for an open invoice, and only when the amount and
// currency paid match the invoice.
func (b *Billing) HandleWebhook(ctx context.Context, provider string, r WebhookRequest) error {
	p, ok := b.providers[provider]
	if !ok {
		return ErrNotFound
	}
	ev, err := p.Webhook(ctx, r)
	if err != nil {
		return err
	}
	if ev.Kind == WebhookIgnore {
		return nil
	}
	return b.inTx(ctx, func(ctx context.Context) error {
		if ev.ID != "" {
			first, err := b.store.SeenProviderEvent(ctx, provider, ev.ID, b.clock())
			if err != nil || !first {
				return err // a replay is acknowledged and ignored
			}
		}
		var inv *Invoice
		var err error
		if ev.InvoiceID != "" {
			inv, err = b.store.Invoice(ctx, ev.InvoiceID)
		} else if ev.Ref != "" {
			inv, err = b.store.InvoiceByRef(ctx, ev.Ref)
		} else {
			return nil
		}
		if errors.Is(err, ErrNotFound) {
			return nil
		} else if err != nil {
			return err
		}
		if inv.Status != InvoiceOpen {
			return nil
		}
		c, err := b.store.Customer(ctx, inv.CustomerID)
		if err != nil {
			return err
		}
		if c.Provider != provider {
			b.log.Warn("billing: webhook from another provider than the customer's", "provider", provider, "invoice", inv.Number)
			return nil
		}
		if ev.Ref != "" {
			if inv.ProviderRef != "" && inv.ProviderRef != ev.Ref && ev.InvoiceID == "" {
				return nil
			}
			inv.ProviderRef = ev.Ref
		}
		if ev.Kind == WebhookPaid {
			if ev.Amount != inv.Total || (ev.Currency != "" && ev.Currency != inv.Currency) {
				b.log.Warn("billing: paid amount does not match the invoice", "invoice", inv.Number,
					"paid", ev.Amount, "currency", ev.Currency, "total", inv.Total)
				return b.audit(ctx, c, "provider:"+provider, "payment.mismatch",
					map[string]any{"invoice_id": inv.ID, "amount": ev.Amount, "currency": ev.Currency})
			}
			return b.markPaid(ctx, c, inv)
		}
		_, err = b.markFailed(ctx, c, inv, ev.Error)
		return err
	})
}

// Invoices lists the owner's invoices, newest first ("" owner = all).
func (b *Billing) Invoices(ctx context.Context, ownerID, status, before string, limit int) ([]*Invoice, error) {
	id := ""
	if ownerID != "" {
		c, err := b.store.CustomerByOwner(ctx, ownerID)
		if errors.Is(err, ErrNotFound) {
			return []*Invoice{}, nil
		} else if err != nil {
			return nil, err
		}
		id = c.ID
	}
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	return b.store.Invoices(ctx, id, status, before, limit)
}

// Invoice is one of the owner's invoices ("" owner = any).
func (b *Billing) Invoice(ctx context.Context, ownerID, id string) (*Invoice, error) {
	inv, err := b.store.Invoice(ctx, id)
	if err != nil || ownerID == "" {
		return inv, err
	}
	c, err := b.store.CustomerByOwner(ctx, ownerID)
	if err != nil || c.ID != inv.CustomerID {
		return nil, ErrNotFound
	}
	return inv, nil
}

// Collect charges an open invoice of the owner now with the saved payment
// method, instead of waiting for the next retry: the "pay now" button.
// It answers the invoice as it ends up (paid, or still open with
// LastError). An invoice already being charged is ErrState; at most one
// attempt a minute per invoice.
func (b *Billing) Collect(ctx context.Context, ownerID, id string) (*Invoice, error) {
	inv, err := b.Invoice(ctx, ownerID, id)
	if err != nil {
		return nil, err
	}
	if inv.Status != InvoiceOpen {
		return nil, ErrState.With("the invoice is " + inv.Status)
	}
	now := b.clock()
	if !b.collectAllowed(id, now) {
		return nil, ErrTooManyAttempts
	}
	if inv.NextAttemptAt != nil && inv.NextAttemptAt.After(now) {
		if !inv.NextAttemptAt.After(now.Add(claimFor)) {
			// Moved forward by a claim: a round is charging it.
			return nil, ErrState.With("a payment of this invoice is in progress")
		}
		inv.NextAttemptAt = &now
		if err := b.store.UpdateInvoice(ctx, inv, InvoiceOpen); err != nil {
			return nil, err
		}
	}
	out, err := b.collect(ctx, id)
	if err != nil {
		return nil, err
	}
	if out == outcomeSkipped {
		return nil, ErrState.With("a payment of this invoice is in progress")
	}
	b.notify()
	return b.store.Invoice(ctx, id)
}

// collectAllowed lets one Collect a minute per invoice (in this process).
func (b *Billing) collectAllowed(id string, now time.Time) bool {
	b.couponMu.Lock()
	defer b.couponMu.Unlock()
	if b.collectAt == nil {
		b.collectAt = map[string]time.Time{}
	}
	if last, ok := b.collectAt[id]; ok && now.Sub(last) < time.Minute {
		return false
	}
	for k, t := range b.collectAt {
		if now.Sub(t) >= time.Minute {
			delete(b.collectAt, k)
		}
	}
	b.collectAt[id] = now
	return true
}

// PayURL is a page where the owner pays an open invoice now (PIX, boleto,
// checkout); with a saved card the provider charges at once.
func (b *Billing) PayURL(ctx context.Context, ownerID, id string) (string, error) {
	inv, err := b.Invoice(ctx, ownerID, id)
	if err != nil {
		return "", err
	}
	if inv.Status != InvoiceOpen {
		return "", ErrState.With("the invoice is " + inv.Status)
	}
	c, err := b.store.Customer(ctx, inv.CustomerID)
	if err != nil {
		return "", err
	}
	p := b.providerOf(c)
	if p == nil {
		return "", ErrNoPaymentMethod.With("no payment provider is configured")
	}
	if err := b.ensureProviderCustomer(ctx, c, p); err != nil {
		return "", err
	}
	u, err := p.PaymentURL(ctx, *c, *inv)
	if err != nil {
		b.log.Warn("billing: payment URL", "provider", p.Name(), "invoice", inv.Number, "err", err)
		return "", ErrProviderUnavailable
	}
	if u != "" && u != inv.PaymentURL {
		inv.PaymentURL = u
		if err := b.store.UpdateInvoice(ctx, inv, InvoiceOpen); err != nil && !errors.Is(err, ErrState) {
			return "", err
		}
	}
	return u, nil
}

// MarkPaid records a payment received outside the provider (a transfer, a
// PIX to the company's key). actor is audited.
func (b *Billing) MarkPaid(ctx context.Context, id, reference, actor string) (*Invoice, error) {
	var inv *Invoice
	err := b.inTx(ctx, func(ctx context.Context) error {
		var err error
		if inv, err = b.store.Invoice(ctx, id); err != nil {
			return err
		}
		if inv.Status != InvoiceOpen && inv.Status != InvoiceUncollectible {
			return ErrState.With("the invoice is " + inv.Status)
		}
		c, err := b.store.Customer(ctx, inv.CustomerID)
		if err != nil {
			return err
		}
		if reference = strings.TrimSpace(reference); reference != "" {
			inv.ProviderRef = clip(reference, 200)
		}
		from := inv.Status
		now := b.clock()
		inv.Status, inv.PaidAt, inv.NextAttemptAt, inv.LastError = InvoicePaid, &now, nil, ""
		if err := b.store.UpdateInvoice(ctx, inv, from); err != nil {
			return err
		}
		if err := b.emit(ctx, EventInvoicePaid, c, map[string]any{"invoice": inv}); err != nil {
			return err
		}
		if err := b.audit(ctx, c, actor, "invoice.marked_paid", map[string]any{"invoice_id": inv.ID, "reference": reference}); err != nil {
			return err
		}
		return b.reinstateIfClear(ctx, c)
	})
	return inv, err
}

// Void cancels an open invoice (no longer owed); uncollectible writes it
// off. actor is audited.
func (b *Billing) Void(ctx context.Context, id string, uncollectible bool, actor string) (*Invoice, error) {
	var inv *Invoice
	err := b.inTx(ctx, func(ctx context.Context) error {
		var err error
		if inv, err = b.store.Invoice(ctx, id); err != nil {
			return err
		}
		if inv.Status != InvoiceOpen {
			return ErrState.With("the invoice is " + inv.Status)
		}
		inv.Status, inv.NextAttemptAt = InvoiceVoid, nil
		if uncollectible {
			inv.Status = InvoiceUncollectible
		}
		if err := b.store.UpdateInvoice(ctx, inv, InvoiceOpen); err != nil {
			return err
		}
		c, err := b.store.Customer(ctx, inv.CustomerID)
		if err != nil {
			return err
		}
		if err := b.emit(ctx, EventInvoiceVoided, c, map[string]any{"invoice": inv}); err != nil {
			return err
		}
		if err := b.audit(ctx, c, actor, "invoice.voided", map[string]any{"invoice_id": inv.ID, "uncollectible": uncollectible}); err != nil {
			return err
		}
		return b.reinstateIfClear(ctx, c)
	})
	return inv, err
}

// Refund returns amount (minor units; 0 = all that is left) of a paid
// invoice through its provider. actor is audited.
func (b *Billing) Refund(ctx context.Context, id string, amount int64, actor string) (*Invoice, error) {
	inv, err := b.store.Invoice(ctx, id)
	if err != nil {
		return nil, err
	}
	if inv.Status != InvoicePaid {
		return nil, ErrState.With("only paid invoices are refunded")
	}
	left := inv.Total - inv.Refunded
	if amount == 0 {
		amount = left
	}
	if amount <= 0 || amount > left {
		return nil, domain.Invalid(fmt.Sprintf("the refund is 1 to %d", left))
	}
	c, err := b.store.Customer(ctx, inv.CustomerID)
	if err != nil {
		return nil, err
	}
	if inv.ProviderRef != "" {
		p := b.providerOf(c)
		if p == nil {
			return nil, ErrNoPaymentMethod.With("no payment provider is configured")
		}
		if err := p.Refund(ctx, *c, *inv, amount); err != nil {
			b.log.Warn("billing: refund", "provider", p.Name(), "invoice", inv.Number, "err", err)
			return nil, ErrProviderUnavailable
		}
	}
	err = b.inTx(ctx, func(ctx context.Context) error {
		cur, err := b.store.Invoice(ctx, id)
		if err != nil {
			return err
		}
		if cur.Refunded+amount > cur.Total {
			return ErrConflict.With("a concurrent refund took the rest")
		}
		cur.Refunded += amount
		if err := b.store.UpdateInvoice(ctx, cur, InvoicePaid); err != nil {
			return err
		}
		inv = cur
		if err := b.emit(ctx, EventPaymentRefunded, c, map[string]any{"invoice": cur, "amount": amount}); err != nil {
			return err
		}
		return b.audit(ctx, c, actor, "invoice.refunded", map[string]any{"invoice_id": cur.ID, "amount": amount})
	})
	return inv, err
}

// GrantCredit gives the owner credit in its currency (paying invoices
// first). actor is audited.
func (b *Billing) GrantCredit(ctx context.Context, ownerID string, amount int64, reason string, expiresAt *time.Time, actor string) (*Credit, error) {
	reason = strings.TrimSpace(reason)
	if amount <= 0 || amount > MaxAmount || reason == "" || len(reason) > 200 || strings.ContainsAny(reason, "\x00\r\n") {
		return nil, domain.Invalid("a positive amount (up to 10^13) and a reason of 1 to 200 characters are required")
	}
	if expiresAt != nil && !expiresAt.After(b.clock()) {
		return nil, domain.Invalid("expires_at must be in the future")
	}
	var cr *Credit
	err := b.inTx(ctx, func(ctx context.Context) error {
		c, err := b.store.CustomerByOwner(ctx, ownerID)
		if err != nil {
			return err
		}
		cr = &Credit{ID: newID("cre"), CustomerID: c.ID, Currency: c.Currency, Amount: amount, Remaining: amount, Reason: reason,
			ExpiresAt: expiresAt, CreatedAt: b.clock()}
		if err := b.store.AddCredit(ctx, cr); err != nil {
			return err
		}
		return b.audit(ctx, c, actor, "credit.granted", map[string]any{"credit": cr})
	})
	return cr, err
}

// Credits lists the owner's credits.
func (b *Billing) Credits(ctx context.Context, ownerID string) ([]*Credit, error) {
	c, err := b.store.CustomerByOwner(ctx, ownerID)
	if err != nil {
		return nil, err
	}
	return b.store.Credits(ctx, c.ID)
}

// CreateCoupon adds a coupon. Codes are upper case; use long random codes
// for public campaigns (guessing is rate limited per owner).
func (b *Billing) CreateCoupon(ctx context.Context, cp Coupon, actor string) (*Coupon, error) {
	cp.Code = strings.ToUpper(strings.TrimSpace(cp.Code))
	if cp.Currency != "" {
		cur, err := domain.ParseCurrency(string(cp.Currency))
		if err != nil {
			return nil, err
		}
		cp.Currency = cur
	}
	if err := domain.ValidateCoupon(cp); err != nil {
		return nil, err
	}
	cp.ID, cp.Redemptions, cp.CreatedAt = newID("cpn"), 0, b.clock()
	err := b.inTx(ctx, func(ctx context.Context) error {
		if err := b.store.CreateCoupon(ctx, &cp); err != nil {
			return err
		}
		return b.audit(ctx, nil, actor, "coupon.created", map[string]any{"coupon": cp})
	})
	if err != nil {
		return nil, err
	}
	return &cp, nil
}

// Coupons lists coupons.
func (b *Billing) Coupons(ctx context.Context) ([]*Coupon, error) { return b.store.Coupons(ctx) }
