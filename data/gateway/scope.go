package gateway

import (
	"context"
	"fmt"
)

// TxScope binds per-request settings to the database session for every
// statement of a Gateway, in a way that survives transaction pooling
// (PgBouncer): the settings live only inside a transaction.
//
// The canonical use is Postgres row level security keyed by tenant
// (pgx.WithSetLocal builds the TxScope):
//
//	db, _ := pgx.OpenEnv(ctx, pgx.WithSetLocal(func(ctx context.Context) map[string]string {
//	    return map[string]string{"app.tenant_id": domain.TenantFrom(ctx)}
//	}))
//
// With a scope set and a non-empty Key for the ctx:
//   - InTx runs Setup first, on the transaction, before fn;
//   - Query / Exec / QueryRow / QueryCursor called outside a transaction run
//     in a short implicit transaction (BEGIN; Setup; statement; COMMIT), so
//     the statement never runs without its settings;
//   - the SELECT cache key includes Key, so a cached result is never served
//     to another scope.
//
// With an empty Key nothing changes: statements use the executor directly.
// Executor() is an escape hatch and bypasses the scope.
type TxScope struct {
	// Key identifies the settings for ctx ("" = no settings). It must change
	// whenever the settings change: it partitions the SELECT cache.
	Key func(ctx context.Context) string
	// Setup applies the settings on tx (e.g. SELECT set_config(…, true)).
	Setup func(ctx context.Context, tx SQLExecutor) error
}

// WithTxScope sets the Gateway's TxScope (see TxScope).
func WithTxScope(s TxScope) Option {
	return func(c *Config) { c.TxScope = &s }
}

// scopeKey returns the TxScope key for ctx ("" without a scope).
func (g *Gateway) scopeKey(ctx context.Context) string {
	if g.scope == nil || g.scope.Key == nil {
		return ""
	}
	return g.scope.Key(ctx)
}

// implicitTx reports whether a statement outside InTx must run in its own
// transaction because ctx has scope settings.
func (g *Gateway) implicitTx(ctx context.Context) bool {
	return !g.inTx(ctx) && g.scopeKey(ctx) != ""
}

// begin opens a transaction on the root executor and applies the scope.
func (g *Gateway) begin(ctx context.Context) (TxExecutor, error) {
	beginner, ok := g.rootGateway().executor.(TxBeginner)
	if !ok {
		return nil, ErrNoTxSupport
	}
	tx, err := beginner.BeginTx(ctx)
	if err != nil {
		return nil, fmt.Errorf("gateway: begin: %w", err)
	}
	if g.scope != nil && g.scope.Setup != nil && g.scopeKey(ctx) != "" {
		if err := g.scope.Setup(ctx, tx); err != nil {
			_ = tx.Rollback(ctx)
			return nil, fmt.Errorf("gateway: tx scope: %w", err)
		}
	}
	return tx, nil
}

// scoped runs fn with ctx as is, or inside an implicit transaction when ctx
// has scope settings and no transaction yet.
func (g *Gateway) scoped(ctx context.Context, fn func(ctx context.Context) error) error {
	if !g.implicitTx(ctx) {
		return fn(ctx)
	}
	return g.InTx(ctx, fn)
}

// txRows commits its implicit transaction when the cursor is closed.
type txRows struct {
	Rows
	ctx context.Context
	tx  TxExecutor
}

func (r *txRows) Close() {
	r.Rows.Close()
	if r.Rows.Err() != nil {
		_ = r.tx.Rollback(r.ctx)
		return
	}
	_ = r.tx.Commit(r.ctx)
}

// selectHash is the SELECT cache hash for ctx: the statement and its args,
// plus the scope key when there is one (unchanged keys without a scope).
func (g *Gateway) selectHash(ctx context.Context, sql string, args []any) string {
	if k := g.scopeKey(ctx); k != "" {
		return queryHash("scope:"+k+"\x00"+sql, args)
	}
	return queryHash(sql, args)
}
