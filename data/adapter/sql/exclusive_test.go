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
