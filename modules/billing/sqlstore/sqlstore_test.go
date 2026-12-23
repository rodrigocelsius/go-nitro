package sqlstore_test

import (
	"context"
	"fmt"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rodrigocelsius/go-nitro/modules/billing/sqlstore/v3"
	"github.com/rodrigocelsius/go-nitro/modules/billing/v3"
	"github.com/rodrigocelsius/go-nitro/modules/billing/v3/billingtest"
	sqladapter "github.com/rodrigocelsius/go-nitro/data/adapter/sql/v3"
)

var ctx = context.Background()

func openSQLite(t *testing.T) *sqladapter.DB {
	t.Helper()
	db, err := sqladapter.OpenTestFile(ctx, t.TempDir()+"/billing.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	return db
}

var pgSeq atomic.Int64

var tables = []string{"locks", "events", "provider_events", "notices", "invoice_seqs", "invoices", "credits", "coupons", "charges",
	"usage", "subscriptions", "prices", "customers", "schema_migrations"}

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
	prefix := fmt.Sprintf("b%d_%d_", time.Now().UnixNano()%1_000_000, pgSeq.Add(1))
	t.Cleanup(func() {
		for _, tbl := range tables {
			_, _ = sqlstore.StdDB(db).ExecContext(context.Background(), "DROP TABLE IF EXISTS "+prefix+tbl+" CASCADE")
		}
	})
	return db, prefix
}

func TestSQLiteConformance(t *testing.T) {
	billingtest.StoreSuite(t, func(t *testing.T) billing.Store {
		db := openSQLite(t)
		if err := sqlstore.Migrate(ctx, db); err != nil {
			t.Fatal(err)
		}
		return sqlstore.New(db)
	})
}

func TestPostgresConformance(t *testing.T) {
	billingtest.StoreSuite(t, func(t *testing.T) billing.Store {
		db, prefix := openPostgres(t)
		if err := sqlstore.Migrate(ctx, db, sqlstore.WithPrefix(prefix)); err != nil {
			t.Fatal(err)
		}
		return sqlstore.New(db, sqlstore.WithPrefix(prefix))
	})
}

func TestMigrationsAndPrefix(t *testing.T) {
	for _, d := range []sqlstore.Dialect{sqlstore.Postgres, sqlstore.SQLite} {
		if _, err := sqlstore.Migrations(d, "bil_"); err != nil {
			t.Fatal(d, err)
		}
	}
	for _, bad := range []string{"", "Bil_", "x; DROP TABLE y", "1a_"} {
		if _, err := sqlstore.Migrations(sqlstore.SQLite, bad); err == nil {
			t.Fatalf("prefix %q accepted", bad)
		}
	}
	db := openSQLite(t)
	for range 2 { // idempotent
		if err := sqlstore.Migrate(ctx, db); err != nil {
			t.Fatal(err)
		}
	}
}

// The whole billing flow on real Postgres: concurrent rounds in two
// replicas issue and charge every invoice once, numbers are unique, and a
// failed transaction of the app rolls billing's changes back.
func TestPostgresFlow(t *testing.T) {
	db, prefix := openPostgres(t)
	if err := sqlstore.Migrate(ctx, db, sqlstore.WithPrefix(prefix)); err != nil {
		t.Fatal(err)
	}
	store := sqlstore.New(db, sqlstore.WithPrefix(prefix))
	clock := billingtest.NewClock()
	pay := billingtest.NewProvider()
	plans := billing.Define(billing.Plan("pro", billing.Monthly("BRL", 49_00),
		billing.Metered("api_calls", "call", billing.PerUnit("BRL", 1_000))))
	mk := func() *billing.Billing {
		b, err := billing.New(billing.Config{}, billing.WithPlans(plans), billing.WithStore(store), billing.WithProvider(pay),
			billing.WithClock(clock.Now))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	b1, b2 := mk(), mk()
	const owners = 20
	for i := range owners {
		o := fmt.Sprintf("t%d", i)
		if _, err := b1.EnsureCustomer(ctx, o, billing.CustomerInput{Name: "Team"}); err != nil {
			t.Fatal(err)
		}
		if _, err := b1.Subscribe(ctx, o, "pro", billing.Month); err != nil {
			t.Fatal(err)
		}
		if _, err := b1.RecordUsage(ctx, o, "api_calls", 1_000_000, "k1"); err != nil {
			t.Fatal(err)
		}
	}
	clock.Advance(31 * 24 * time.Hour)
	var wg sync.WaitGroup
	for i := range 8 {
		b := b1
		if i%2 == 1 {
			b = b2
		}
		wg.Go(func() {
			if _, err := b.RunRound(ctx); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if _, err := b1.RunRound(ctx); err != nil {
		t.Fatal(err)
	}
	numbers := map[string]bool{}
	for i := range owners {
		invs, err := b1.Invoices(ctx, fmt.Sprintf("t%d", i), "", "", 10)
		if err != nil || len(invs) != 1 {
			t.Fatalf("t%d: %d invoices %v", i, len(invs), err)
		}
		inv := invs[0]
		if inv.Total != 50_00 || inv.Status != billing.InvoicePaid || pay.Charges(inv.ID) != 1 || numbers[inv.Number] {
			t.Fatalf("t%d: %+v (%d charges)", i, inv, pay.Charges(inv.ID))
		}
		numbers[inv.Number] = true
	}
	// The app's transaction fails after billing wrote: nothing stays.
	err := db.InTx(ctx, func(ctx context.Context) error {
		if _, err := b1.AddCharge(ctx, "t0", billing.ChargeInput{Description: "Add-on", Amount: 10_00}); err != nil {
			return err
		}
		return fmt.Errorf("app failed")
	})
	if err == nil {
		t.Fatal("no error")
	}
	if list, _ := store.PendingCharges(ctx, mustCustomer(t, b1, "t0")); len(list) != 0 {
		t.Fatal("charge kept after the app's rollback")
	}
	n, err := b1.DeliverEvents(ctx)
	if err != nil || n == 0 {
		t.Fatal(n, err)
	}
}

func mustCustomer(t *testing.T, b *billing.Billing, owner string) string {
	c, err := b.Customer(ctx, owner)
	if err != nil {
		t.Fatal(err)
	}
	return c.ID
}
