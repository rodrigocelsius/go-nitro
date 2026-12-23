package billing

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/rodrigocelsius/go-nitro/modules/billing/v3/domain"
)

// RecordUsage adds milli units of meter to the owner's usage (1.5 calls =
// 1_500). key makes it idempotent: a repeated key is ignored (false). When
// the period reaches the customer's spend limit, the event goes out once.
func (b *Billing) RecordUsage(ctx context.Context, ownerID, meter string, milli int64, key string) (bool, error) {
	return b.RecordUsageAt(ctx, ownerID, meter, milli, key, time.Time{})
}

// RecordUsageAt is RecordUsage for usage that happened at at (default now);
// usage in a closed period is not billed.
func (b *Billing) RecordUsageAt(ctx context.Context, ownerID, meter string, milli int64, key string, at time.Time) (bool, error) {
	switch {
	case !domain.ValidMeter(meter):
		return false, domain.Invalid("meter is 1 to 64 lower-case letters, digits or _")
	case milli <= 0 || milli > b.cfg.MaxUsage:
		return false, domain.Invalid("quantity is positive and at most BILLING_MAX_USAGE")
	case key == "" || len(key) > 200 || !utf8.ValidString(key) || strings.ContainsAny(key, "\x00\r\n"):
		return false, domain.Invalid("an idempotency key of up to 200 characters is required")
	}
	now := b.clock()
	if at.IsZero() {
		at = now
	}
	if at.After(now.Add(5 * time.Minute)) {
		return false, domain.Invalid("usage cannot be in the future")
	}
	var added bool
	err := b.inTx(ctx, func(ctx context.Context) error {
		c, err := b.store.CustomerByOwner(ctx, ownerID)
		if err != nil {
			return err
		}
		if added, err = b.store.AddUsage(ctx, c.ID, meter, milli, at.UTC(), key); err != nil || !added || c.SpendLimit == 0 {
			return err
		}
		return b.checkLimit(ctx, c)
	})
	return added, err
}

func (b *Billing) checkLimit(ctx context.Context, c *Customer) error {
	sub, err := b.store.CurrentSubscription(ctx, c.ID)
	if errors.Is(err, ErrNotFound) {
		return nil
	} else if err != nil {
		return err
	}
	prices, err := b.priceMap(ctx)
	if err != nil {
		return err
	}
	usage, err := b.store.UsageBetween(ctx, c.ID, sub.PeriodStart, sub.PeriodEnd)
	if err != nil {
		return err
	}
	spent, err := domain.PeriodAmount(*sub, prices, usage)
	if err != nil || !domain.OverLimit(*c, spent) {
		return err
	}
	first, err := b.store.NoticeLimit(ctx, c.ID, sub.PeriodStart)
	if err != nil || !first {
		return err
	}
	return b.emit(ctx, EventSpendLimitReached, c, map[string]int64{"limit": c.SpendLimit, "spent": spent})
}

// Usage sums the owner's usage per meter in [from, to) (default: the
// current period).
func (b *Billing) Usage(ctx context.Context, ownerID string, from, to time.Time) (Usage, error) {
	c, err := b.store.CustomerByOwner(ctx, ownerID)
	if err != nil {
		return nil, err
	}
	if from.IsZero() || to.IsZero() {
		sub, err := b.store.CurrentSubscription(ctx, c.ID)
		if errors.Is(err, ErrNotFound) {
			return Usage{}, nil
		} else if err != nil {
			return nil, err
		}
		from, to = sub.PeriodStart, sub.PeriodEnd
	}
	return b.store.UsageBetween(ctx, c.ID, from, to)
}

// ChargeInput is a one-time amount for the owner's next invoice.
type ChargeInput struct {
	Description string
	// Amount in minor units; negative credits the customer.
	Amount int64
	// Actor is who made it (audit).
	Actor string
}

// AddCharge puts a one-time amount on the owner's next invoice (InvoiceNow
// bills it at once).
func (b *Billing) AddCharge(ctx context.Context, ownerID string, in ChargeInput) (*Charge, error) {
	desc := strings.TrimSpace(in.Description)
	if desc == "" || len(desc) > 200 || strings.ContainsAny(desc, "\x00\r\n") || in.Amount == 0 ||
		in.Amount > MaxAmount || in.Amount < -MaxAmount {
		return nil, domain.Invalid("a description of 1 to 200 characters and a non-zero amount (up to 10^13) are required")
	}
	var ch *Charge
	err := b.inTx(ctx, func(ctx context.Context) error {
		c, err := b.store.CustomerByOwner(ctx, ownerID)
		if err != nil {
			return err
		}
		ch = &Charge{ID: newID("chg"), CustomerID: c.ID, Description: desc, Amount: in.Amount, CreatedAt: b.clock()}
		if err := b.store.AddCharge(ctx, ch); err != nil {
			return err
		}
		return b.audit(ctx, c, in.Actor, "charge.added", map[string]any{"charge": ch})
	})
	return ch, err
}

// audit records an administrator's money action as an event.
func (b *Billing) audit(ctx context.Context, c *Customer, actor, action string, data map[string]any) error {
	data["action"], data["actor"] = action, actor
	return b.emit(ctx, EventAudit, c, data)
}
