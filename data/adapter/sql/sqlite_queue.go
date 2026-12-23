package sqladapter

import (
	"context"
	"strings"
	"sync"
	"time"
)

// writeQueue hands the write lock of a SQLite file over in order.
//
// SQLite allows one writer at a time. Left to it, waiters poll the lock with a
// back-off and no fairness, so under load one of them can lose every round
// until busy_timeout expires ("database is locked"). Every write of the pool,
// transactions and single statements alike, waits here first; nothing is
// serialized that SQLite would run in parallel. A nil queue (other databases,
// SQLite in memory) does nothing.
type writeQueue chan struct{}

// statementWait bounds the wait of a single statement. A write issued outside
// a transaction by the code that holds it open would wait for itself; past
// this time it goes to SQLite, which answers "database is locked".
const statementWait = 10 * time.Second

func newWriteQueue() writeQueue { return make(writeQueue, 1) }

// begin waits for the turn of a transaction. release may be called repeatedly.
func (q writeQueue) begin(ctx context.Context) (release func(), err error) {
	if q == nil {
		return func() {}, nil
	}
	select {
	case q <- struct{}{}:
		return sync.OnceFunc(func() { <-q }), nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// statement waits for the turn of a single write.
func (q writeQueue) statement(ctx context.Context) (release func(), err error) {
	if q == nil {
		return func() {}, nil
	}
	select { // free: no timer
	case q <- struct{}{}:
		return sync.OnceFunc(func() { <-q }), nil
	default:
	}
	wait, cancel := context.WithTimeout(ctx, statementWait)
	defer cancel()
	release, err = q.begin(wait)
	if err != nil && ctx.Err() == nil {
		return func() {}, nil
	}
	return release, err
}

// writesRows reports whether a statement run as a query writes
// (INSERT … RETURNING and the like).
func writesRows(query string) bool {
	q := strings.ToUpper(strings.TrimSpace(query))
	for _, verb := range []string{"INSERT", "UPDATE", "DELETE", "REPLACE"} {
		if strings.HasPrefix(q, verb) || (strings.HasPrefix(q, "WITH") && strings.Contains(q, verb+" ")) {
			return true
		}
	}
	return false
}
