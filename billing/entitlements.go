package billing

import (
	"strconv"

	nitro "github.com/rodrigocelsius/go-nitro/pkg/v2"
)

// WithOwnerOf says whose billing a request is (required by Mount and the
// middlewares): the tenant or the account of the session, never a value
// from the request. With identity:
//
//	billing.WithOwnerOf(func(c *nitro.Ctx) (string, error) {
//	    p := identity.PrincipalFrom(c)
//	    if p == nil {
//	        return "", billing.ErrUnauthenticated
//	    }
//	    return p.TenantID, nil // or p.AccountID with Owner "account"
//	})
func WithOwnerOf(fn func(c *nitro.Ctx) (string, error)) Option {
	return func(b *Billing) { b.ownerOf = fn }
}

const statusLocal = "billing.status"

func (b *Billing) ownerFrom(c *nitro.Ctx) (string, error) {
	if b.ownerOf == nil {
		panic("billing: no owner resolver (billing.WithOwnerOf)")
	}
	id, err := b.ownerOf(c)
	if err != nil {
		return "", err
	}
	if id == "" {
		return "", ErrUnauthenticated
	}
	return id, nil
}

// Of is the plan and standing of the request's owner (cached briefly).
func (b *Billing) Of(c *nitro.Ctx) (*Status, error) {
	if st, ok := c.Get(statusLocal).(*Status); ok {
		return st, nil
	}
	owner, err := b.ownerFrom(c)
	if err != nil {
		return nil, err
	}
	st, err := b.StatusOf(c.Context(), owner)
	if err != nil {
		return nil, err
	}
	c.Set(statusLocal, st)
	return st, nil
}

// RequireActive refuses suspended owners with 402 PAYMENT_REQUIRED (past
// due ones keep access while the retries run: the grace period).
func (b *Billing) RequireActive() nitro.Handler {
	return func(c *nitro.Ctx) error {
		st, err := b.Of(c)
		if err != nil {
			return err
		}
		if st.CustomerStatus == CustomerSuspended {
			return ErrPaymentRequired
		}
		return nil
	}
}

// Require lets through owners whose plan has every feature; otherwise 403
// PLAN_UPGRADE_REQUIRED naming the cheapest plan that has them. Suspended
// owners get 402.
func (b *Billing) Require(features ...string) nitro.Handler {
	return func(c *nitro.Ctx) error {
		st, err := b.Of(c)
		if err != nil {
			return err
		}
		if st.CustomerStatus == CustomerSuspended {
			return ErrPaymentRequired
		}
		p, _ := b.Plans().Get(st.Plan)
		for _, f := range features {
			if p == nil || !p.Has(f) {
				e := ErrPlanUpgrade.With("your plan does not include " + f)
				e.Plan = b.Plans().cheapestWith(func(q *PlanDef) bool {
					for _, f := range features {
						if !q.Has(f) {
							return false
						}
					}
					return true
				})
				return e
			}
		}
		return nil
	}
}

// Within lets a request create one more resource while count (what the
// owner has now) is under the plan's limit; otherwise 403
// PLAN_LIMIT_REACHED naming the cheapest plan with room. A plan without the
// limit does not allow the resource; -1 is unlimited.
func (b *Billing) Within(resource string, count func(c *nitro.Ctx) (int64, error)) nitro.Handler {
	return func(c *nitro.Ctx) error {
		st, err := b.Of(c)
		if err != nil {
			return err
		}
		if st.CustomerStatus == CustomerSuspended {
			return ErrPaymentRequired
		}
		limit, ok := st.Limits[resource]
		if ok && limit == -1 {
			return nil
		}
		n, err := count(c)
		if err != nil {
			return err
		}
		if ok && n < limit {
			return nil
		}
		e := ErrPlanLimit.With("your plan allows " + strconv.FormatInt(max(limit, 0), 10) + " " + resource)
		e.Plan = b.Plans().cheapestWith(func(q *PlanDef) bool {
			l, ok := q.Limit(resource)
			return ok && (l == -1 || l > n)
		})
		return e
	}
}
