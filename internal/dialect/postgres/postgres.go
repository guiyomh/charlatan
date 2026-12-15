// Package postgres is the PostgreSQL dialect, built on pgx. Rows are sent
// with COPY in CSV format, so PostgreSQL itself parses every value: enums,
// timestamps, UUIDs or JSON given as text all work without registration.
package postgres

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/guiyomh/charlatan/internal/app"
	"github.com/guiyomh/charlatan/internal/schema"
)

// Schemes are the URL schemes of PostgreSQL DSNs.
var Schemes = []string{"postgres", "postgresql"}

// DB is a PostgreSQL database. Tables are looked up in the current schema
// (the first schema of the search_path, usually "public").
type DB struct {
	conn   *pgx.Conn
	schema *schema.Schema
}

// Open connects to the database of a postgres:// DSN.
func Open(ctx context.Context, dsn string) (*DB, error) {
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return nil, fmt.Errorf("connect to postgres: %w", err)
	}

	return &DB{conn: conn}, nil
}

// Close closes the connection.
func (d *DB) Close() error {
	if err := d.conn.Close(context.Background()); err != nil {
		return fmt.Errorf("close postgres: %w", err)
	}

	return nil
}

// CountRows implements app.TableAdmin.
func (d *DB) CountRows(ctx context.Context, table string) (int64, error) {
	var n int64
	if err := d.conn.QueryRow(ctx, "SELECT count(*) FROM "+quote(table)).Scan(&n); err != nil {
		return 0, fmt.Errorf("count rows of %s: %w", table, err)
	}

	return n, nil
}

// Transaction implements app.RowWriter. Once rows are written, the
// sequences behind serial and identity primary keys are moved past the
// highest id, so the application can insert rows afterwards.
func (d *DB) Transaction(ctx context.Context, tables []string, fn func(app.BatchWriter) error) error {
	tx, err := d.conn.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin transaction: %w", err)
	}
	if err := fn(&writer{tx: tx}); err != nil {
		return errors.Join(err, rollback(ctx, tx))
	}
	if err := d.resetSequences(ctx, tx, tables); err != nil {
		return errors.Join(err, rollback(ctx, tx))
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit: %w", err)
	}

	return nil
}

func rollback(ctx context.Context, tx pgx.Tx) error {
	// The load context may be cancelled already: roll back regardless.
	if err := tx.Rollback(context.WithoutCancel(ctx)); err != nil && !errors.Is(err, pgx.ErrTxClosed) {
		return fmt.Errorf("rollback: %w", err)
	}

	return nil
}

func (d *DB) resetSequences(ctx context.Context, tx pgx.Tx, tables []string) error {
	if d.schema == nil {
		if _, err := d.ReadSchema(ctx); err != nil {
			return err
		}
	}
	for _, name := range tables {
		t := d.schema.Table(name)
		if t == nil || len(t.PrimaryKey) != 1 {
			continue
		}
		pk := t.PrimaryKey[0]
		var seq *string
		err := tx.QueryRow(ctx, `SELECT pg_get_serial_sequence(format('%I.%I', current_schema(), $1::text), $2)`, name, pk).Scan(&seq)
		if err != nil {
			return fmt.Errorf("find sequence of %s.%s: %w", name, pk, err)
		}
		if seq == nil {
			continue
		}
		_, err = tx.Exec(ctx, fmt.Sprintf(`SELECT setval($1::regclass, (SELECT coalesce(max(%s), 0) + 1 FROM %s), false)`, quote(pk), quote(name)), *seq)
		if err != nil {
			return fmt.Errorf("reset sequence %s: %w", *seq, err)
		}
	}

	return nil
}

type writer struct {
	tx pgx.Tx
}

// WriteBatch implements app.BatchWriter with COPY … FROM STDIN (FORMAT csv).
func (w *writer) WriteBatch(ctx context.Context, table string, columns []string, rows [][]any) error {
	data, err := encodeCSV(rows)
	if err != nil {
		return fmt.Errorf("encode rows for %s: %w", table, err)
	}
	quoted := make([]string, len(columns))
	for i, c := range columns {
		quoted[i] = quote(c)
	}
	query := fmt.Sprintf("COPY %s (%s) FROM STDIN WITH (FORMAT csv)", quote(table), strings.Join(quoted, ", "))
	if _, err := w.tx.Conn().PgConn().CopyFrom(ctx, strings.NewReader(data), query); err != nil {
		return fmt.Errorf("copy into %s: %w", table, err)
	}

	return nil
}

// quote quotes an identifier.
func quote(ident string) string {
	return pgx.Identifier{ident}.Sanitize()
}
