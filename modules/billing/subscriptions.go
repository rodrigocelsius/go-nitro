package billing

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/rodrigocelsius/go-nitro/modules/billing/v3/domain"
)

// errPreview rolls back a preview's transaction.
var errPreview = errors.New("billing: preview")

// SubscribeOption tunes Subscribe and ChangePlan.
type SubscribeOption func(*subscribeOptions)

type subscribeOptions struct {
	coupon   string
	quantity int64
	preview  bool
}

// WithCoupon applies a coupon code.
func WithCoupon(code string) SubscribeOption { return func(o *subscribeOptions) { o.coupon = code } }

// Seats sets the quantity of the plan's recurring price (default 1).
func Seats(n int64) SubscribeOption { return func(o *subscribeOptions) { o.quantity = n } }

// Preview computes the result without saving anything: the same code runs
// in a transaction that is rolled back.
func Preview() SubscribeOption { return func(o *subscribeOptions) { o.preview = true } }

// Change is the outcome (or preview) of Subscribe and ChangePlan.
type Change struct {
	Subscription *Subscription `json:"subscription"`
	// Adjustment is what the change adds to (or, negative, credits on) the
	// next invoice.
	Adjustment int64 `json:"adjustment"`
	// Recurring is the new recurring amount per period.
	Recurring int64 `json:"recurring"`
	// EffectiveAt is when the change applies (the period end for an
	// interval change).
	EffectiveAt time.Time `json:"effective_at"`
	Preview     bool      `json:"preview,omitempty"`
}

// items resolves a plan's prices in the customer's currency.
func (b *Billing) items(ctx context.Context, c *Customer, plan *PlanDef, iv Interval, qty int64) ([]Item, map[string]Price, error) {
	if plan.Free() {
		return nil, nil, domain.Invalid("plan " + plan.Name + " is free: cancel the subscription to move to it")
	}
	if qty == 0 {
		qty = 1
	}
	var items []Item
	if byCur, ok := plan.Recurring[iv]; ok {
		if _, ok := byCur[c.Currency]; !ok {
			return nil, nil, domain.Invalid("plan " + plan.Name + " has no " + string(iv) + "ly price in " + string(c.Currency))
		}
		p, err := b.store.PriceByKey(ctx, recurringKey(plan.Name, iv), c.Currency)
		if err != nil {
			return nil, nil, err
		}
		items = append(items, Item{PriceID: p.ID, Quantity: qty})
	} else if len(plan.Recurring) > 0 {
		return nil, nil, domain.Invalid("plan " + plan.Name + " is not sold " + string(iv) + "ly")
	}
	for _, m := range plan.Meters {
		if _, ok := m.UnitMicros[c.Currency]; !ok {
			continue
		}
		p, err := b.store.PriceByKey(ctx, meterKey(plan.Name, m.Meter), c.Currency)
		if err != nil {
			return nil, nil, err
		}
		items = append(items, Item{PriceID: p.ID, Quantity: 1})
	}
	if len(items) == 0 {
		return nil, nil, domain.Invalid("plan " + plan.Name + " has no price in " + string(c.Currency))
	}
	prices, err := b.priceMap(ctx)
	if err != nil {
		return nil, nil, err
	}
	return items, prices, domain.ValidateItems(items, prices, c.Currency)
}

func (b *Billing) planOf(name string) (*PlanDef, error) {
	p, ok := b.Plans().Get(name)
	if !ok {
		return nil, domain.Invalid("unknown plan " + name)
	}
	return p, nil
}

func validInterval(iv Interval) error {
	if iv != Month && iv != Year {
		return domain.Invalid("interval is month or year")
	}
	return nil
}

// Subscribe starts the owner's subscription to plan (one at a time; the
// customer must exist: EnsureCustomer). A plan with a trial gives the
// customer's first subscription that many days free.
func (b *Billing) Subscribe(ctx context.Context, ownerID, plan string, iv Interval, opts ...SubscribeOption) (*Change, error) {
	var o subscribeOptions
	for _, fn := range opts {
		fn(&o)
	}
	if err := b.sync(ctx); err != nil {
		return nil, err
	}
	pd, err := b.planOf(plan)
	if err != nil {
		return nil, err
	}
	if err := validInterval(iv); err != nil {
		return nil, err
	}
	var out Change
	err = b.inTx(ctx, func(ctx context.Context) error {
		if err := b.store.LockOwner(ctx, ownerID); err != nil {
			return err
		}
		c, err := b.store.CustomerByOwner(ctx, ownerID)
		if err != nil {
			return err
		}
		if c.Status == CustomerSuspended {
			return ErrPaymentRequired.With("pay the open invoices before subscribing")
		}
		if _, err := b.store.CurrentSubscription(ctx, c.ID); err == nil {
			return ErrConflict.With("the customer already has a subscription: change its plan")
		} else if !errors.Is(err, ErrNotFound) {
			return err
		}
		items, prices, err := b.items(ctx, c, pd, iv, o.quantity)
		if err != nil {
			return err
		}
		now := b.clock()
		sub := &Subscription{ID: newID("sub"), CustomerID: c.ID, Plan: pd.Name, Interval: iv, Items: items, Status: SubActive,
			Anchor: now, PeriodStart: now, PeriodEnd: domain.AddPeriod(now, iv, 1), CreatedAt: now}
		if pd.TrialDays > 0 {
			past, err := b.store.Subscriptions(ctx, c.ID)
			if err != nil {
				return err
			}
			if !hadTrial(past) {
				end := now.AddDate(0, 0, pd.TrialDays)
				// The first period is the trial: billing starts right after.
				sub.TrialEnd, sub.Status, sub.PeriodEnd, sub.Anchor = &end, SubTrialing, end, end
			}
		}
		if o.coupon != "" {
			cp, err := b.redeem(ctx, ownerID, o.coupon, c.Currency)
			if err != nil {
				return err
			}
			sub.CouponID = cp.ID
		}
		if err := b.store.CreateSubscription(ctx, sub); err != nil {
			return err
		}
		rec, err := domain.RecurringAmount(items, prices)
		if err != nil {
			return err
		}
		out = Change{Subscription: sub, Recurring: rec, EffectiveAt: now, Preview: o.preview}
		if o.preview {
			return errPreview
		}
		return b.emit(ctx, EventSubscriptionCreated, c, map[string]any{"subscription": sub})
	})
	if errors.Is(err, errPreview) {
		err = nil
	}
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func hadTrial(subs []*Subscription) bool {
	for _, s := range subs {
		if s.TrialEnd != nil {
			return true
		}
	}
	return false
}

// ChangePlan moves the subscription to another plan or seat count. Within
// the same interval it applies now: the period end bills the new plan, and
// the elapsed part is adjusted at the difference on the same invoice. An
// interval change applies at the period end.
func (b *Billing) ChangePlan(ctx context.Context, ownerID, plan string, iv Interval, opts ...SubscribeOption) (*Change, error) {
	var o subscribeOptions
	for _, fn := range opts {
		fn(&o)
	}
	if err := b.sync(ctx); err != nil {
		return nil, err
	}
	pd, err := b.planOf(plan)
	if err != nil {
		return nil, err
	}
	if err := validInterval(iv); err != nil {
		return nil, err
	}
	var out Change
	err = b.inTx(ctx, func(ctx context.Context) error {
		c, sub, err := b.locked(ctx, ownerID)
		if err != nil {
			return err
		}
		if sub.CancelAtPeriodEnd {
			return ErrState.With("the subscription is canceled: resume it first")
		}
		items, prices, err := b.items(ctx, c, pd, iv, o.quantity)
		if err != nil {
			return err
		}
		newRec, err := domain.RecurringAmount(items, prices)
		if err != nil {
			return err
		}
		now := b.clock()
		out = Change{Subscription: sub, Recurring: newRec, Preview: o.preview}
		if iv != sub.Interval {
			sub.PendingPlan, sub.PendingInterval = pd.Name, iv
			out.EffectiveAt = sub.PeriodEnd
		} else {
			if sub.Plan == pd.Name && sameItems(sub.Items, items) {
				return ErrConflict.With("the subscription is already on this plan")
			}
			oldRec, err := domain.RecurringAmount(sub.Items, prices)
			if err != nil {
				return err
			}
			trial := sub.TrialEnd != nil && now.Before(*sub.TrialEnd)
			if !trial {
				adj, err := domain.ArrearsAdjustment(oldRec, newRec, sub.PeriodStart, sub.PeriodEnd, now)
				if err != nil {
					return err
				}
				if adj != 0 {
					if err := b.store.AddCharge(ctx, &Charge{ID: newID("chg"), CustomerID: c.ID, Amount: adj, CreatedAt: now,
						Description: "Plan change: " + sub.Plan + " → " + pd.Name}); err != nil {
						return err
					}
				}
				out.Adjustment = adj
			}
			sub.Plan, sub.Items, sub.PendingPlan, sub.PendingInterval = pd.Name, items, "", ""
			out.EffectiveAt = now
		}
		if err := b.store.UpdateSubscription(ctx, sub); err != nil {
			return err
		}
		if o.preview {
			return errPreview
		}
		return b.emit(ctx, EventSubscriptionChanged, c, map[string]any{"subscription": sub, "adjustment": out.Adjustment})
	})
	if errors.Is(err, errPreview) {
		err = nil
	}
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func sameItems(a, b []Item) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func (b *Billing) current(ctx context.Context, ownerID string) (*Customer, *Subscription, error) {
	c, err := b.store.CustomerByOwner(ctx, ownerID)
	if err != nil {
		return nil, nil, err
	}
	sub, err := b.store.CurrentSubscription(ctx, c.ID)
	if err != nil {
		return nil, nil, err
	}
	return c, sub, nil
}

// locked is current for a change: the owner is locked first (LockOwner),
// so concurrent changes see each other's result.
func (b *Billing) locked(ctx context.Context, ownerID string) (*Customer, *Subscription, error) {
	if err := b.store.LockOwner(ctx, ownerID); err != nil {
		return nil, nil, err
	}
	c, err := b.store.CustomerByOwner(ctx, ownerID)
	if err != nil {
		return nil, nil, err
	}
	sub, err := b.store.CurrentSubscription(ctx, c.ID)
	if err != nil {
		return nil, nil, err
	}
	return c, sub, nil
}

// Subscription is the owner's current subscription.
func (b *Billing) Subscription(ctx context.Context, ownerID string) (*Subscription, error) {
	_, sub, err := b.current(ctx, ownerID)
	return sub, err
}

// Cancel ends the subscription at the period end, or now: then the unused
// recurring part is credited on the final invoice, which the next round
// issues.
func (b *Billing) Cancel(ctx context.Context, ownerID string, now bool) (*Subscription, error) {
	var sub *Subscription
	err := b.inTx(ctx, func(ctx context.Context) error {
		var c *Customer
		var err error
		if c, sub, err = b.locked(ctx, ownerID); err != nil {
			return err
		}
		at := b.clock()
		sub.CancelAtPeriodEnd, sub.CanceledAt, sub.PendingPlan, sub.PendingInterval = true, &at, "", ""
		if now {
			trial := sub.TrialEnd != nil && at.Before(*sub.TrialEnd)
			if !trial {
				prices, err := b.priceMap(ctx)
				if err != nil {
					return err
				}
				rec, err := domain.RecurringAmount(sub.Items, prices)
				if err != nil {
					return err
				}
				back, err := domain.Prorate(rec, 0, sub.PeriodStart, sub.PeriodEnd, at)
				if err != nil {
					return err
				}
				if back != 0 {
					if err := b.store.AddCharge(ctx, &Charge{ID: newID("chg"), CustomerID: c.ID, Amount: back, CreatedAt: at,
						Description: "Unused time after cancellation"}); err != nil {
						return err
					}
				}
			}
			sub.PeriodEnd = at
		}
		if err := b.store.UpdateSubscription(ctx, sub); err != nil {
			return err
		}
		return b.emit(ctx, EventSubscriptionChanged, c, map[string]any{"subscription": sub})
	})
	return sub, err
}

// Resume undoes a cancellation at the period end while the period runs.
func (b *Billing) Resume(ctx context.Context, ownerID string) (*Subscription, error) {
	var sub *Subscription
	err := b.inTx(ctx, func(ctx context.Context) error {
		var c *Customer
		var err error
		if c, sub, err = b.locked(ctx, ownerID); err != nil {
			return err
		}
		if !sub.CancelAtPeriodEnd || !b.clock().Before(sub.PeriodEnd) {
			return ErrState.With("the subscription is not scheduled to cancel")
		}
		sub.CancelAtPeriodEnd, sub.CanceledAt = false, nil
		if err := b.store.UpdateSubscription(ctx, sub); err != nil {
			return err
		}
		return b.emit(ctx, EventSubscriptionChanged, c, map[string]any{"subscription": sub})
	})
	return sub, err
}

// ApplyCoupon puts a coupon on the current subscription from the next
// invoice on, replacing any coupon there.
func (b *Billing) ApplyCoupon(ctx context.Context, ownerID, code string) (*Subscription, error) {
	var sub *Subscription
	err := b.inTx(ctx, func(ctx context.Context) error {
		var c *Customer
		var err error
		if c, sub, err = b.locked(ctx, ownerID); err != nil {
			return err
		}
		cp, err := b.redeem(ctx, ownerID, code, c.Currency)
		if err != nil {
			return err
		}
		if sub.CouponID == cp.ID {
			return ErrConflict.With("the coupon is already applied")
		}
		sub.CouponID, sub.CouponPeriods = cp.ID, 0
		return b.store.UpdateSubscription(ctx, sub)
	})
	return sub, err
}

// Coupon guessing: failed codes per owner in an hour.
const (
	couponFailWindow = time.Hour
	couponFailMax    = 10
)

func (b *Billing) redeem(ctx context.Context, ownerID, code string, cur Currency) (*Coupon, error) {
	if b.couponBlocked(ownerID) {
		return nil, ErrTooManyAttempts
	}
	cp, err := b.store.CouponByCode(ctx, strings.ToUpper(strings.TrimSpace(code)))
	if errors.Is(err, ErrNotFound) {
		b.couponFailed(ownerID)
		return nil, domain.Invalid("unknown coupon")
	} else if err != nil {
		return nil, err
	}
	if err := cp.Redeemable(b.clock()); err != nil {
		return nil, err
	}
	if cp.AmountOff > 0 && cp.Currency != cur {
		return nil, domain.Invalid("the coupon is in " + string(cp.Currency))
	}
	if err := b.store.RedeemCoupon(ctx, cp.ID); err != nil {
		return nil, err
	}
	return cp, nil
}

func (b *Billing) couponBlocked(ownerID string) bool {
	b.couponMu.Lock()
	defer b.couponMu.Unlock()
	cut := b.clock().Add(-couponFailWindow)
	list := b.couponFails[ownerID]
	for len(list) > 0 && list[0].Before(cut) {
		list = list[1:]
	}
	b.couponFails[ownerID] = list
	return len(list) >= couponFailMax
}

func (b *Billing) couponFailed(ownerID string) {
	b.couponMu.Lock()
	defer b.couponMu.Unlock()
	if len(b.couponFails) > 100_000 {
		b.couponFails = map[string][]time.Time{} // bounded memory
	}
	b.couponFails[ownerID] = append(b.couponFails[ownerID], b.clock())
}
