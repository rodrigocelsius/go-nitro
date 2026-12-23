package gateway

import (
	"context"
	"fmt"
	"hash/fnv"
	"time"

	"github.com/rodrigocelsius/go-nitro/core/v3/domain"
)

// Query runs SELECT through the pipeline: Cache → Trace → Execute → Metrics → Log → Cache Set.
//
// Only single-table statements are cached, keyed as db:select:<table>:<hash>,
// so writes to that table invalidate exactly the affected entries
// (multi-table / unattributable SQL is never cached — no stale reads).
func (g *Gateway) Query(ctx context.Context, sql string, args []any) ([]map[string]any, error) {
	start := time.Now()

	var table string
	// Inside a transaction the cache is bypassed: reads must see the tx's own
	// uncommitted writes and must not publish them to other requests.
	useCache := g.cache != nil && !g.inTx(ctx)
	if useCache {
		table = selectCacheTable(sql)
		if table != "" {
			key := selectKeyPrefix + table + ":" + g.selectHash(ctx, sql, args)
			var cached []map[string]any
			if err := g.cache.Get(key, &cached); err == nil && cached != nil {
				g.logQuery("select", 0, len(cached), true, len(args))
				return cached, nil
			}
		}
	}

	span := g.startSpan(ctx, "db.query")
	if span != nil {
		span.SetAttribute("db.operation", "select")
		span.SetAttribute("db.args_count", len(args))
		defer span.End()
	}

	var results []map[string]any
	err := g.scoped(ctx, func(ctx context.Context) error {
		rows, err := g.exec(ctx).Query(ctx, sql, args)
		if err != nil {
			return err
		}
		defer rows.Close()

		cols := rows.Columns()
		for rows.Next() {
			values, err := rows.Values()
			if err != nil {
				return err
			}
			row := make(map[string]any, len(values))
			for i, name := range cols {
				if i < len(values) {
					row[name] = values[i]
				}
			}
			results = append(results, row)
		}
		return rows.Err()
	})
	if err != nil {
		g.recordError(span, "select", time.Since(start), err)
		return nil, err
	}

	duration := time.Since(start)
	g.recordMetrics("select", duration, len(results), false)
	g.logQuery("select", duration, len(results), false, len(args))

	if useCache && table != "" {
		_ = g.cache.Set(selectKeyPrefix+table+":"+g.selectHash(ctx, sql, args), results, g.selectTTL())
	}

	return results, nil
}

// QueryCursor exposes the raw SELECT cursor for direct row streaming
// (cursor→struct without intermediate maps). Tracing wraps acquisition;
// metrics/logging/Close remain the caller's responsibility.
//
// The result cache does not apply: typed consumers bypass cached []map rows.
func (g *Gateway) QueryCursor(ctx context.Context, sql string, args []any) (Rows, error) {
	span := g.startSpan(ctx, "db.query")
	if span != nil {
		span.SetAttribute("db.operation", "select")
		span.SetAttribute("db.args_count", len(args))
		defer span.End()
	}
	if !g.implicitTx(ctx) {
		return g.exec(ctx).Query(ctx, sql, args)
	}
	// Implicit transaction: committed when the caller closes the cursor.
	tx, err := g.begin(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := tx.Query(ctx, sql, args)
	if err != nil {
		_ = tx.Rollback(ctx)
		return nil, err
	}
	return &txRows{Rows: rows, ctx: ctx, tx: tx}, nil
}

// Exec runs INSERT/UPDATE/DELETE and returns rows affected.
func (g *Gateway) Exec(ctx context.Context, operation, sql string, args []any) (int64, error) {
	start := time.Now()

	span := g.startSpan(ctx, "db."+operation)
	if span != nil {
		span.SetAttribute("db.operation", operation)
		span.SetAttribute("db.args_count", len(args))
		defer span.End()
	}

	var n int64
	err := g.scoped(ctx, func(ctx context.Context) error {
		tag, err := g.exec(ctx).Exec(ctx, sql, args)
		if err != nil {
			return err
		}
		n = tag.RowsAffected()
		return nil
	})
	duration := time.Since(start)
	if err != nil {
		g.recordError(span, operation, duration, err)
		return 0, err
	}

	g.recordMetrics(operation, duration, int(n), false)
	g.logQuery(operation, duration, int(n), false, len(args))

	if g.cache != nil && (operation == "insert" || operation == "update" || operation == "delete") {
		g.invalidateBySQL(sql)
		if g.inTx(ctx) {
			// Re-invalidate once committed: a concurrent read between this
			// write and COMMIT may have re-cached the pre-transaction rows.
			domain.AfterCommit(ctx, func(context.Context) { g.invalidateBySQL(sql) })
		}
	}

	return n, nil
}

// QueryRow runs a single-row query with the same observability.
// The span starts at Scan (pgx is lazy) so it is not orphaned if Scan is never called.
func (g *Gateway) QueryRow(ctx context.Context, sql string, args []any) Row {
	o := &observedRow{
		g:     g,
		ctx:   ctx,
		sql:   sql,
		args:  args,
		start: time.Now(),
	}
	// With scope settings outside a transaction the row is fetched in Scan,
	// inside an implicit transaction.
	if !g.implicitTx(ctx) {
		o.row = g.exec(ctx).QueryRow(ctx, sql, args)
	}
	return o
}

type observedRow struct {
	g     *Gateway
	ctx   context.Context
	sql   string
	args  []any
	start time.Time
	row   Row
}

func (o *observedRow) Scan(dest ...any) error {
	span := o.g.startSpan(o.ctx, "db.query_row")
	if span != nil {
		span.SetAttribute("db.operation", "query_row")
		span.SetAttribute("db.args_count", len(o.args))
		defer span.End()
	}
	var err error
	if o.row != nil {
		err = o.row.Scan(dest...)
	} else {
		err = o.g.InTx(o.ctx, func(ctx context.Context) error {
			return o.g.exec(ctx).QueryRow(ctx, o.sql, o.args).Scan(dest...)
		})
	}
	duration := time.Since(o.start)
	if err != nil {
		o.g.recordError(span, "query_row", duration, err)
		return err
	}
	o.g.recordMetrics("query_row", duration, 1, false)
	o.g.logQuery("query_row", duration, 1, false, len(o.args))
	return nil
}

func (g *Gateway) startSpan(ctx context.Context, name string) domain.Span {
	if g.tracer == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	_, span := g.tracer.Start(ctx, name)
	return span
}

func cacheKey(operation, sql string, args []any) string {
	return "db:" + operation + ":" + queryHash(sql, args)
}

// queryHash fingerprints sql+args (FNV-64a) for cache keys.
func queryHash(sql string, args []any) string {
	h := fnv.New64a()
	_, _ = h.Write([]byte(sql))
	for _, a := range args {
		_, _ = h.Write([]byte{0})
		fmt.Fprintf(h, "%T:%v", a, a)
	}
	return fmt.Sprintf("%x", h.Sum64())
}

// logQuery records execution metrics (no SQL / no query data).
func (g *Gateway) logQuery(operation string, duration time.Duration, rowCount int, cacheHit bool, argsCount int) {
	if g.logger == nil {
		return
	}
	attrs := []any{
		"operation", operation,
		"duration_ms", duration.Milliseconds(),
		"duration", duration.String(),
		"rows", rowCount,
		"args", argsCount,
		"cache_hit", cacheHit,
	}
	switch {
	case cacheHit:
		g.logger.Debug("db query completed (cache hit)", attrs...)
	case g.slow > 0 && duration >= g.slow:
		g.logger.Warn("db slow query", append(attrs, "slow_ms", g.slow.Milliseconds())...)
	default:
		// Per-query lines are noise at INFO; NITRO_LOG_LEVEL=debug shows them.
		g.logger.Debug("db query completed", attrs...)
	}
}

func (g *Gateway) recordError(span domain.Span, operation string, duration time.Duration, err error) {
	if span != nil {
		span.SetAttribute("db.error", err.Error())
		span.SetAttribute("db.operation", operation)
	}
	g.recordMetrics(operation, duration, 0, true)
	if g.logger != nil {
		g.logger.Error("db query failed",
			"operation", operation,
			"duration_ms", duration.Milliseconds(),
			"duration", duration.String(),
			"error", err,
		)
	}
}

func (g *Gateway) recordMetrics(operation string, duration time.Duration, rowCount int, failed bool) {
	if g.meter == nil {
		return
	}
	status := "ok"
	if failed {
		status = "error"
	}
	g.meter.Histogram("db.query.duration_ms").Record(float64(duration.Milliseconds()),
		"operation="+operation,
		"status="+status,
	)
	g.meter.Counter("db.query.count").Add(1,
		"operation="+operation,
		"status="+status,
	)
	if rowCount > 0 {
		g.meter.Histogram("db.query.rows").Record(float64(rowCount),
			"operation="+operation,
			"status="+status,
		)
	}
}
