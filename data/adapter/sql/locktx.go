package sqladapter

import (
	"context"
	"fmt"
	"slices"

	"github.com/rodrigocelsius/go-nitro/core/v3/domain"
)

// LockTx takes blocking transaction locks on names, inside the transaction of
// ctx: a second transaction asking for any of the same names waits until the
// first commits or rolls back. Use it to serialize read-check-write sequences
// that a unique index cannot express (one schedule per person and day, a
// capacity counted across rows):
//
//	err := db.InTx(ctx, func(ctx context.Context) error {
//	    if err := db.LockTx(ctx, "person:"+a, "person:"+b); err != nil {
//	        return err
//	    }
//	    // read, check, write
//	})
//
// Names are deduplicated and taken in sorted order, so two transactions
// locking the same set never deadlock each other. Prefix names with the tenant
// when the resource is per tenant.
//
// Postgres takes pg_advisory_xact_lock (released on commit or rollback, works
// through PgBouncer in transaction mode). SQLite already serializes write
// transactions, so it is a no-op there. Other drivers are not supported.
// Outside a transaction it returns an error: the lock would be released at once.
func (d *DB) LockTx(ctx context.Context, names ...string) error {
	if d == nil || d.Gateway() == nil {
		return fmt.Errorf("sqladapter: LockTx on nil DB")
	}
	if len(names) == 0 {
		return nil
	}
	if ctx == nil || !domain.InTx(ctx) {
		return fmt.Errorf("sqladapter: LockTx outside a transaction (use it inside db.InTx)")
	}
	switch d.Driver {
	case DriverSQLite:
		return nil
	case DriverPostgres:
	default:
		return fmt.Errorf("sqladapter: LockTx is not supported on %s", d.Driver)
	}
	for _, name := range slices.Compact(slices.Sorted(slices.Values(names))) {
		if name == "" {
			return fmt.Errorf("sqladapter: LockTx with an empty name")
		}
		if err := d.Call(ctx, "pg_advisory_xact_lock", lockKey(name)); err != nil {
			return fmt.Errorf("sqladapter: LockTx %q: %w", name, err)
		}
	}
	return nil
}
