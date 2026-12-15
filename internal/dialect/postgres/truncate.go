package postgres

import (
	"context"
	"fmt"
	"strings"
)

// MaxID implements app.TableAdmin.
func (d *DB) MaxID(ctx context.Context, table, column string) (int64, error) {
	var n int64
	query := "SELECT coalesce(max(" + quote(column) + "), 0)::bigint FROM " + quote(table)
	if err := d.conn.QueryRow(ctx, query).Scan(&n); err != nil {
		return 0, fmt.Errorf("max id of %s: %w", table, err)
	}

	return n, nil
}

// Truncate implements app.BatchWriter with one TRUNCATE … RESTART IDENTITY,
// which PostgreSQL runs inside the transaction. It refuses tables that
// other, non-target tables reference: no CASCADE, nothing else is emptied.
func (w *writer) Truncate(ctx context.Context, tables []string) error {
	if len(tables) == 0 {
		return nil
	}
	quoted := make([]string, len(tables))
	for i, t := range tables {
		quoted[i] = quote(t)
	}
	if _, err := w.tx.Exec(ctx, "TRUNCATE "+strings.Join(quoted, ", ")+" RESTART IDENTITY"); err != nil {
		return fmt.Errorf("empty tables: %w", err)
	}

	return nil
}
