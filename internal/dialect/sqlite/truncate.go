package sqlite

import (
	"context"
	"fmt"
)

// MaxID implements app.TableAdmin.
func (d *DB) MaxID(ctx context.Context, table, column string) (int64, error) {
	var n int64
	query := "SELECT coalesce(max(" + quote(column) + "), 0) FROM " + quote(table)
	if err := d.db.QueryRowContext(ctx, query).Scan(&n); err != nil {
		return 0, fmt.Errorf("max id of %s: %w", table, err)
	}

	return n, nil
}

// Truncate implements app.BatchWriter. SQLite has no TRUNCATE: rows are
// deleted, and AUTOINCREMENT counters are dropped from sqlite_sequence.
func (w *writer) Truncate(ctx context.Context, tables []string) error {
	for _, t := range tables {
		if _, err := w.tx.ExecContext(ctx, "DELETE FROM "+quote(t)); err != nil { //nolint:gosec // G202: quoted identifier.
			return fmt.Errorf("empty %s: %w", t, err)
		}
	}

	var hasSequence bool
	err := w.tx.QueryRowContext(ctx,
		`SELECT count(*) > 0 FROM sqlite_master WHERE type = 'table' AND name = 'sqlite_sequence'`).Scan(&hasSequence)
	if err != nil {
		return fmt.Errorf("find sqlite_sequence: %w", err)
	}
	if !hasSequence {
		return nil
	}
	for _, t := range tables {
		if _, err := w.tx.ExecContext(ctx, "DELETE FROM sqlite_sequence WHERE name = ?", t); err != nil {
			return fmt.Errorf("reset counter of %s: %w", t, err)
		}
	}

	return nil
}
