//go:build integration

package sqladapter_test

import (
	"context"
	"encoding/json"
	"os"
	"testing"

	sqladapter "github.com/rodrigocelsius/go-nitro/data/adapter/sql/v3"
)

// Export → delete → import round-trips every column type; upsert updates; the scope is never crossed.
func TestTables_ExportImportByScope(t *testing.T) {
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
	if err := db.Pgx().ExecSQL(ctx, `DROP TABLE IF EXISTS tb_child, tb_item;
		CREATE TABLE tb_item (id int, owner text NOT NULL, name text NOT NULL, meta jsonb, at timestamptz,
		  qty int NOT NULL DEFAULT 7, total numeric(10,2), upper_name text GENERATED ALWAYS AS (upper(name)) STORED,
		  PRIMARY KEY (owner, id));
		CREATE TABLE tb_child (id int PRIMARY KEY, owner text, item int, FOREIGN KEY (owner, item) REFERENCES tb_item (owner, id));`); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Pgx().ExecSQL(ctx, `DROP TABLE IF EXISTS tb_child, tb_item`) }()

	a := sqladapter.Scope{Column: "owner", Value: "a"}
	b := sqladapter.Scope{Column: "owner", Value: "b"}
	rows := []map[string]any{
		{"id": 1, "name": "um", "meta": json.RawMessage(`{"k":[1,2]}`), "at": "2026-01-02T03:04:05Z", "total": "10.50"},
		{"id": 2, "name": "dois", "owner": "b"}, // owner from the row is ignored; qty takes the default
	}
	n, err := db.ImportRows(ctx, "tb_item", a, rows, sqladapter.ImportOptions{})
	if err != nil || n != 2 {
		t.Fatalf("import: %d %v", n, err)
	}
	if _, err := db.ImportRows(ctx, "tb_item", b, []map[string]any{{"id": 1, "name": "outro"}}, sqladapter.ImportOptions{}); err != nil {
		t.Fatal(err)
	}
	info, err := db.DescribeTable(ctx, "tb_item")
	if err != nil {
		t.Fatal(err)
	}
	if len(info.PrimaryKey) != 2 || info.PrimaryKey[0] != "owner" {
		t.Fatalf("pk: %v", info.PrimaryKey)
	}
	if _, ok := info.Column("upper_name"); ok {
		t.Fatal("generated column listed")
	}
	if c, _ := info.Column("meta"); !c.JSON || !c.Nullable {
		t.Fatalf("meta: %+v", c)
	}
	if c, _ := info.Column("qty"); !c.HasDefault || c.Nullable {
		t.Fatalf("qty: %+v", c)
	}
	var got []map[string]any
	if err := db.ExportRows(ctx, "tb_item", a, nil, func(r map[string]any) error { got = append(got, r); return nil }); err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0]["name"] != "um" || got[1]["qty"] != json.Number("7") || got[0]["total"] != json.Number("10.50") {
		t.Fatalf("export: %v", got)
	}
	if _, ok := got[0]["owner"]; ok {
		t.Fatal("scope column exported")
	}
	if m, ok := got[0]["meta"].(map[string]any); !ok || len(m["k"].([]any)) != 2 {
		t.Fatalf("jsonb: %#v", got[0]["meta"])
	}
	refs, err := db.ReferencingTables(ctx, "tb_item")
	if err != nil || len(refs) != 1 || refs[0] != "tb_child" {
		t.Fatalf("refs: %v %v", refs, err)
	}

	// Repeated key fails without upsert; with it, updates.
	if _, err := db.ImportRows(ctx, "tb_item", a, []map[string]any{{"id": 1, "name": "x"}}, sqladapter.ImportOptions{}); err == nil {
		t.Fatal("duplicate accepted")
	}
	if _, err := db.ImportRows(ctx, "tb_item", a, []map[string]any{{"id": 1, "name": "novo"}}, sqladapter.ImportOptions{Upsert: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ImportRows(ctx, "tb_item", a, []map[string]any{{"nope": 1}}, sqladapter.ImportOptions{}); err == nil {
		t.Fatal("unknown column accepted")
	}

	// Delete + re-import of the export restores the scope exactly; the other scope is untouched.
	got = nil
	_ = db.ExportRows(ctx, "tb_item", a, nil, func(r map[string]any) error { got = append(got, r); return nil })
	if d, err := db.DeleteScope(ctx, "tb_item", a); err != nil || d != 2 {
		t.Fatalf("delete: %d %v", d, err)
	}
	if n, err := db.ImportRows(ctx, "tb_item", a, got, sqladapter.ImportOptions{}); err != nil || n != 2 {
		t.Fatalf("restore: %d %v", n, err)
	}
	var again []map[string]any
	_ = db.ExportRows(ctx, "tb_item", a, nil, func(r map[string]any) error { again = append(again, r); return nil })
	x, _ := json.Marshal(got)
	y, _ := json.Marshal(again)
	if string(x) != string(y) {
		t.Fatalf("round trip:\n%s\n%s", x, y)
	}
	var other []map[string]any
	_ = db.ExportRows(ctx, "tb_item", b, nil, func(r map[string]any) error { other = append(other, r); return nil })
	if len(other) != 1 || other[0]["name"] != "outro" {
		t.Fatalf("other scope: %v", other)
	}
}
