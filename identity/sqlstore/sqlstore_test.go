package sqlstore_test

import (
	"context"
	"fmt"
	"os"
	"sync/atomic"
	"testing"
	"time"

	sqladapter "github.com/rodrigocelsius/go-nitro/data/adapter/sql/v2"
	"github.com/rodrigocelsius/go-nitro/identity/sqlstore/v2"
	"github.com/rodrigocelsius/go-nitro/identity/v2"
	"github.com/rodrigocelsius/go-nitro/identity/v2/identitytest"
)

var ctx = context.Background()

func openSQLite(t *testing.T) *sqladapter.DB {
	t.Helper()
	db, err := sqladapter.OpenTestFile(ctx, t.TempDir()+"/identity.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	return db
}

var pgSeq atomic.Int64

// openPostgres returns a database and a fresh table prefix per call, so each
// suite case starts empty; skipped without NITRO_TEST_POSTGRES_URL.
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
	prefix := fmt.Sprintf("t%d_%d_", time.Now().UnixNano()%1_000_000, pgSeq.Add(1))
	t.Cleanup(func() {
		for _, tbl := range []string{"audit", "role_assignments", "sessions", "tokens", "accounts", "schema_migrations"} {
			_, _ = sqlstore.StdDB(db).ExecContext(context.Background(), "DROP TABLE IF EXISTS "+prefix+tbl+" CASCADE")
		}
	})
	return db, prefix
}

func TestSQLiteConformance(t *testing.T) {
	identitytest.StoreSuite(t, func(t *testing.T) identity.Store {
		db := openSQLite(t)
		if err := sqlstore.Migrate(ctx, db); err != nil {
			t.Fatal(err)
		}
		return sqlstore.New(db)
	})
}

func TestPostgresConformance(t *testing.T) {
	identitytest.StoreSuite(t, func(t *testing.T) identity.Store {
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
		if err := sqlstore.Migrate(ctx, db, sqlstore.WithPrefix("idp_")); err != nil {
			t.Fatal(err)
		}
	}
	var n int
	if err := sqlstore.StdDB(db).QueryRowContext(ctx, "SELECT COUNT(*) FROM idp_accounts").Scan(&n); err != nil {
		t.Fatalf("prefixed table: %v", err)
	}
	if _, err := sqlstore.Migrations(sqlstore.SQLite, "Bad-Prefix;"); err == nil {
		t.Fatal("invalid prefix accepted")
	}
	if _, err := sqlstore.Migrations("oracle", "auth_"); err == nil {
		t.Fatal("unknown dialect accepted")
	}
}

// TestFlowsOnSQL runs the main flows end to end on SQLite.
func TestFlowsOnSQL(t *testing.T) {
	db := openSQLite(t)
	if err := sqlstore.Migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	flows(t, sqlstore.New(db))
}

func TestFlowsOnPostgres(t *testing.T) {
	db, prefix := openPostgres(t)
	if err := sqlstore.Migrate(ctx, db, sqlstore.WithPrefix(prefix)); err != nil {
		t.Fatal(err)
	}
	flows(t, sqlstore.New(db, sqlstore.WithPrefix(prefix)))
}

func flows(t *testing.T, store identity.Store) {
	t.Helper()
	var profiles []string
	k := identitytest.New(t, identity.Config{Audit: true}, identity.WithStore(store), identity.WithHooks(identity.Hooks{
		OnRegister: func(_ context.Context, a *identity.Account) error { profiles = append(profiles, a.ID); return nil },
	}))
	const pw = "correct horse battery"
	m := identity.Meta{IP: "203.0.113.1", UserAgent: "test"}
	if err := k.ID.Register(ctx, identity.RegisterInput{Email: "ana@example.com", Password: pw, Name: "Ana"}, m); err != nil {
		t.Fatal(err)
	}
	k.ID.Flush()
	if err := k.ID.VerifyEmail(ctx, k.Mailer.Token("ana@example.com", identity.MailVerifyEmail)); err != nil {
		t.Fatal(err)
	}
	c, err := k.ID.Login(ctx, identity.LoginInput{Email: "ana@example.com", Password: pw, Kind: identity.KindToken}, m)
	if err != nil {
		t.Fatal(err)
	}
	k.Clock.Advance(time.Minute)
	c2, err := k.ID.Refresh(ctx, c.RefreshToken, m)
	if err != nil {
		t.Fatal(err)
	}
	k.Clock.Advance(time.Minute)
	if _, err := k.ID.Refresh(ctx, c.RefreshToken, m); err == nil {
		t.Fatal("refresh reuse accepted")
	}
	if _, err := k.ID.AuthenticateBearer(ctx, c2.AccessToken); err == nil {
		t.Fatal("session survived refresh reuse")
	}
	c3, err := k.ID.Login(ctx, identity.LoginInput{Email: "ana@example.com", Password: pw, Kind: identity.KindCookie}, m)
	if err != nil {
		t.Fatal(err)
	}
	p, err := k.ID.AuthenticateCookie(ctx, c3.CookieValue)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := k.ID.ChangePassword(ctx, p, pw, "a brand new passphrase", m); err != nil {
		t.Fatal(err)
	}
	ev, err := k.ID.Activity(ctx, p, 10)
	if err != nil || len(ev) < 4 || ev[0].Type != identity.EventPasswordChanged {
		t.Fatalf("activity = %v, %v", ev, err)
	}
	if len(profiles) != 1 {
		t.Fatalf("OnRegister calls: %d", len(profiles))
	}
}
