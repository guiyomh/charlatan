package sqlserver

import (
	"context"
	"fmt"
)

// MaxID implements app.TableAdmin.
func (d *DB) MaxID(ctx context.Context, table, column string) (int64, error) {
	var n int64
	query := "SELECT CAST(COALESCE(MAX(" + quote(column) + "), 0) AS bigint) FROM " + quote(table)
	if err := d.db.QueryRowContext(ctx, query).Scan(&n); err != nil {
		return 0, fmt.Errorf("max id of %s: %w", table, err)
	}

	return n, nil
}

// Truncate implements app.BatchWriter. TRUNCATE refuses tables referenced by
// a foreign key, so rows are deleted, and identity seeds go back to 0; the
// explicit ids inserted next move them past the loaded rows.
func (w *writer) Truncate(ctx context.Context, tables []string) error {
	for _, t := range tables {
		if _, err := w.tx.ExecContext(ctx, "DELETE FROM "+quote(t)); err != nil { //nolint:gosec // G202: quoted identifier.
			return fmt.Errorf("empty %s: %w", t, err)
		}
		if !w.db.identity[t] {
			continue
		}
		// DBCC takes the table name as a string literal: quote() then escape quotes.
		if _, err := w.tx.ExecContext(ctx, "DBCC CHECKIDENT ('"+escape(quote(t))+"', RESEED, 0) WITH NO_INFOMSGS"); err != nil {
			return fmt.Errorf("reset identity of %s: %w", t, err)
		}
	}

	return nil
}

func escape(s string) string {
	out := make([]rune, 0, len(s))
	for _, r := range s {
		if r == '\'' {
			out = append(out, '\'')
		}
		out = append(out, r)
	}

	return string(out)
}
