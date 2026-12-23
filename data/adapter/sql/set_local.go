package sqladapter

import (
	"context"

	pgxadapter "github.com/rodrigocelsius/go-nitro/data/adapter/pgx/v3"
	"github.com/rodrigocelsius/go-nitro/data/gateway/v3"
)

// WithSetLocal binds Postgres settings to every statement (SET LOCAL at the
// start of each transaction; implicit transaction outside InTx), for row level
// security per tenant. Postgres only: see pgx.WithSetLocal.
//
//	db, err := sqladapter.OpenEnv(ctx, sqladapter.WithSetLocal(func(ctx context.Context) map[string]string {
//	    return map[string]string{"app.tenant_id": nitro.TenantFrom(ctx)}
//	}))
func WithSetLocal(settings func(ctx context.Context) map[string]string) gateway.Option {
	return pgxadapter.WithSetLocal(settings)
}
