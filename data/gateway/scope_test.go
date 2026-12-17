package gateway

import (
	"context"
	"errors"
	"strings"
	"testing"
)

type scopeKeyT struct{}

func withScope(ctx context.Context, v string) context.Context {
	return context.WithValue(ctx, scopeKeyT{}, v)
}

// recordingScope records the scope key of every Setup and the executor it ran on.
func recordingScope(setups *[]string, onTx *[]SQLExecutor, fail error) TxScope {
	return TxScope{
		Key: func(ctx context.Context) string { v, _ := ctx.Value(scopeKeyT{}).(string); return v },
		Setup: func(ctx context.Context, tx SQLExecutor) error {
			v, _ := ctx.Value(scopeKeyT{}).(string)
			*setups = append(*setups, v)
			*onTx = append(*onTx, tx)
			return fail
		},
	}
}

func TestTxScope_InTxRunsSetupOnceOnTheTransaction(t *testing.T) {
	pool := &txTestExec{name: "pool"}
	var setups []string
	var onTx []SQLExecutor
	g := New(pool, DisableObservability(), WithTxScope(recordingScope(&setups, &onTx, nil)))

	err := g.InTx(withScope(context.Background(), "t1"), func(ctx context.Context) error {
		if _, err := g.Exec(ctx, "insert", "INSERT INTO a VALUES (1)", nil); err != nil {
			return err
		}
		return g.InTx(ctx, func(ctx context.Context) error { // joins: no new Setup
			_, err := g.Exec(ctx, "insert", "INSERT INTO a VALUES (2)", nil)
			return err
		})
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(setups) != 1 || setups[0] != "t1" || onTx[0] != pool.tx {
		t.Fatalf("setups=%v onTx=%v", setups, onTx)
	}
	if pool.begins != 1 || pool.tx.writes != 2 || pool.writes != 0 {
		t.Fatalf("begins=%d tx writes=%d pool writes=%d", pool.begins, pool.tx.writes, pool.writes)
	}
}

func TestTxScope_StatementsOutsideTxRunInImplicitTx(t *testing.T) {
	pool := &txTestExec{name: "pool"}
	var setups []string
	var onTx []SQLExecutor
	g := New(pool, DisableObservability(), WithTxScope(recordingScope(&setups, &onTx, nil)))
	ctx := withScope(context.Background(), "t1")

	if _, err := g.Exec(ctx, "insert", "INSERT INTO a VALUES (1)", nil); err != nil {
		t.Fatal(err)
	}
	if pool.begins != 1 || pool.commits != 1 || pool.writes != 0 || pool.tx.writes != 1 {
		t.Fatalf("Exec: begins=%d commits=%d pool writes=%d tx writes=%d", pool.begins, pool.commits, pool.writes, pool.tx.writes)
	}
	if _, err := g.Query(ctx, "SELECT * FROM a", nil); err != nil {
		t.Fatal(err)
	}
	if pool.begins != 2 || pool.commits != 2 {
		t.Fatalf("Query: begins=%d commits=%d", pool.begins, pool.commits)
	}
	row := g.QueryRow(ctx, "SELECT 1", nil)
	if pool.begins != 2 {
		t.Fatalf("QueryRow must wait for Scan: begins=%d", pool.begins)
	}
	if err := row.Scan(); err != nil {
		t.Fatal(err)
	}
	if pool.begins != 3 || pool.commits != 3 {
		t.Fatalf("QueryRow.Scan: begins=%d commits=%d", pool.begins, pool.commits)
	}
	rows, err := g.QueryCursor(ctx, "SELECT * FROM a", nil)
	if err != nil {
		t.Fatal(err)
	}
	if pool.begins != 4 || pool.commits != 3 {
		t.Fatalf("QueryCursor before Close: begins=%d commits=%d", pool.begins, pool.commits)
	}
	rows.Close()
	if pool.commits != 4 {
		t.Fatalf("QueryCursor after Close: commits=%d", pool.commits)
	}
	if len(setups) != 4 {
		t.Fatalf("setups=%v, want one per implicit transaction", setups)
	}
}

func TestTxScope_EmptyKeyUsesThePoolDirectly(t *testing.T) {
	pool := &txTestExec{name: "pool"}
	var setups []string
	var onTx []SQLExecutor
	g := New(pool, DisableObservability(), WithTxScope(recordingScope(&setups, &onTx, nil)))
	ctx := context.Background()

	_, _ = g.Exec(ctx, "insert", "INSERT INTO a VALUES (1)", nil)
	_, _ = g.Query(ctx, "SELECT * FROM a", nil)
	_ = g.QueryRow(ctx, "SELECT 1", nil).Scan()
	if pool.begins != 0 || pool.writes != 1 || len(setups) != 0 {
		t.Fatalf("begins=%d writes=%d setups=%v", pool.begins, pool.writes, setups)
	}
	// InTx without a key opens the transaction but runs no Setup.
	_ = g.InTx(ctx, func(context.Context) error { return nil })
	if pool.begins != 1 || len(setups) != 0 {
		t.Fatalf("InTx: begins=%d setups=%v", pool.begins, setups)
	}
}

func TestTxScope_SetupErrorRollsBackAndSkipsFn(t *testing.T) {
	pool := &txTestExec{name: "pool"}
	var setups []string
	var onTx []SQLExecutor
	boom := errors.New("boom")
	g := New(pool, DisableObservability(), WithTxScope(recordingScope(&setups, &onTx, boom)))
	ran := false
	err := g.InTx(withScope(context.Background(), "t1"), func(context.Context) error { ran = true; return nil })
	if !errors.Is(err, boom) || ran {
		t.Fatalf("err=%v ran=%v", err, ran)
	}
	if pool.rollbacks != 1 || pool.commits != 0 {
		t.Fatalf("rollbacks=%d commits=%d", pool.rollbacks, pool.commits)
	}
	if _, err := g.Exec(withScope(context.Background(), "t1"), "insert", "INSERT INTO a VALUES (1)", nil); !errors.Is(err, boom) {
		t.Fatalf("Exec err=%v", err)
	}
	if pool.writes != 0 {
		t.Fatalf("statement ran without its settings: pool writes=%d", pool.writes)
	}
}

func TestTxScope_SelectCacheIsPartitionedByScope(t *testing.T) {
	pool := &txTestExec{name: "pool"}
	var setups []string
	var onTx []SQLExecutor
	g := New(pool, DisableLogger(), DisableTracer(), DisableMeter(), WithCache(newTestCache()),
		WithTxScope(recordingScope(&setups, &onTx, nil)))
	sql := `SELECT * FROM "users"`
	a := withScope(context.Background(), "tenant-a")
	b := withScope(context.Background(), "tenant-b")

	if _, err := g.Query(a, sql, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := g.Query(a, sql, nil); err != nil { // cache hit for A
		t.Fatal(err)
	}
	if pool.begins != 1 {
		t.Fatalf("A twice: begins=%d, want 1 (second from cache)", pool.begins)
	}
	if _, err := g.Query(b, sql, nil); err != nil { // B must not see A's entry
		t.Fatal(err)
	}
	if pool.begins != 2 {
		t.Fatalf("B after A: begins=%d, want 2 (no cross-scope hit)", pool.begins)
	}
	// A write invalidates every scope's entries for the table.
	if _, err := g.Exec(a, "update", `UPDATE "users" SET x = 1`, nil); err != nil {
		t.Fatal(err)
	}
	_, _ = g.Query(b, sql, nil)
	if pool.begins != 4 {
		t.Fatalf("after write: begins=%d, want 4 (B re-read)", pool.begins)
	}
}

// switchingScope records Switch calls (the key switched to) next to Setup.
func switchingScope(setups, switches *[]string) TxScope {
	key := func(ctx context.Context) string { v, _ := ctx.Value(scopeKeyT{}).(string); return v }
	return TxScope{
		Key: key,
		Setup: func(ctx context.Context, tx SQLExecutor) error {
			*setups = append(*setups, key(ctx))
			return nil
		},
		Switch: func(ctx context.Context, tx SQLExecutor) error {
			*switches = append(*switches, key(ctx))
			return nil
		},
	}
}

func TestInScope_SwitchesAnOpenTransactionAndRestores(t *testing.T) {
	pool := &txTestExec{name: "pool"}
	var setups, switches []string
	g := New(pool, DisableObservability(), WithTxScope(switchingScope(&setups, &switches)))
	boom := errors.New("boom")

	err := g.InTx(context.Background(), func(ctx context.Context) error { // opened without settings
		if err := g.InScope(withScope(ctx, "t1"), func(ctx context.Context) error {
			// Nested InScope with the same settings: no switch.
			return g.InScope(ctx, func(context.Context) error { return nil })
		}); err != nil {
			return err
		}
		if err := g.InScope(withScope(ctx, "t2"), func(context.Context) error { return boom }); !errors.Is(err, boom) {
			t.Fatalf("fn error not returned: %v", err)
		}
		return g.InScope(ctx, func(context.Context) error { return nil }) // same as the tx: no switch
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"t1", "", "t2", ""}
	if len(setups) != 0 || strings.Join(switches, ",") != strings.Join(want, ",") {
		t.Fatalf("setups=%v switches=%v, want %v", setups, switches, want)
	}
	if pool.begins != 1 {
		t.Fatalf("begins=%d", pool.begins)
	}

	// Outside a transaction InScope is InTx (Setup, no Switch).
	switches = nil
	if err := g.InScope(withScope(context.Background(), "t3"), func(context.Context) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if len(switches) != 0 || len(setups) != 1 || setups[0] != "t3" || pool.begins != 2 {
		t.Fatalf("setups=%v switches=%v begins=%d", setups, switches, pool.begins)
	}
}

func TestInScope_WithoutSwitchRefusesToChangeAnOpenTransaction(t *testing.T) {
	pool := &txTestExec{name: "pool"}
	var setups []string
	var onTx []SQLExecutor
	g := New(pool, DisableObservability(), WithTxScope(recordingScope(&setups, &onTx, nil)))
	ran := false
	err := g.InTx(context.Background(), func(ctx context.Context) error {
		return g.InScope(withScope(ctx, "t1"), func(context.Context) error { ran = true; return nil })
	})
	if !errors.Is(err, ErrScopeSwitch) || ran {
		t.Fatalf("err=%v ran=%v", err, ran)
	}
}
