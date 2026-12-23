package nitro

import (
	"context"

	"github.com/rodrigocelsius/go-nitro/core/v3/domain"
)

// RequestFrom returns the HTTP request carried by a Resource hook context
// (BeforeWrite, BeforeCreate, AfterCreate, OnMutate, …), giving hooks the
// tenant, authenticated user, IP and headers:
//
//	OnMutate: func(ctx context.Context, action string, e any) error {
//	    if c, ok := nitro.RequestFrom(ctx); ok {
//	        audit.Record(ctx, c.TenantID(), c.UserID(), action, e)
//	    }
//	    return nil
//	},
//
// Only valid while the request is being handled.
func RequestFrom(ctx context.Context) (*Ctx, bool) {
	if c, ok := ctx.(*Ctx); ok {
		return c, true
	}
	dc, ok := domain.RequestFrom(ctx)
	if !ok {
		return nil, false
	}
	fc, ok := dc.AdapterData.(*Ctx)
	return fc, ok && fc != nil
}

// TenantFrom returns the request tenant bound to ctx (set by TenantMiddleware,
// a Resource hook context or WithTenant), "" when there is none. Use it where
// only a context.Context arrives, such as use cases and pgx.WithSetLocal.
func TenantFrom(ctx context.Context) string { return domain.TenantFrom(ctx) }

// WithTenant returns ctx carrying tenantID, for work outside a request (jobs,
// workers, tests) that must run as one tenant.
func WithTenant(ctx context.Context, tenantID string) context.Context {
	return domain.WithTenant(ctx, tenantID)
}
