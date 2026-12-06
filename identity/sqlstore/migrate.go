package sqlstore

import (
	"bytes"
	"context"
	"database/sql"
	"embed"
	"fmt"
	"io/fs"
	"regexp"
	"testing/fstest"
	"text/template"

	"github.com/rodrigocelsius/go-nitro/blinq/v2/migrate"
	sqladapter "github.com/rodrigocelsius/go-nitro/data/adapter/sql/v2"
)

//go:embed migrations/*.sql
var migrationFiles embed.FS

// Dialect selects the column types of the migrations.
type Dialect string

const (
	Postgres Dialect = "postgres"
	SQLite   Dialect = "sqlite"
)

var validPrefix = regexp.MustCompile(`^[a-z][a-z0-9_]{0,30}$`)

type tmplData struct {
	P, UUID, TS string
}

// Migrations returns the goose migrations of the identity tables for a
// dialect and table prefix, ready to copy into an app's migrations folder
// (nitrogen install identity does) or to run with Migrate.
func Migrations(d Dialect, prefix string) (fs.FS, error) {
	if !validPrefix.MatchString(prefix) {
		return nil, fmt.Errorf("sqlstore: invalid table prefix %q", prefix)
	}
	data := tmplData{P: prefix}
	switch d {
	case Postgres:
		data.UUID, data.TS = "UUID", "TIMESTAMPTZ"
	case SQLite:
		data.UUID, data.TS = "TEXT", "TIMESTAMP"
	default:
		return nil, fmt.Errorf("sqlstore: unsupported dialect %q (postgres or sqlite)", d)
	}
	entries, err := fs.ReadDir(migrationFiles, "migrations")
	if err != nil {
		return nil, err
	}
	out := fstest.MapFS{}
	for _, e := range entries {
		raw, err := migrationFiles.ReadFile("migrations/" + e.Name())
		if err != nil {
			return nil, err
		}
		t, err := template.New(e.Name()).Option("missingkey=error").Parse(string(raw))
		if err != nil {
			return nil, err
		}
		var buf bytes.Buffer
		if err := t.Execute(&buf, data); err != nil {
			return nil, err
		}
		out[e.Name()] = &fstest.MapFile{Data: buf.Bytes(), Mode: 0o644}
	}
	return out, nil
}

// DialectOf maps the database driver to a Dialect.
func DialectOf(db *sqladapter.DB) (Dialect, error) {
	switch db.Driver {
	case sqladapter.DriverPostgres:
		return Postgres, nil
	case sqladapter.DriverSQLite:
		return SQLite, nil
	}
	return "", fmt.Errorf("sqlstore: driver %q is not supported (postgresql or sqlite)", db.Driver)
}

// Migrate applies the identity migrations to db. Their versions are kept
// in <prefix>schema_migrations, apart from the app's own migrations.
func Migrate(ctx context.Context, db *sqladapter.DB, opts ...Option) error {
	o := options{prefix: DefaultPrefix}
	for _, fn := range opts {
		fn(&o)
	}
	d, err := DialectOf(db)
	if err != nil {
		return err
	}
	fsys, err := Migrations(d, o.prefix)
	if err != nil {
		return err
	}
	r := &migrate.Runner{
		DB:     stdExec{StdDB(db)},
		Source: migrate.GooseFSSource{FS: fsys},
		Table:  o.prefix + "schema_migrations",
		Bind:   migrate.BindQMark,
		Flavor: migrate.FlavorSQLite,
	}
	if d == Postgres {
		r.Bind, r.Flavor = migrate.BindPostgres, migrate.FlavorPostgres
	}
	return r.Up(ctx)
}

// StdDB returns the database/sql handle of db for both dialects.
func StdDB(db *sqladapter.DB) *sql.DB {
	if pg := db.Pgx(); pg != nil {
		return pg.SQL()
	}
	return db.StdDB()
}

// stdExec runs migrations through database/sql.
type stdExec struct{ db *sql.DB }

func (e stdExec) Exec(ctx context.Context, q string, args []any) error {
	_, err := e.db.ExecContext(ctx, q, args...)
	return err
}

func (e stdExec) Query(ctx context.Context, q string, args []any) (migrate.Rows, error) {
	rows, err := e.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	return stdRows{rows}, nil
}

type stdRows struct{ *sql.Rows }

func (r stdRows) Close() { _ = r.Rows.Close() }
