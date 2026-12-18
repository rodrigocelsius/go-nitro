package sqladapter

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
)

// Table-level export and import by scope, for per-tenant backups, restores
// and "wipe my data" flows: the rows of a table where one column (the scope,
// usually tenant_id) has a value, read and written as JSON so every column
// type round-trips without per-type code. Postgres only.
//
//	info, _ := db.DescribeTable(ctx, "people")
//	err := db.ExportRows(ctx, "people", sqladapter.Scope{Column: "tenant_id", Value: t}, nil, func(r map[string]any) error {
//	    return w.Write(r) // json.Number for numbers, nested maps/slices for json/jsonb
//	})
//	n, err := db.ImportRows(ctx, "people", sqladapter.Scope{Column: "tenant_id", Value: t}, rows,
//	    sqladapter.ImportOptions{Upsert: true})
//
// Table and column names are validated identifiers (never user input) and are
// quoted. The scope column is excluded from exports and always written from
// Scope.Value on import, so a backup cannot be restored into another scope's
// rows. Run them inside db.InTx to get one consistent snapshot or an
// all-or-nothing restore; with WithSetLocal (RLS) the policies apply as usual.

// Scope selects the rows of one tenant (or any owner column).
type Scope struct {
	Column string
	Value  any
}

// Column describes a table column.
type Column struct {
	Name       string
	Type       string // information_schema data_type (e.g. "uuid", "jsonb", "timestamp with time zone")
	Nullable   bool
	HasDefault bool // DEFAULT or identity: an absent value takes the default
	PrimaryKey bool
	JSON       bool // json or jsonb
}

// TableInfo is the shape of a table: its columns (generated ones left out) and primary key.
type TableInfo struct {
	Name       string
	Columns    []Column
	PrimaryKey []string
}

// Column returns the column named n.
func (t TableInfo) Column(n string) (Column, bool) {
	for _, c := range t.Columns {
		if c.Name == n {
			return c, true
		}
	}
	return Column{}, false
}

// Names returns the column names in table order, without the ones listed in except.
func (t TableInfo) Names(except ...string) []string {
	out := make([]string, 0, len(t.Columns))
	for _, c := range t.Columns {
		if !slices.Contains(except, c.Name) {
			out = append(out, c.Name)
		}
	}
	return out
}

var reIdent = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func pgIdent(n string) (string, error) {
	if !reIdent.MatchString(n) {
		return "", fmt.Errorf("sqladapter: invalid identifier %q", n)
	}
	return `"` + n + `"`, nil
}

func pgIdents(l []string) (string, error) {
	out := make([]string, len(l))
	for i, n := range l {
		q, err := pgIdent(n)
		if err != nil {
			return "", err
		}
		out[i] = q
	}
	return strings.Join(out, ", "), nil
}

func (d *DB) postgresOnly(op string) error {
	if d == nil || d.Gateway() == nil {
		return fmt.Errorf("sqladapter: %s on nil DB", op)
	}
	if d.Driver != DriverPostgres {
		return fmt.Errorf("sqladapter: %s is only supported on Postgres", op)
	}
	return nil
}

func asText(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case []byte:
		return string(x)
	case nil:
		return ""
	}
	return fmt.Sprint(v)
}

// DescribeTable reads the columns (without generated ones) and the primary key
// of table in the current schema.
func (d *DB) DescribeTable(ctx context.Context, table string) (TableInfo, error) {
	info := TableInfo{Name: table}
	if err := d.postgresOnly("DescribeTable"); err != nil {
		return info, err
	}
	if _, err := pgIdent(table); err != nil {
		return info, err
	}
	g := d.Gateway()
	pk, err := g.Query(ctx, `SELECT a.attname::text AS name FROM pg_index i
		JOIN pg_attribute a ON a.attrelid = i.indrelid AND a.attnum = ANY (i.indkey)
		WHERE i.indrelid = to_regclass(quote_ident($1)) AND i.indisprimary
		ORDER BY array_position(i.indkey, a.attnum)`, []any{table})
	if err != nil {
		return info, err
	}
	isPK := map[string]bool{}
	for _, r := range pk {
		n := asText(r["name"])
		isPK[n] = true
		info.PrimaryKey = append(info.PrimaryKey, n)
	}
	cols, err := g.Query(ctx, `SELECT column_name::text AS name, data_type::text AS type, is_nullable::text AS nullable,
		(column_default IS NOT NULL OR is_identity = 'YES')::text AS has_default, is_generated::text AS generated
		FROM information_schema.columns WHERE table_schema = current_schema() AND table_name = $1
		ORDER BY ordinal_position`, []any{table})
	if err != nil {
		return info, err
	}
	for _, r := range cols {
		if asText(r["generated"]) == "ALWAYS" {
			continue
		}
		t := asText(r["type"])
		n := asText(r["name"])
		info.Columns = append(info.Columns, Column{Name: n, Type: t, Nullable: asText(r["nullable"]) == "YES",
			HasDefault: asText(r["has_default"]) == "true", PrimaryKey: isPK[n], JSON: t == "json" || t == "jsonb"})
	}
	if len(info.Columns) == 0 {
		return info, fmt.Errorf("sqladapter: table %q not found or without columns", table)
	}
	return info, nil
}

// ReferencingTables lists the other tables with a foreign key to table, sorted
// (what must be deleted first, or restored together).
func (d *DB) ReferencingTables(ctx context.Context, table string) ([]string, error) {
	if err := d.postgresOnly("ReferencingTables"); err != nil {
		return nil, err
	}
	if _, err := pgIdent(table); err != nil {
		return nil, err
	}
	rows, err := d.Gateway().Query(ctx, `SELECT DISTINCT c.relname::text AS t FROM pg_constraint k
		JOIN pg_class c ON c.oid = k.conrelid
		WHERE k.contype = 'f' AND k.confrelid = to_regclass(quote_ident($1)) AND k.conrelid <> k.confrelid`, []any{table})
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(rows))
	for _, r := range rows {
		out = append(out, asText(r["t"]))
	}
	sort.Strings(out)
	return out, nil
}

// ExportRows calls fn for each row of table in scope, ordered by the primary
// key (or the first column). columns nil means every column but the scope's.
// Values come as JSON decodes them with UseNumber: string, json.Number, bool,
// nil, map[string]any and []any (json/jsonb columns stay structured).
func (d *DB) ExportRows(ctx context.Context, table string, scope Scope, columns []string, fn func(row map[string]any) error) error {
	if err := d.postgresOnly("ExportRows"); err != nil {
		return err
	}
	info, err := d.DescribeTable(ctx, table)
	if err != nil {
		return err
	}
	if columns == nil {
		columns = info.Names(scope.Column)
	}
	order := info.PrimaryKey
	if len(order) == 0 {
		order = columns[:1]
	}
	tq, _ := pgIdent(table)
	sq, err := pgIdent(scope.Column)
	if err != nil {
		return err
	}
	cq, err := pgIdents(columns)
	if err != nil {
		return err
	}
	oq, err := pgIdents(order)
	if err != nil {
		return err
	}
	rows, err := d.Gateway().Query(ctx, fmt.Sprintf(`SELECT row_to_json(x)::text AS j FROM (SELECT %s FROM %s WHERE %s = $1 ORDER BY %s) x`,
		cq, tq, sq, oq), []any{scope.Value})
	if err != nil {
		return err
	}
	for _, r := range rows {
		dec := json.NewDecoder(strings.NewReader(asText(r["j"])))
		dec.UseNumber()
		var m map[string]any
		if err := dec.Decode(&m); err != nil {
			return err
		}
		if err := fn(m); err != nil {
			return err
		}
	}
	return nil
}

// ImportOptions controls ImportRows.
type ImportOptions struct {
	// Upsert updates the rows whose primary key already exists (ON CONFLICT … DO UPDATE)
	// instead of failing; without it a repeated key is an error.
	Upsert bool
	// Batch is how many rows go per INSERT (default 500).
	Batch int
}

// ImportRows inserts rows into table with the scope column set to scope.Value
// (a value for it in a row is ignored). A key missing from a row takes the
// column default; rows are grouped by their set of keys, so absent and NULL
// stay different. Values go through json_populate_recordset, so strings are
// cast to the column type ("2026-01-02", "42", a uuid) and json.RawMessage or
// maps fill json/jsonb columns. Unknown keys are an error: drop them first
// (TableInfo.Column tells which exist). Returns the rows written.
func (d *DB) ImportRows(ctx context.Context, table string, scope Scope, rows []map[string]any, opt ImportOptions) (int, error) {
	if err := d.postgresOnly("ImportRows"); err != nil {
		return 0, err
	}
	if len(rows) == 0 {
		return 0, nil
	}
	info, err := d.DescribeTable(ctx, table)
	if err != nil {
		return 0, err
	}
	batch := opt.Batch
	if batch <= 0 {
		batch = 500
	}
	tq, _ := pgIdent(table)
	sq, err := pgIdent(scope.Column)
	if err != nil {
		return 0, err
	}
	groups := map[string][]map[string]any{}
	var order []string
	for _, r := range rows {
		keys := make([]string, 0, len(r))
		for k := range r {
			if k == scope.Column {
				continue
			}
			if _, ok := info.Column(k); !ok {
				return 0, fmt.Errorf("sqladapter: ImportRows: %s has no column %q", table, k)
			}
			keys = append(keys, k)
		}
		if len(keys) == 0 {
			continue
		}
		sort.Strings(keys)
		k := strings.Join(keys, ",")
		if _, ok := groups[k]; !ok {
			order = append(order, k)
		}
		groups[k] = append(groups[k], r)
	}
	total := 0
	for _, k := range order {
		cols := strings.Split(k, ",")
		cq, err := pgIdents(cols)
		if err != nil {
			return total, err
		}
		sql := fmt.Sprintf("INSERT INTO %s (%s, %s) SELECT $1, %s FROM json_populate_recordset(NULL::%s, $2::json)",
			tq, sq, cq, cq, tq)
		if opt.Upsert {
			if len(info.PrimaryKey) == 0 {
				return total, fmt.Errorf("sqladapter: ImportRows: upsert into %s needs a primary key", table)
			}
			for _, pk := range info.PrimaryKey {
				if pk != scope.Column && !slices.Contains(cols, pk) {
					return total, fmt.Errorf("sqladapter: ImportRows: upsert into %s needs column %q in every row", table, pk)
				}
			}
			var set []string
			for _, c := range cols {
				if !slices.Contains(info.PrimaryKey, c) {
					set = append(set, fmt.Sprintf(`"%s" = EXCLUDED."%s"`, c, c))
				}
			}
			pq, _ := pgIdents(info.PrimaryKey)
			if len(set) == 0 {
				sql += fmt.Sprintf(" ON CONFLICT (%s) DO NOTHING", pq)
			} else {
				sql += fmt.Sprintf(" ON CONFLICT (%s) DO UPDATE SET %s", pq, strings.Join(set, ", "))
			}
		}
		list := groups[k]
		for i := 0; i < len(list); i += batch {
			part := list[i:min(i+batch, len(list))]
			clean := make([]map[string]any, len(part))
			for j, r := range part {
				c := make(map[string]any, len(r))
				for kk, v := range r {
					if kk != scope.Column {
						c[kk] = v
					}
				}
				clean[j] = c
			}
			b, err := json.Marshal(clean)
			if err != nil {
				return total, err
			}
			if _, err := d.Gateway().Exec(ctx, "insert", sql, []any{scope.Value, string(b)}); err != nil {
				return total, err
			}
			total += len(part)
		}
	}
	return total, nil
}

// DeleteScope deletes the rows of table in scope and returns how many.
func (d *DB) DeleteScope(ctx context.Context, table string, scope Scope) (int64, error) {
	if err := d.postgresOnly("DeleteScope"); err != nil {
		return 0, err
	}
	tq, err := pgIdent(table)
	if err != nil {
		return 0, err
	}
	sq, err := pgIdent(scope.Column)
	if err != nil {
		return 0, err
	}
	return d.Gateway().Exec(ctx, "delete", fmt.Sprintf("DELETE FROM %s WHERE %s = $1", tq, sq), []any{scope.Value})
}
