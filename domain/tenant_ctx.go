package domain

import "context"

type tenantKey struct{}

// WithTenant returns ctx carrying the request tenant. TenantMiddleware calls it
// on the request context, so code that only gets a context.Context (use cases,
// stores, gateway.TxScope) can read the tenant with TenantFrom.
func WithTenant(ctx context.Context, tenantID string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, tenantKey{}, tenantID)
}

// TenantFrom returns the tenant bound to ctx: the one set by WithTenant, else
// the tenant of the request attached by WithRequest, else the tenant of ctx
// itself when it is a request (nitro.Ctx). "" when there is none.
func TenantFrom(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	if v, ok := ctx.Value(tenantKey{}).(string); ok {
		return v
	}
	type tenanted interface{ TenantID() string }
	if c, ok := RequestFrom(ctx); ok {
		if t, ok := c.AdapterData.(tenanted); ok {
			return t.TenantID()
		}
	}
	if t, ok := ctx.(tenanted); ok {
		return t.TenantID()
	}
	return ""
}
