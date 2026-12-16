package pgx_test

import (
	"context"
	"os"
	"testing"

	pgxadapter "github.com/rodrigocelsius/go-nitro/data/adapter/pgx/v2"
	"github.com/rodrigocelsius/go-nitro/domain/v2"
)

// TestWithSetLocal_RowLevelSecurity runs against PG_URL (also through
// PgBouncer in transaction mode: PG_URL=…:6432/db?pgbouncer=true).
func TestWithSetLocal_RowLevelSecurity(t *testing.T) {
	dsn := os.Getenv("PG_URL")
	if dsn == "" {
		t.Skip("PG_URL not set; skipping integration tests")
	}
	ctx := context.Background()
	db, err := pgxadapter.Open(ctx, dsn, pgxadapter.WithSetLocal(func(ctx context.Context) map[string]string {
		return map[string]string{"app.tenant_id": domain.TenantFrom(ctx)}
	}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	g := db.Gateway

	ddl := []string{
		`DROP TABLE IF EXISTS nitro_rls_probe`,
		`CREATE TABLE nitro_rls_probe (tenant_id uuid NOT NULL, name text NOT NULL)`,
		`ALTER TABLE nitro_rls_probe ENABLE ROW LEVEL SECURITY`,
		`ALTER TABLE nitro_rls_probe FORCE ROW LEVEL SECURITY`,
		`CREATE POLICY tenant ON nitro_rls_probe
		   USING (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::uuid)
		   WITH CHECK (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::uuid)`,
	}
	for _, s := range ddl {
		if _, err := g.Exec(ctx, "ddl", s, nil); err != nil {
			t.Fatal(s, err)
		}
	}
	t.Cleanup(func() { _, _ = g.Exec(context.Background(), "ddl", `DROP TABLE IF EXISTS nitro_rls_probe`, nil) })

	const ta, tb = "00000000-0000-7000-8000-00000000000a", "00000000-0000-7000-8000-00000000000b"
	a := domain.WithTenant(ctx, ta)
	b := domain.WithTenant(ctx, tb)

	// Implicit transactions (no InTx) and an explicit one.
	if _, err := g.Exec(a, "insert", `INSERT INTO nitro_rls_probe VALUES ($1, 'a1')`, []any{ta}); err != nil {
		t.Fatal(err)
	}
	if err := g.InTx(b, func(ctx context.Context) error {
		for _, n := range []string{"b1", "b2"} {
			if _, err := g.Exec(ctx, "insert", `INSERT INTO nitro_rls_probe VALUES ($1, $2)`, []any{tb, n}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	count := func(ctx context.Context) int {
		var n int
		if err := g.QueryRow(ctx, `SELECT count(*) FROM nitro_rls_probe`, nil).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if got := count(a); got != 1 {
		t.Fatalf("tenant A sees %d rows, want 1", got)
	}
	if got := count(b); got != 2 {
		t.Fatalf("tenant B sees %d rows, want 2", got)
	}
	if got := count(ctx); got != 0 {
		t.Fatalf("no tenant sees %d rows, want 0 (policy fails closed)", got)
	}
	rows, err := g.Query(b, `SELECT name FROM nitro_rls_probe ORDER BY name`, nil)
	if err != nil || len(rows) != 2 {
		t.Fatalf("Query as B: %v rows=%v", err, rows)
	}
	cur, err := g.QueryCursor(a, `SELECT name FROM nitro_rls_probe`, nil)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for cur.Next() {
		n++
	}
	cur.Close()
	if n != 1 {
		t.Fatalf("QueryCursor as A: %d rows, want 1", n)
	}
	// Writing into another tenant is refused by WITH CHECK.
	_, err = g.Exec(a, "insert", `INSERT INTO nitro_rls_probe VALUES ($1, 'intruder')`, []any{tb})
	if err == nil {
		t.Fatal("insert into tenant B as A must fail")
	}
	if got := count(b); got != 2 {
		t.Fatalf("tenant B has %d rows after the refused insert", got)
	}
	// The setting never leaks to the next statement on a pooled connection.
	for i := 0; i < 20; i++ {
		_ = count(a)
		if got := count(ctx); got != 0 {
			t.Fatalf("iteration %d: setting leaked, no-tenant sees %d rows", i, got)
		}
	}
}
