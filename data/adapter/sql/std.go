package sqladapter

import (
	"context"
	"database/sql"

	"github.com/rodrigocelsius/go-nitro/data/gateway/v3"
)

// AdaptStdDB adapts *sql.DB to gateway.SQLExecutor.
func AdaptStdDB(db *sql.DB) gateway.SQLExecutor {
	return &stdExec{db: db}
}

type stdExec struct {
	db     *sql.DB
	writes writeQueue // SQLite files only
}

func (e *stdExec) Query(ctx context.Context, query string, args []any) (gateway.Rows, error) {
	release := func() {}
	if e.writes != nil && writesRows(query) {
		var err error
		if release, err = e.writes.statement(ctx); err != nil {
			return nil, err
		}
	}
	rows, err := e.db.QueryContext(ctx, query, args...)
	if err != nil {
		release()
		return nil, err
	}
	cols, err := rows.Columns()
	if err != nil {
		rows.Close()
		release()
		return nil, err
	}
	return &stdRows{rows: rows, cols: cols, release: release}, nil
}

func (e *stdExec) QueryRow(ctx context.Context, query string, args []any) gateway.Row {
	if e.writes != nil && writesRows(query) {
		release, err := e.writes.statement(ctx)
		if err != nil {
			return errRow{err}
		}
		return queuedRow{e.db.QueryRowContext(ctx, query, args...), release}
	}
	return e.db.QueryRowContext(ctx, query, args...)
}

type errRow struct{ err error }

func (r errRow) Scan(...any) error { return r.err }

// queuedRow gives the write turn back once the row is read.
type queuedRow struct {
	row     *sql.Row
	release func()
}

func (r queuedRow) Scan(dest ...any) error {
	defer r.release()
	return r.row.Scan(dest...)
}

func (e *stdExec) Exec(ctx context.Context, query string, args []any) (gateway.Result, error) {
	release, err := e.writes.statement(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	res, err := e.db.ExecContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	return stdResult{res: res}, nil
}

type stdResult struct {
	res sql.Result
}

func (r stdResult) RowsAffected() int64 {
	n, _ := r.res.RowsAffected()
	return n
}

type stdRows struct {
	rows *sql.Rows
	cols []string
	ptrs []any // Scan scratch, reused across rows
	// release gives the SQLite write turn back (nil inside a transaction).
	release func()
}

func (r *stdRows) Next() bool {
	if r.rows.Next() {
		return true
	}
	r.done() // database/sql closed the rows
	return false
}

func (r *stdRows) done() {
	if r.release != nil {
		r.release()
	}
}

func (r *stdRows) Values() ([]any, error) {
	// dest is returned to the caller, so it is fresh per row; the pointer
	// slice handed to Scan is only scratch and is reused across rows.
	dest := make([]any, len(r.cols))
	if cap(r.ptrs) < len(r.cols) {
		r.ptrs = make([]any, len(r.cols))
	}
	ptrs := r.ptrs[:len(r.cols)]
	for i := range dest {
		ptrs[i] = &dest[i]
	}
	if err := r.rows.Scan(ptrs...); err != nil {
		return nil, err
	}
	return dest, nil
}

func (r *stdRows) Columns() []string { return r.cols }
func (r *stdRows) Err() error        { return r.rows.Err() }
func (r *stdRows) Close() {
	_ = r.rows.Close()
	r.done()
}

// BeginTx opens a database/sql transaction (gateway.TxBeginner → Gateway.InTx).
func (e *stdExec) BeginTx(ctx context.Context) (gateway.TxExecutor, error) {
	release, err := e.writes.begin(ctx)
	if err != nil {
		return nil, err
	}
	tx, err := e.db.BeginTx(ctx, nil)
	if err != nil {
		release()
		return nil, err
	}
	return &stdTxExec{tx: tx, release: release}, nil
}
