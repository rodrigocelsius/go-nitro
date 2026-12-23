package pgx_test

import (
	"context"
	"os"
	"strings"
	"testing"

	pgxadapter "github.com/rodrigocelsius/go-nitro/data/adapter/pgx/v3"
	"github.com/rodrigocelsius/go-nitro/core/v3/domain"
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

// TestJSONValues_SimpleProtocol writes nitro JSON values through the simple protocol
// (pgbouncer=true): []byte parameters would be sent as bytea literals there.
func TestJSONValues_SimpleProtocol(t *testing.T) {
	dsn := os.Getenv("PG_URL")
	if dsn == "" {
		t.Skip("PG_URL not set; skipping integration tests")
	}
	ctx := context.Background()
	for _, mode := range []string{"extended", "simple"} {
		t.Run(mode, func(t *testing.T) {
			d := dsn
			if mode == "simple" {
				d = withQuery(d, "pgbouncer=true")
			}
			db, err := pgxadapter.Open(ctx, d)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(db.Close)
			g := db.Gateway
			var out string
			err = g.InTx(ctx, func(ctx context.Context) error {
				if _, err := g.Exec(ctx, "ddl", `CREATE TEMP TABLE nitro_json_probe (o jsonb, a jsonb, t json) ON COMMIT DROP`, nil); err != nil {
					return err
				}
				if _, err := g.Exec(ctx, "insert", `INSERT INTO nitro_json_probe VALUES ($1, $2, $3)`, []any{
					domain.JSON[map[string]any]{V: map[string]any{"n": 1, "s": "ação"}},
					domain.StringSlice{"a", "b"},
					domain.JSON[[]int]{V: []int{1}},
				}); err != nil {
					return err
				}
				return g.QueryRow(ctx, `SELECT o::text || a::text || t::text FROM nitro_json_probe`, nil).Scan(&out)
			})
			if err != nil {
				t.Fatal(err)
			}
			if want := `{"n": 1, "s": "ação"}["a", "b"][1]`; out != want {
				t.Fatalf("got %s, want %s", out, want)
			}
		})
	}
}

func withQuery(dsn, kv string) string {
	if strings.Contains(dsn, "?") {
		return dsn + "&" + kv
	}
	return dsn + "?" + kv
}

// TestUUIDValues_AsText reads uuid columns through the gateway (maps used by Store and
// Resource): they must come back as canonical text, not [16]byte.
func TestUUIDValues_AsText(t *testing.T) {
	dsn := os.Getenv("PG_URL")
	if dsn == "" {
		t.Skip("PG_URL not set; skipping integration tests")
	}
	ctx := context.Background()
	const id = "0193a000-0000-7000-8000-00000000000a"
	for _, mode := range []string{"extended", "simple"} {
		t.Run(mode, func(t *testing.T) {
			d := dsn
			if mode == "simple" {
				d = withQuery(d, "pgbouncer=true")
			}
			db, err := pgxadapter.Open(ctx, d)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(db.Close)
			rows, err := db.Gateway.Query(ctx, `SELECT $1::uuid AS id, NULL::uuid AS vazio`, []any{id})
			if err != nil {
				t.Fatal(err)
			}
			if len(rows) != 1 || rows[0]["id"] != id || rows[0]["vazio"] != nil {
				t.Fatalf("rows = %#v", rows)
			}
		})
	}
}

// TestInScope_SwitchesTenantInsideAnOpenTransaction: a transaction opened
// without a tenant (as a library's own) writes a tenant row through InScope,
// and the tenant is cleared again for the rest of the transaction.
func TestInScope_SwitchesTenantInsideAnOpenTransaction(t *testing.T) {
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
	for _, s := range []string{
		`DROP TABLE IF EXISTS nitro_scope_probe`,
		`CREATE TABLE nitro_scope_probe (tenant_id uuid NOT NULL, name text NOT NULL)`,
		`ALTER TABLE nitro_scope_probe ENABLE ROW LEVEL SECURITY`,
		`ALTER TABLE nitro_scope_probe FORCE ROW LEVEL SECURITY`,
		`CREATE POLICY tenant ON nitro_scope_probe
		   USING (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::uuid)
		   WITH CHECK (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::uuid)`,
	} {
		if _, err := g.Exec(ctx, "ddl", s, nil); err != nil {
			t.Fatal(s, err)
		}
	}
	t.Cleanup(func() { _, _ = g.Exec(context.Background(), "ddl", `DROP TABLE IF EXISTS nitro_scope_probe`, nil) })

	const ta = "00000000-0000-7000-8000-00000000000a"
	tenant := func(ctx context.Context) string {
		var v string
		if err := g.QueryRow(ctx, `SELECT coalesce(current_setting('app.tenant_id', true), '')`, nil).Scan(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	err = g.InTx(ctx, func(ctx context.Context) error {
		if _, err := g.Exec(ctx, "insert", `INSERT INTO nitro_scope_probe VALUES ($1, 'x')`, []any{ta}); err == nil {
			t.Fatal("insert without tenant passed the policy")
		}
		return nil
	})
	if err == nil {
		t.Fatal("the failed insert should abort the transaction")
	}
	err = g.InTx(ctx, func(ctx context.Context) error {
		if err := g.InScope(domain.WithTenant(ctx, ta), func(ctx context.Context) error {
			if got := tenant(ctx); got != ta {
				t.Fatalf("tenant inside InScope = %q", got)
			}
			_, err := g.Exec(ctx, "insert", `INSERT INTO nitro_scope_probe VALUES ($1, 'a1')`, []any{ta})
			return err
		}); err != nil {
			return err
		}
		if got := tenant(ctx); got != "" {
			t.Fatalf("tenant after InScope = %q, want cleared", got)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	var n int
	if err := g.QueryRow(domain.WithTenant(ctx, ta), `SELECT count(*) FROM nitro_scope_probe`, nil).Scan(&n); err != nil || n != 1 {
		t.Fatalf("tenant A rows = %d (%v), want 1", n, err)
	}
}
