package sqladapter_test

import (
	"context"
	"testing"

	sqladapter "github.com/rodrigocelsius/go-nitro/data/adapter/sql/v2"
)

func TestRunExclusive_SQLiteRunsAndCallValidates(t *testing.T) {
	ctx := context.Background()
	db, err := sqladapter.OpenTest(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	calls := 0
	ran, err := db.RunExclusive(ctx, "job", func(ctx context.Context) error { calls++; return nil })
	if err != nil || !ran || calls != 1 {
		t.Fatalf("ran=%v calls=%d err=%v", ran, calls, err)
	}
	if _, err := db.RunExclusive(ctx, "", func(context.Context) error { return nil }); err == nil {
		t.Fatal("empty name accepted")
	}
	for _, bad := range []string{"", "f()", "drop table x;--", "a.b.c", "1f"} {
		if err := db.Call(ctx, bad); err == nil {
			t.Errorf("Call(%q) accepted", bad)
		}
	}
	if err := db.Call(ctx, "maintain"); err == nil {
		t.Fatal("Call on sqlite should be unsupported")
	}
}

func TestLockTx_SQLiteAndOutsideTx(t *testing.T) {
	ctx := context.Background()
	db, err := sqladapter.OpenTest(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	if err := db.LockTx(ctx, "a"); err == nil {
		t.Fatal("LockTx outside a transaction accepted")
	}
	if err := db.InTx(ctx, func(ctx context.Context) error { return db.LockTx(ctx, "b", "a", "a") }); err != nil {
		t.Fatalf("sqlite: %v", err)
	}
	if err := db.InTx(ctx, func(ctx context.Context) error { return db.LockTx(ctx, "") }); err != nil {
		t.Fatalf("sqlite is a no-op: %v", err)
	}
}

func TestTables_PostgresOnlyAndIdentifiers(t *testing.T) {
	ctx := context.Background()
	db, err := sqladapter.OpenTest(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	if _, err := db.DescribeTable(ctx, "x"); err == nil {
		t.Fatal("sqlite accepted")
	}
	if _, err := db.DeleteScope(ctx, `x"; drop table y; --`, sqladapter.Scope{Column: "a", Value: 1}); err == nil {
		t.Fatal("bad identifier accepted")
	}
}
