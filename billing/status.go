package billing

import (
	"context"
	"errors"
	"time"
)

// Status is what an owner may do: its plan and payment standing.
type Status struct {
	Plan string `json:"plan"`
	// CustomerStatus: active, past_due or suspended ("" without a customer).
	CustomerStatus     string    `json:"customer_status,omitempty"`
	SubscriptionStatus string    `json:"subscription_status,omitempty"`
	PeriodEnd          time.Time `json:"period_end,omitzero"`
	Features           []string  `json:"features"`
	Limits             Limits    `json:"limits"`
}

// statusTTL bounds how long Of trusts its cache (changes made by this
// process invalidate it at once; other replicas see them within the TTL).
const statusTTL = 30 * time.Second

// StatusOf is the owner's plan and standing (cached briefly).
func (b *Billing) StatusOf(ctx context.Context, ownerID string) (*Status, error) {
	now := time.Now()
	b.cacheMu.Lock()
	if c, ok := b.cache[ownerID]; ok && now.Before(c.until) {
		b.cacheMu.Unlock()
		return c.status, nil
	}
	b.cacheMu.Unlock()
	st := &Status{Features: []string{}, Limits: Limits{}}
	if d := b.Plans().Default(); d != nil {
		st.Plan = d.Name
	}
	c, err := b.store.CustomerByOwner(ctx, ownerID)
	switch {
	case err == nil:
		st.CustomerStatus = c.Status
		sub, err := b.store.CurrentSubscription(ctx, c.ID)
		if err == nil {
			st.Plan, st.SubscriptionStatus, st.PeriodEnd = sub.Plan, sub.Status, sub.PeriodEnd
		} else if !errors.Is(err, ErrNotFound) {
			return nil, err
		}
	case !errors.Is(err, ErrNotFound):
		return nil, err
	}
	if p, ok := b.Plans().Get(st.Plan); ok {
		st.Features = append(st.Features, p.Features...)
		for k, v := range p.Limits {
			st.Limits[k] = v
		}
	}
	b.cacheMu.Lock()
	if len(b.cache) > 50_000 {
		b.cache = map[string]cachedStatus{}
	}
	b.cache[ownerID] = cachedStatus{status: st, until: now.Add(statusTTL)}
	b.cacheMu.Unlock()
	return st, nil
}
