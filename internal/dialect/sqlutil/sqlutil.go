// Package sqlutil holds helpers shared by the database/sql based dialects.
package sqlutil

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Each runs a query and calls scan for every row.
func Each(ctx context.Context, db *sql.DB, scan func(*sql.Rows) error, query string, args ...any) error {
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return fmt.Errorf("query: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		if err := scan(rows); err != nil {
			return err
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("read rows: %w", err)
	}

	return nil
}

// Scan scans the current row, wrapping the error.
func Scan(rows *sql.Rows, dest ...any) error {
	if err := rows.Scan(dest...); err != nil {
		return fmt.Errorf("scan row: %w", err)
	}

	return nil
}

// Rollback rolls tx back, ignoring a transaction already finished.
func Rollback(tx *sql.Tx) error {
	if err := tx.Rollback(); err != nil && !errors.Is(err, sql.ErrTxDone) {
		return fmt.Errorf("rollback: %w", err)
	}

	return nil
}

// ParseTemporal turns RFC 3339 text into a time when the column is a date or
// time type: generators often give dates as text, which strict databases reject.
func ParseTemporal(v any, sqlType string) any {
	s, ok := v.(string)
	if !ok || !IsTemporal(sqlType) {
		return v
	}
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t.UTC()
	}

	return v
}

// IsTemporal reports whether a declared SQL type holds dates or times.
func IsTemporal(sqlType string) bool {
	t := strings.ToLower(sqlType)

	return strings.HasPrefix(t, "date") || strings.HasPrefix(t, "timestamp") ||
		strings.HasPrefix(t, "smalldatetime")
}
