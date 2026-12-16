package pgx

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/rodrigocelsius/go-nitro/data/gateway/v2"
)

// WithSetLocal binds Postgres settings to every statement of the Gateway with
// `set_config(name, value, true)` (SET LOCAL) at the start of each
// transaction; statements outside InTx run in a short implicit transaction
// (see gateway.TxScope). Safe with PgBouncer in transaction mode, because the
// settings never outlive the transaction.
//
// settings returns the values for ctx; empty values are skipped and, when all
// are empty, statements run as usual. The canonical use is row level
// security per tenant:
//
//	db, err := pgx.OpenEnv(ctx, pgx.WithSetLocal(func(ctx context.Context) map[string]string {
//	    return map[string]string{"app.tenant_id": domain.TenantFrom(ctx)}
//	}))
//
//	-- migration
//	ALTER TABLE pessoas ENABLE ROW LEVEL SECURITY;
//	ALTER TABLE pessoas FORCE ROW LEVEL SECURITY;
//	CREATE POLICY tenant ON pessoas
//	  USING      (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::uuid)
//	  WITH CHECK (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::uuid);
//
// Use NULLIF in policies: on a pooled connection that has seen the setting,
// current_setting(name, true) returns ” (not NULL) once the transaction ends.
func WithSetLocal(settings func(ctx context.Context) map[string]string) gateway.Option {
	return gateway.WithTxScope(SetLocalScope(settings))
}

// SetLocalScope is the gateway.TxScope behind WithSetLocal.
func SetLocalScope(settings func(ctx context.Context) map[string]string) gateway.TxScope {
	pairs := func(ctx context.Context) []string {
		m := settings(ctx)
		names := make([]string, 0, len(m))
		for k, v := range m {
			if v != "" {
				names = append(names, k)
			}
		}
		sort.Strings(names)
		out := make([]string, 0, 2*len(names))
		for _, k := range names {
			out = append(out, k, m[k])
		}
		return out
	}
	return gateway.TxScope{
		Key: func(ctx context.Context) string {
			p := pairs(ctx)
			if len(p) == 0 {
				return ""
			}
			return strings.Join(p, "\x00")
		},
		Setup: func(ctx context.Context, tx gateway.SQLExecutor) error {
			p := pairs(ctx)
			if len(p) == 0 {
				return nil
			}
			calls := make([]string, 0, len(p)/2)
			args := make([]any, 0, len(p))
			for i := 0; i < len(p); i += 2 {
				calls = append(calls, fmt.Sprintf("set_config($%d, $%d, true)", i+1, i+2))
				args = append(args, p[i], p[i+1])
			}
			_, err := tx.Exec(ctx, "SELECT "+strings.Join(calls, ", "), args)
			return err
		},
	}
}
