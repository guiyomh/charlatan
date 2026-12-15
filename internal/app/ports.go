package app

import (
	"context"

	"github.com/guiyomh/charlatan/internal/schema"
)

// SchemaReader reads the schema of the target database.
type SchemaReader interface {
	ReadSchema(ctx context.Context) (*schema.Schema, error)
}

// TableAdmin inspects and prepares tables before a load.
type TableAdmin interface {
	CountRows(ctx context.Context, table string) (int64, error)
}

// RowWriter writes rows in a single transaction.
type RowWriter interface {
	// Transaction runs fn in one transaction on the given tables (in
	// insertion order), committing only if fn returns nil.
	Transaction(ctx context.Context, tables []string, fn func(BatchWriter) error) error
}

// BatchWriter inserts batches of rows inside a transaction.
type BatchWriter interface {
	WriteBatch(ctx context.Context, table string, columns []string, rows [][]any) error
}

// Database is everything Load needs from a dialect.
type Database interface {
	SchemaReader
	TableAdmin
	RowWriter
}
