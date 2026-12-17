//go:build integration

package sqladapter_test

import (
	"context"
	"os"
	"testing"

	sqladapter "github.com/rodrigocelsius/go-nitro/data/adapter/sql/v2"
)

// One holder at a time; Call runs a database function in the same transaction.
func TestRunExclusive_PostgresOneHolderAndCall(t *testing.T) {
	dsn := os.Getenv("NITRO_PG_DSN")
	if dsn == "" {
		t.Skip("set NITRO_PG_DSN")
	}
	ctx := context.Background()
	db, err := sqladapter.Open(ctx, "postgresql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Pgx().ExecSQL(ctx, `DROP TABLE IF EXISTS ex_runs; CREATE TABLE ex_runs (n int);
		CREATE OR REPLACE FUNCTION ex_mark(v int) RETURNS void LANGUAGE sql AS $$ INSERT INTO ex_runs VALUES (v) $$;`); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = db.Pgx().ExecSQL(ctx, `DROP TABLE IF EXISTS ex_runs; DROP FUNCTION IF EXISTS ex_mark(int)`)
	}()

	inner := true
	ran, err := db.RunExclusive(ctx, "ex-job", func(ctx context.Context) error {
		// While held, another transaction does not get the lock.
		var err error
		inner, err = db.RunExclusive(context.Background(), "ex-job", func(context.Context) error { return nil })
		if err != nil {
			return err
		}
		return db.Call(ctx, "ex_mark", 7)
	})
	if err != nil || !ran || inner {
		t.Fatalf("ran=%v inner=%v err=%v", ran, inner, err)
	}
	// Released on commit.
	if ran, err := db.RunExclusive(ctx, "ex-job", func(context.Context) error { return nil }); err != nil || !ran {
		t.Fatalf("after commit: ran=%v err=%v", ran, err)
	}
	var n int
	if err := db.Gateway().QueryRow(ctx, `SELECT count(*) FROM ex_runs WHERE n = 7`, nil).Scan(&n); err != nil || n != 1 {
		t.Fatalf("ex_runs = %d (%v)", n, err)
	}
}
