package mysql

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

// Truncate implements app.BatchWriter. TRUNCATE would commit the
// transaction and refuses referenced tables, so rows are deleted instead;
// AUTO_INCREMENT counters are reset after the commit (see Transaction).
func (w *writer) Truncate(ctx context.Context, tables []string) error {
	for _, t := range tables {
		if _, err := w.tx.ExecContext(ctx, "DELETE FROM "+quote(t)); err != nil { //nolint:gosec // G202: quoted identifier.
			return fmt.Errorf("empty %s: %w", t, err)
		}
		w.truncated = append(w.truncated, t)
	}

	return nil
}

// resetAutoIncrement moves the AUTO_INCREMENT counter of each table back to
// MAX(id)+1: InnoDB never lowers it below the largest id. This is DDL, which
// commits implicitly, so it runs after the load's transaction.
func (d *DB) resetAutoIncrement(ctx context.Context, tables []string) error {
	for _, t := range tables {
		if _, err := d.db.ExecContext(ctx, "ALTER TABLE "+quote(t)+" AUTO_INCREMENT = 1"); err != nil {
			return fmt.Errorf("reset AUTO_INCREMENT of %s (the data is loaded): %w", t, err)
		}
	}

	return nil
}
