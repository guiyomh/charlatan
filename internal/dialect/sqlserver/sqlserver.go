// Package sqlserver is the Microsoft SQL Server dialect, built on go-mssqldb.
//
// The driver's bulk copy cannot keep explicit identity values, which
// charlatan needs, so rows are sent as multi-row INSERT statements with
// IDENTITY_INSERT on. SQL Server moves the identity seed past explicit ids
// by itself.
package sqlserver

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"

	_ "github.com/microsoft/go-mssqldb" // registers the "sqlserver" driver

	"github.com/guiyomh/charlatan/internal/app"
	"github.com/guiyomh/charlatan/internal/dialect/sqlutil"
	"github.com/guiyomh/charlatan/internal/schema"
)

// Scheme is the URL scheme of SQL Server DSNs: sqlserver://user:pass@host:1433?database=db.
const Scheme = "sqlserver"

const (
	// maxParams stays under SQL Server's limit of 2,100 parameters per request.
	maxParams = 2000
	// maxRows is SQL Server's limit of rows in one VALUES clause.
	maxRows = 1000
)

// DB is a SQL Server database. Tables are looked up in the default schema of the user (usually dbo).
type DB struct {
	db       *sql.DB
	schema   *schema.Schema
	identity map[string]bool
}

// Open connects to the database of a sqlserver:// DSN.
func Open(ctx context.Context, dsn string) (*DB, error) {
	if !strings.HasPrefix(dsn, Scheme+"://") {
		return nil, errors.New("not a sqlserver DSN: expected sqlserver://user:password@host:1433?database=name")
	}
	db, err := sql.Open("sqlserver", dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlserver: %w", err)
	}
	// One connection: IDENTITY_INSERT is a session setting.
	db.SetMaxOpenConns(1)
	if err := db.PingContext(ctx); err != nil {
		return nil, errors.Join(fmt.Errorf("connect to sqlserver: %w", err), db.Close())
	}

	return &DB{db: db}, nil
}

// Close closes the database.
func (d *DB) Close() error {
	if err := d.db.Close(); err != nil {
		return fmt.Errorf("close sqlserver: %w", err)
	}

	return nil
}

// CountRows implements app.TableAdmin.
func (d *DB) CountRows(ctx context.Context, table string) (int64, error) {
	var n int64
	if err := d.db.QueryRowContext(ctx, "SELECT COUNT_BIG(*) FROM "+quote(table)).Scan(&n); err != nil {
		return 0, fmt.Errorf("count rows of %s: %w", table, err)
	}

	return n, nil
}

// Transaction implements app.RowWriter.
func (d *DB) Transaction(ctx context.Context, _ []string, fn func(app.BatchWriter) error) error {
	if d.schema == nil {
		if _, err := d.ReadSchema(ctx); err != nil {
			return err
		}
	}
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin transaction: %w", err)
	}
	w := &writer{db: d, tx: tx}
	if err := fn(w); err != nil {
		return errors.Join(err, sqlutil.Rollback(tx))
	}
	if err := w.identityInsert(ctx, ""); err != nil {
		return errors.Join(err, sqlutil.Rollback(tx))
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit: %w", err)
	}

	return nil
}

type writer struct {
	db *DB
	tx *sql.Tx
	// identityOn is the table with IDENTITY_INSERT on: only one at a time per session.
	identityOn string
}

// identityInsert turns IDENTITY_INSERT on for table (off for the previous one); "" turns it off.
func (w *writer) identityInsert(ctx context.Context, table string) error {
	if table != "" && !w.db.identity[table] {
		table = ""
	}
	if table == w.identityOn {
		return nil
	}
	if w.identityOn != "" {
		if err := w.setIdentityInsert(ctx, w.identityOn, "OFF"); err != nil {
			return err
		}
	}
	if table != "" {
		if err := w.setIdentityInsert(ctx, table, "ON"); err != nil {
			return err
		}
	}
	w.identityOn = table

	return nil
}

func (w *writer) setIdentityInsert(ctx context.Context, table, state string) error {
	// Identifiers cannot be bound as parameters: the table name is quoted
	// instead, and state is one of the constants ON and OFF.
	stmt := "SET IDENTITY_INSERT " + quote(table) + " " + state //nolint:gosec // G202: quoted identifier.
	if _, err := w.tx.ExecContext(ctx, stmt); err != nil {
		return fmt.Errorf("identity insert %s for %s: %w", state, table, err)
	}

	return nil
}

// WriteBatch implements app.BatchWriter with multi-row INSERT statements.
func (w *writer) WriteBatch(ctx context.Context, table string, columns []string, rows [][]any) error {
	if err := w.identityInsert(ctx, table); err != nil {
		return err
	}
	types := w.db.columnTypes(table, columns)
	perStatement := max(1, min(maxRows, maxParams/len(columns)))

	quoted := make([]string, len(columns))
	for i, c := range columns {
		quoted[i] = quote(c)
	}
	head := "INSERT INTO " + quote(table) + " (" + strings.Join(quoted, ", ") + ") VALUES "

	for start := 0; start < len(rows); start += perStatement {
		chunk := rows[start:min(start+perStatement, len(rows))]
		var b strings.Builder
		b.WriteString(head)
		args := make([]any, 0, len(chunk)*len(columns))
		for i, row := range chunk {
			if i > 0 {
				b.WriteString(", ")
			}
			b.WriteByte('(')
			for j, v := range row {
				if j > 0 {
					b.WriteString(", ")
				}
				args = append(args, sqlutil.ParseTemporal(v, types[j]))
				b.WriteString("@p")
				b.WriteString(strconv.Itoa(len(args)))
			}
			b.WriteByte(')')
		}
		if _, err := w.tx.ExecContext(ctx, b.String(), args...); err != nil {
			return fmt.Errorf("insert into %s: %w", table, err)
		}
	}

	return nil
}

// columnTypes returns the declared type of each column.
func (d *DB) columnTypes(table string, columns []string) []string {
	types := make([]string, len(columns))
	t := d.schema.Table(table)
	if t == nil {
		return types
	}
	for i, c := range columns {
		if col := t.Column(c); col != nil {
			types[i] = col.Type
		}
	}

	return types
}

// quote quotes an identifier.
func quote(ident string) string {
	return "[" + strings.ReplaceAll(ident, "]", "]]") + "]"
}
