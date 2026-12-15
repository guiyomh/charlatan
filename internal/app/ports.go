package app

import (
	"context"

	"github.com/guiyomh/charlatan/internal/schema"
)

// SchemaReader reads the schema of the target database.
type SchemaReader interface {
	ReadSchema(ctx context.Context) (*schema.Schema, error)
}

// TableAdmin inspects tables before a load.
type TableAdmin interface {
	CountRows(ctx context.Context, table string) (int64, error)
	// MaxID returns the largest value of an integer column, 0 for an empty table.
	MaxID(ctx context.Context, table, column string) (int64, error)
}

// RowWriter writes rows in a single transaction.
type RowWriter interface {
	// Transaction runs fn in one transaction on the given tables (in
	// insertion order), committing only if fn returns nil.
	Transaction(ctx context.Context, tables []string, fn func(BatchWriter) error) error
}

// BatchWriter changes rows inside a transaction.
type BatchWriter interface {
	WriteBatch(ctx context.Context, table string, columns []string, rows [][]any) error
	// Truncate empties tables, in the given order (dependents first), and
	// resets their identity counters.
	Truncate(ctx context.Context, tables []string) error
}

// Confirmer asks the user to approve emptying tables before a --truncate load.
type Confirmer interface {
	// ConfirmTruncate returns nil to go ahead; any error cancels the load.
	ConfirmTruncate(ctx context.Context, tables []TableLoad) error
}

// Database is everything Load needs from a dialect.
type Database interface {
	SchemaReader
	TableAdmin
	RowWriter
}
