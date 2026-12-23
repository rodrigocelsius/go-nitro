//go:build integration

package sqladapter_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rodrigocelsius/go-nitro/core/v3/queue"
	sqladapter "github.com/rodrigocelsius/go-nitro/data/adapter/sql/v3"
)

func abrirFila(t *testing.T) (*sqladapter.DB, context.Context) {
	dsn := os.Getenv("NITRO_PG_DSN")
	if dsn == "" {
		t.Skip("set NITRO_PG_DSN")
	}
	ctx := context.Background()
	db, err := sqladapter.Open(ctx, "postgresql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	_ = db.Pgx().ExecSQL(ctx, `DROP TABLE IF EXISTS nitro_queue`)
	if err := sqladapter.NewQueue(db, sqladapter.QueueConfig{}).EnsureSchema(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Pgx().ExecSQL(ctx, `DROP TABLE IF EXISTS nitro_queue`) })
	return db, ctx
}

func esperar(t *testing.T, cond func() bool) {
	t.Helper()
	for i := 0; i < 100; i++ {
		if cond() {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("timeout")
}

// Publish joins the transaction; rollback leaves nothing. Delivered once with
// metadata and the Context hook; success deletes the row.
func TestQueue_TransactionalPublishAndDelivery(t *testing.T) {
	db, ctx := abrirFila(t)
	type ctxKey struct{}
	q := sqladapter.NewQueue(db, sqladapter.QueueConfig{Poll: 20 * time.Millisecond,
		Context: func(ctx context.Context, m *queue.Message) context.Context {
			return context.WithValue(ctx, ctxKey{}, m.Metadata["tenant_id"])
		}})
	var got []string
	var mu sync.Mutex
	_ = q.Subscribe("emails", func(ctx context.Context, m *queue.Message) error {
		var p struct{ To string }
		_ = json.Unmarshal(m.Payload, &p)
		mu.Lock()
		got = append(got, p.To+"@"+ctx.Value(ctxKey{}).(string))
		mu.Unlock()
		return nil
	})
	_ = db.InTx(ctx, func(ctx context.Context) error {
		_ = q.Publish(ctx, "emails", map[string]string{"To": "rollback"})
		return errors.New("rollback")
	})
	if err := db.InTx(ctx, func(ctx context.Context) error {
		return q.PublishWithOptions(ctx, "emails", map[string]string{"To": "ana"}, queue.WithTenantID("t1"))
	}); err != nil {
		t.Fatal(err)
	}
	if err := q.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer q.Stop()
	esperar(t, func() bool { mu.Lock(); defer mu.Unlock(); return len(got) == 1 })
	esperar(t, func() bool { s, _ := q.Stats(ctx, "emails"); return s.Total == 0 })
	time.Sleep(100 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	if len(got) != 1 || got[0] != "ana@t1" {
		t.Fatalf("got %v", got)
	}
}

// A failing handler retries after the backoff and, out of retries, the message is dead.
func TestQueue_RetryAndDeadLetter(t *testing.T) {
	db, ctx := abrirFila(t)
	q := sqladapter.NewQueue(db, sqladapter.QueueConfig{Poll: 20 * time.Millisecond})
	var calls atomic.Int32
	_ = q.Subscribe("falha", func(context.Context, *queue.Message) error {
		calls.Add(1)
		return errors.New("indisponível")
	})
	if err := q.PublishWithOptions(ctx, "falha", 1, queue.WithMaxRetry(2)); err != nil {
		t.Fatal(err)
	}
	_ = q.Start(ctx)
	defer q.Stop()
	esperar(t, func() bool { return calls.Load() == 1 })
	time.Sleep(100 * time.Millisecond)
	if calls.Load() != 1 {
		t.Fatal("retried before the backoff")
	}
	// Skip the 10 s backoff.
	if err := db.Pgx().ExecSQL(ctx, `UPDATE nitro_queue SET available_at = now()`); err != nil {
		t.Fatal(err)
	}
	esperar(t, func() bool { return calls.Load() == 2 })
	esperar(t, func() bool { s, _ := q.Stats(ctx, "falha"); return s.Failed == 1 && s.Pending == 0 })
	_ = db.Pgx().ExecSQL(ctx, `UPDATE nitro_queue SET available_at = now()`)
	time.Sleep(150 * time.Millisecond)
	if calls.Load() != 2 {
		t.Fatalf("dead message ran again: %d", calls.Load())
	}
	if sqladapter.Backoff(1) != 10*time.Second || sqladapter.Backoff(3) != 40*time.Second || sqladapter.Backoff(30) != time.Hour {
		t.Fatal("backoff")
	}
}

// Several replicas share the table: each message runs exactly once.
func TestQueue_ReplicasEachMessageOnce(t *testing.T) {
	db, ctx := abrirFila(t)
	for i := 0; i < 200; i++ {
		if err := sqladapter.NewQueue(db, sqladapter.QueueConfig{}).Publish(ctx, "conta", i); err != nil {
			t.Fatal(err)
		}
	}
	var runs atomic.Int32
	seen := sync.Map{}
	var dup atomic.Int32
	h := func(_ context.Context, m *queue.Message) error {
		if _, loaded := seen.LoadOrStore(m.ID, true); loaded {
			dup.Add(1)
		}
		runs.Add(1)
		return nil
	}
	for r := 0; r < 3; r++ {
		q := sqladapter.NewQueue(db, sqladapter.QueueConfig{Poll: 10 * time.Millisecond, Batch: 7, Workers: 3})
		_ = q.Subscribe("conta", h)
		_ = q.Start(ctx)
		defer q.Stop()
	}
	esperar(t, func() bool { return runs.Load() >= 200 })
	time.Sleep(100 * time.Millisecond)
	if runs.Load() != 200 || dup.Load() != 0 {
		t.Fatalf("runs=%d dup=%d", runs.Load(), dup.Load())
	}
}
