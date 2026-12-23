package sqlstore_test

import (
	"context"
	"fmt"
	"os"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	sqladapter "github.com/rodrigocelsius/go-nitro/data/adapter/sql/v3"
	"github.com/rodrigocelsius/go-nitro/modules/notify/sqlstore/v3"
	"github.com/rodrigocelsius/go-nitro/modules/notify/v3"
	"github.com/rodrigocelsius/go-nitro/modules/notify/v3/notifytest"
)

var ctx = context.Background()

func openSQLite(t *testing.T) *sqladapter.DB {
	t.Helper()
	db, err := sqladapter.OpenTestFile(ctx, t.TempDir()+"/notify.db")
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
	prefix := fmt.Sprintf("n%d_%d_", time.Now().UnixNano()%1_000_000, pgSeq.Add(1))
	t.Cleanup(func() {
		for _, tbl := range []string{"rate_slots", "devices", "chat_targets", "preferences", "feed", "deliveries", "notifications", "schema_migrations"} {
			_, _ = sqlstore.StdDB(db).ExecContext(context.Background(), "DROP TABLE IF EXISTS "+prefix+tbl+" CASCADE")
		}
	})
	return db, prefix
}

func TestSQLiteConformance(t *testing.T) {
	notifytest.StoreSuite(t, func(t *testing.T) notify.Store {
		db := openSQLite(t)
		if err := sqlstore.Migrate(ctx, db); err != nil {
			t.Fatal(err)
		}
		return sqlstore.New(db)
	})
}

func TestPostgresConformance(t *testing.T) {
	notifytest.StoreSuite(t, func(t *testing.T) notify.Store {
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
		if err := sqlstore.Migrate(ctx, db, sqlstore.WithPrefix("alerts_")); err != nil {
			t.Fatal(err)
		}
	}
	var n int
	if err := sqlstore.StdDB(db).QueryRowContext(ctx, "SELECT COUNT(*) FROM alerts_feed").Scan(&n); err != nil {
		t.Fatal(err)
	}
	if _, err := sqlstore.Migrations(sqlstore.Postgres, "Bad-Prefix"); err == nil {
		t.Fatal("invalid prefix accepted")
	}
}

var types = notify.Define(fstest.MapFS{"x.y/chat.txt": {Data: []byte("hi")}, "x.y/inapp.txt": {Data: []byte("hi\nthere")}},
	notify.Type("x.y", notify.Channels(notify.Chat, notify.InApp)))

// TestDispatchersOnPostgres runs 4 Notify (4 workers each) over one
// Postgres database: every delivery is made exactly once.
func TestDispatchersOnPostgres(t *testing.T) {
	db, prefix := openPostgres(t)
	if err := sqlstore.Migrate(ctx, db, sqlstore.WithPrefix(prefix)); err != nil {
		t.Fatal(err)
	}
	ch := notifytest.NewChannel(notify.Chat)
	var ns []*notify.Notify
	for range 4 {
		n, err := notify.New(notify.Config{Secret: notifytest.Secret, Workers: 4, PollInterval: 10 * time.Millisecond, RateLimit: 10_000},
			notify.WithStore(sqlstore.New(db, sqlstore.WithPrefix(prefix))), notify.WithTypes(types), notify.WithChannel(ch))
		if err != nil {
			t.Fatal(err)
		}
		ns = append(ns, n)
	}
	const total = 300
	for i := range total {
		// Inside the app's transaction, as an outbox.
		err := db.InTx(ctx, func(ctx context.Context) error {
			_, err := ns[i%4].Send(ctx, "x.y", notify.To(fmt.Sprint("r", i%9)), nil, notify.Tenant("t1"))
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	for _, n := range ns {
		go func() { _ = n.Start(runCtx); done <- struct{}{} }()
	}
	deadline := time.Now().Add(60 * time.Second)
	for len(ch.Messages()) < total && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	time.Sleep(100 * time.Millisecond)
	cancel()
	for range ns {
		<-done
	}
	seen := map[string]int{}
	for _, m := range ch.Messages() {
		seen[m.ID]++
	}
	if len(seen) != total || len(ch.Messages()) != total {
		t.Fatalf("%d distinct of %d messages, want %d", len(seen), len(ch.Messages()), total)
	}
	unread := 0
	for i := range 9 {
		c, _ := ns[0].Store().UnreadCount(ctx, "t1", fmt.Sprint("r", i))
		unread += c
	}
	if unread != total {
		t.Fatalf("feed items %d, want %d", unread, total)
	}
}

func TestOutboxRollback(t *testing.T) {
	db := openSQLite(t)
	if err := sqlstore.Migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	n, err := notify.New(notify.Config{Secret: notifytest.Secret}, notify.WithStore(sqlstore.New(db)), notify.WithTypes(types),
		notify.WithChannel(notifytest.NewChannel(notify.Chat)))
	if err != nil {
		t.Fatal(err)
	}
	var id string
	_ = db.InTx(ctx, func(ctx context.Context) error {
		got, err := n.Send(ctx, "x.y", notify.To("ana"), nil)
		if err != nil {
			t.Fatal(err)
		}
		id = got[0].ID
		return fmt.Errorf("business rule failed")
	})
	if _, err := n.Store().NotificationByID(ctx, id); err == nil {
		t.Fatal("notification survived the app's rollback")
	}
	if c, _ := n.Store().UnreadCount(ctx, "", "ana"); c != 0 {
		t.Fatal("feed item survived the app's rollback")
	}
}
