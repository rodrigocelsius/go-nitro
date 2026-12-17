package sqladapter_test

import (
	"context"
	"testing"

	"github.com/rodrigocelsius/go-nitro/blinq/v2/expr"
	"github.com/rodrigocelsius/go-nitro/blinq/v2/field"
	sqladapter "github.com/rodrigocelsius/go-nitro/data/adapter/sql/v2"
)

type upMember struct {
	ID        string `db:"id"`
	TenantID  string `db:"tenant_id"`
	AccountID string `db:"account_id"`
	Email     string `db:"email"`
	Role      string `db:"role"`
}

func (upMember) TableName() string { return "up_members" }

func TestStoreUpsert_InsertsUpdatesAndSkips(t *testing.T) {
	ctx := context.Background()
	db, err := sqladapter.OpenTest(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	if err := execRaw(ctx, db, `CREATE TABLE up_members (id TEXT PRIMARY KEY, tenant_id TEXT NOT NULL,
		account_id TEXT NOT NULL, email TEXT NOT NULL, role TEXT NOT NULL, UNIQUE (tenant_id, account_id));`); err != nil {
		t.Fatal(err)
	}
	store := sqladapter.StoreFor[upMember](db)
	tenant := field.Col[string]("up_members", "tenant_id")
	account := field.Col[string]("up_members", "account_id")
	role := field.Col[string]("up_members", "role")
	email := field.Col[string]("up_members", "email")
	key := []expr.FieldRef{tenant.Ref(), account.Ref()}

	n, err := store.Upsert(ctx, &upMember{ID: "1", TenantID: "t", AccountID: "a", Email: "Ana_B@x.com", Role: "admin"}, key, role.Set("admin"))
	if err != nil || n != 1 {
		t.Fatalf("insert: n=%d err=%v", n, err)
	}
	// Same key: the existing row is updated, no second row.
	n, err = store.Upsert(ctx, &upMember{ID: "2", TenantID: "t", AccountID: "a", Email: "ana_b@x.com", Role: "owner"}, key, role.Set("owner"))
	if err != nil || n != 1 {
		t.Fatalf("update: n=%d err=%v", n, err)
	}
	// Without updates a conflict is skipped.
	n, err = store.Upsert(ctx, &upMember{ID: "3", TenantID: "t", AccountID: "a", Email: "x", Role: "viewer"}, key)
	if err != nil || n != 0 {
		t.Fatalf("do nothing: n=%d err=%v", n, err)
	}
	rows, err := store.Find(ctx, store.Query())
	if err != nil || len(rows) != 1 || rows[0].ID != "1" || rows[0].Role != "owner" {
		t.Fatalf("rows %+v err=%v", rows, err)
	}
	if _, err := store.Upsert(ctx, &upMember{ID: "4"}, nil); err == nil {
		t.Fatal("upsert without conflict columns accepted")
	}

	// EqFold: case-insensitive equality, "_" is literal.
	for _, tc := range []struct {
		v    string
		want int
	}{{"ANA_B@X.COM", 1}, {"anaXb@x.com", 0}, {"ana", 0}} {
		got, err := store.Count(ctx, store.Query().Where(email.EqFold(tc.v)))
		if err != nil || got != tc.want {
			t.Errorf("EqFold(%q) = %d (%v), want %d", tc.v, got, err, tc.want)
		}
	}
}
