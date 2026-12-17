package sqladapter

import (
	"context"
	"fmt"
	"hash/fnv"
	"regexp"
	"strings"
)

// RunExclusive runs fn inside a transaction holding the lock name, so only one
// replica runs it at a time (scheduled jobs, sweeps). When another transaction
// holds the lock it returns (false, nil) without running fn.
//
// Postgres takes pg_try_advisory_xact_lock: the lock belongs to the
// transaction, so it works through PgBouncer in transaction mode and is
// released on commit or rollback, even if the process dies. SQLite already
// runs one write transaction at a time, so fn always runs. Other drivers are
// not supported.
//
// fn runs in the lock's transaction: keep it short, or enqueue the work.
//
//	ran, err := db.RunExclusive(ctx, "partitions", func(ctx context.Context) error {
//	    return db.Call(ctx, "maintain_partitions")
//	})
func (d *DB) RunExclusive(ctx context.Context, name string, fn func(ctx context.Context) error) (bool, error) {
	if d == nil || d.Gateway() == nil {
		return false, fmt.Errorf("sqladapter: RunExclusive on nil DB")
	}
	if name == "" || fn == nil {
		return false, fmt.Errorf("sqladapter: RunExclusive requires a name and fn")
	}
	switch d.Driver {
	case DriverPostgres, DriverSQLite:
	default:
		return false, fmt.Errorf("sqladapter: RunExclusive is not supported on %s", d.Driver)
	}
	ran := false
	err := d.InTx(ctx, func(ctx context.Context) error {
		if d.Driver == DriverPostgres {
			var got bool
			if err := d.Gateway().QueryRow(ctx, `SELECT pg_try_advisory_xact_lock($1)`, []any{lockKey(name)}).Scan(&got); err != nil {
				return fmt.Errorf("sqladapter: RunExclusive %q: %w", name, err)
			}
			if !got {
				return nil
			}
		}
		ran = true
		return fn(ctx)
	})
	return ran, err
}

// lockKey maps a lock name to the bigint key of a Postgres advisory lock.
func lockKey(name string) int64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte("nitro:lock:" + name))
	return int64(h.Sum64())
}

var reFuncName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*(\.[A-Za-z_][A-Za-z0-9_]*)?$`)

// Call runs SELECT fn(args…) and discards the result: database functions that
// do work (maintenance, SECURITY DEFINER helpers). fn is a function name,
// optionally schema-qualified; it is validated, never interpolated from user
// input. Joins the transaction of ctx and its TxScope, like any statement.
// Postgres, MySQL and MariaDB.
//
//	err := db.Call(ctx, "maintain_partitions")
//	err := db.Call(ctx, "audit.purge_before", cutoff)
func (d *DB) Call(ctx context.Context, fn string, args ...any) error {
	if d == nil || d.Gateway() == nil {
		return fmt.Errorf("sqladapter: Call on nil DB")
	}
	if !reFuncName.MatchString(fn) {
		return fmt.Errorf("sqladapter: Call: invalid function name %q", fn)
	}
	ph := make([]string, len(args))
	switch d.Driver {
	case DriverPostgres:
		for i := range args {
			ph[i] = fmt.Sprintf("$%d", i+1)
		}
	case DriverMySQL, DriverMariaDB:
		for i := range args {
			ph[i] = "?"
		}
	default:
		return fmt.Errorf("sqladapter: Call is not supported on %s", d.Driver)
	}
	_, err := d.Gateway().Exec(ctx, "call", "SELECT "+fn+"("+strings.Join(ph, ", ")+")", args)
	return err
}
