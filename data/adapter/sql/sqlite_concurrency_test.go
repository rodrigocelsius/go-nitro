package sqladapter_test

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	sqladapter "github.com/rodrigocelsius/go-nitro/data/adapter/sql/v3"
)

// Concurrent writers on a SQLite file must queue on the lock (busy_timeout +
// WAL by default) instead of failing with "database is locked".
func TestSQLiteFile_ConcurrentWritersDoNotFail(t *testing.T) {
	ctx := context.Background()
	db, err := sqladapter.Open(ctx, "sqlite", "file:"+filepath.Join(t.TempDir(), "c.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := execRaw(ctx, db, txSchema); err != nil {
		t.Fatal(err)
	}
	sales := sqladapter.StoreFor[TxSale](db)
	var wg sync.WaitGroup
	errs := make(chan error, 64)
	for i := 0; i < 64; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- db.InTx(ctx, func(ctx context.Context) error {
				_, err := sales.CreateOne(ctx, &TxSale{Customer: "c"})
				return err
			})
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent write failed: %v", err)
		}
	}
	if n := countRows[TxSale](t, db); n != 64 {
		t.Fatalf("rows = %d, want 64", n)
	}
}

// Single statements queue with the transactions: writers of both kinds against
// each other must all get their turn, well before busy_timeout.
func TestSQLiteFile_StatementsAndTransactionsShareTheQueue(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	db, err := sqladapter.Open(ctx, "sqlite", "file:"+filepath.Join(t.TempDir(), "q.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := execRaw(ctx, db, txSchema); err != nil {
		t.Fatal(err)
	}
	sales := sqladapter.StoreFor[TxSale](db)
	const writers, each = 8, 25
	var wg sync.WaitGroup
	for w := range writers {
		wg.Go(func() {
			for range each {
				write := func(ctx context.Context) error {
					_, err := sales.CreateOne(ctx, &TxSale{Customer: "c"})
					return err
				}
				var err error
				if w%2 == 0 {
					err = write(ctx)
				} else {
					err = db.InTx(ctx, write)
				}
				if err != nil {
					t.Errorf("writer %d: %v", w, err)
					return
				}
			}
		})
	}
	wg.Wait()
	if n := countRows[TxSale](t, db); n != writers*each {
		t.Fatalf("rows = %d, want %d", n, writers*each)
	}
}

// The turn comes back after an error, a rollback and a canceled wait.
func TestSQLiteFile_QueueIsReleased(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	db, err := sqladapter.Open(ctx, "sqlite", "file:"+filepath.Join(t.TempDir(), "r.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := execRaw(ctx, db, txSchema); err != nil {
		t.Fatal(err)
	}
	if err := execRaw(ctx, db, "INSERT INTO missing_table VALUES (1)"); err == nil {
		t.Fatal("want an error")
	}
	if _, err := db.Gateway().Query(ctx, "INSERT INTO missing_table VALUES (1) RETURNING 1", nil); err == nil {
		t.Fatal("want an error")
	}
	boom := errors.New("boom")
	if err := db.InTx(ctx, func(context.Context) error { return boom }); !errors.Is(err, boom) {
		t.Fatal(err)
	}
	sales := sqladapter.StoreFor[TxSale](db)
	if err := db.InTx(ctx, func(context.Context) error {
		short, stop := context.WithTimeout(context.Background(), 50*time.Millisecond)
		defer stop()
		if _, err := sales.CreateOne(short, &TxSale{Customer: "outside"}); err == nil {
			t.Error("a write outside the open transaction must not get in")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := sales.CreateOne(ctx, &TxSale{Customer: "after"}); err != nil {
		t.Fatal(err)
	}
}
