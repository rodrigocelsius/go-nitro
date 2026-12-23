package sqlstore_test

import (
	"context"
	"fmt"
	"os"
	"sync/atomic"
	"testing"
	"time"

	sqladapter "github.com/rodrigocelsius/go-nitro/data/adapter/sql/v3"
	"github.com/rodrigocelsius/go-nitro/modules/webhooks/sqlstore/v3"
	"github.com/rodrigocelsius/go-nitro/modules/webhooks/v3"
	"github.com/rodrigocelsius/go-nitro/modules/webhooks/v3/webhookstest"
)

var ctx = context.Background()

func openSQLite(t *testing.T) *sqladapter.DB {
	t.Helper()
	db, err := sqladapter.OpenTestFile(ctx, t.TempDir()+"/webhooks.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	return db
}

var pgSeq atomic.Int64

func openPostgres(t *testing.T) (*sqladapter.DB, string) {
	t.Helper()
	url := os.Getenv("NITRO_TEST_POSTGRES_URL")
	if url == "" {
		t.Skip("NITRO_TEST_POSTGRES_URL not set")
	}
	db, err := sqladapter.Open(ctx, "postgresql", url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	prefix := fmt.Sprintf("w%d_%d_", time.Now().UnixNano()%1_000_000, pgSeq.Add(1))
	t.Cleanup(func() {
		for _, tbl := range []string{"seen", "attempts", "deliveries", "messages", "endpoints", "schema_migrations"} {
			_, _ = sqlstore.StdDB(db).ExecContext(context.Background(), "DROP TABLE IF EXISTS "+prefix+tbl+" CASCADE")
		}
	})
	return db, prefix
}

func TestSQLiteConformance(t *testing.T) {
	webhookstest.StoreSuite(t, func(t *testing.T) webhooks.Store {
		db := openSQLite(t)
		if err := sqlstore.Migrate(ctx, db); err != nil {
			t.Fatal(err)
		}
		return sqlstore.New(db)
	})
}

func TestPostgresConformance(t *testing.T) {
	webhookstest.StoreSuite(t, func(t *testing.T) webhooks.Store {
		db, prefix := openPostgres(t)
		if err := sqlstore.Migrate(ctx, db, sqlstore.WithPrefix(prefix)); err != nil {
			t.Fatal(err)
		}
		return sqlstore.New(db, sqlstore.WithPrefix(prefix))
	})
}

func TestMigrateIsIdempotentAndPrefixed(t *testing.T) {
	db := openSQLite(t)
	for range 2 {
		if err := sqlstore.Migrate(ctx, db, sqlstore.WithPrefix("hooks_")); err != nil {
			t.Fatal(err)
		}
	}
	var n int
	if err := sqlstore.StdDB(db).QueryRowContext(ctx, "SELECT COUNT(*) FROM hooks_endpoints").Scan(&n); err != nil {
		t.Fatal(err)
	}
	if _, err := sqlstore.Migrations(sqlstore.Postgres, "Bad-Prefix"); err == nil {
		t.Fatal("invalid prefix accepted")
	}
}

// TestDispatchersOnPostgres runs 4 Webhooks (4 workers each) over one
// Postgres database: every message is delivered exactly once.
func TestDispatchersOnPostgres(t *testing.T) {
	db, prefix := openPostgres(t)
	if err := sqlstore.Migrate(ctx, db, sqlstore.WithPrefix(prefix)); err != nil {
		t.Fatal(err)
	}
	events := webhooks.Define(webhooks.Event("order.created", "", nil))
	rcv := webhookstest.NewReceiver(t)
	var whs []*webhooks.Webhooks
	for range 4 {
		wh, err := webhooks.New(webhooks.Config{Secret: webhookstest.Secret, Development: true, Workers: 4, PollInterval: 10 * time.Millisecond},
			webhooks.WithStore(sqlstore.New(db, sqlstore.WithPrefix(prefix))), webhooks.WithCatalog(events))
		if err != nil {
			t.Fatal(err)
		}
		whs = append(whs, wh)
	}
	if _, err := whs[0].CreateEndpoint(ctx, "t1", webhooks.EndpointInput{URL: rcv.URL}); err != nil {
		t.Fatal(err)
	}
	const total = 300
	for i := range total {
		// Half inside the app's transaction, as an outbox.
		err := db.InTx(ctx, func(ctx context.Context) error {
			_, err := whs[i%4].Publish(ctx, "t1", "order.created", map[string]int{"i": i})
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	for _, wh := range whs {
		go func() { _ = wh.Start(runCtx); done <- struct{}{} }()
	}
	deadline := time.Now().Add(60 * time.Second)
	for rcv.Count() < total && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	time.Sleep(100 * time.Millisecond)
	cancel()
	for range whs {
		<-done
	}
	seen := map[string]int{}
	for _, r := range rcv.Requests() {
		seen[r.ID()]++
	}
	if len(seen) != total || rcv.Count() != total {
		t.Fatalf("%d distinct of %d requests, want %d", len(seen), rcv.Count(), total)
	}
}

func TestOutboxRollback(t *testing.T) {
	db := openSQLite(t)
	if err := sqlstore.Migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	wh, err := webhooks.New(webhooks.Config{Secret: webhookstest.Secret}, webhooks.WithStore(sqlstore.New(db)),
		webhooks.WithCatalog(webhooks.Define(webhooks.Event("order.created", "", nil))))
	if err != nil {
		t.Fatal(err)
	}
	var id string
	_ = db.InTx(ctx, func(ctx context.Context) error {
		m, err := wh.Publish(ctx, "t1", "order.created", nil)
		if err != nil {
			t.Fatal(err)
		}
		id = m.ID
		return fmt.Errorf("business rule failed")
	})
	if _, err := wh.Store().MessageByID(ctx, id); err == nil {
		t.Fatal("message survived the app's rollback")
	}
}
