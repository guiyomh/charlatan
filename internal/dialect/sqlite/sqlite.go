// Package sqlite is the SQLite dialect, built on the pure-Go modernc.org/sqlite driver.
package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"

	_ "modernc.org/sqlite" // registers the "sqlite" driver

	"github.com/guiyomh/charlatan/internal/app"
	"github.com/guiyomh/charlatan/internal/schema"
)

// Scheme is the URL scheme of SQLite DSNs: sqlite://path/to/file.db.
const Scheme = "sqlite"

// maxVariables stays under SQLite's default limit of bound parameters per statement.
const maxVariables = 32000

// DB is a SQLite database.
type DB struct {
	db *sql.DB
}

// Open opens the database of a sqlite:// DSN. Foreign keys are enforced and
// times are written in SQLite's own format, unless the DSN says otherwise.
func Open(dsn string) (*DB, error) {
	name, err := driverName(dsn)
	if err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", name)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	// One connection: SQLite has a single writer, and pragmas are per connection.
	db.SetMaxOpenConns(1)

	return &DB{db: db}, nil
}

// driverName turns sqlite://path?params into the driver's "path?params".
func driverName(dsn string) (string, error) {
	rest, ok := strings.CutPrefix(dsn, Scheme+"://")
	if !ok {
		return "", fmt.Errorf("not a sqlite DSN: %q (expected sqlite://path/to/file.db)", dsn)
	}
	path, rawQuery, _ := strings.Cut(rest, "?")
	if path == "" {
		return "", errors.New("sqlite DSN has no file path")
	}
	query, err := url.ParseQuery(rawQuery)
	if err != nil {
		return "", fmt.Errorf("sqlite DSN parameters: %w", err)
	}
	if !query.Has("_pragma") && !query.Has("_foreign_keys") && !query.Has("_fk") {
		query.Set("_pragma", "foreign_keys(1)")
	}
	if !query.Has("_time_format") && !query.Has("_time_integer_format") {
		query.Set("_time_format", "sqlite")
	}

	return path + "?" + query.Encode(), nil
}

// Close closes the database.
func (d *DB) Close() error {
	if err := d.db.Close(); err != nil {
		return fmt.Errorf("close sqlite: %w", err)
	}

	return nil
}

// each runs a query and calls scan for every row.
func (d *DB) each(ctx context.Context, scan func(*sql.Rows) error, query string, args ...any) error {
	rows, err := d.db.QueryContext(ctx, query, args...)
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

func scanRow(rows *sql.Rows, dest ...any) error {
	if err := rows.Scan(dest...); err != nil {
		return fmt.Errorf("scan row: %w", err)
	}

	return nil
}

// ReadSchema implements app.SchemaReader.
func (d *DB) ReadSchema(ctx context.Context) (*schema.Schema, error) {
	var names []string
	err := d.each(ctx, func(rows *sql.Rows) error {
		var name string
		names = append(names, name)

		return scanRow(rows, &names[len(names)-1])
	}, `SELECT name FROM sqlite_schema WHERE type = 'table' AND name NOT LIKE 'sqlite\_%' ESCAPE '\' ORDER BY name`)
	if err != nil {
		return nil, fmt.Errorf("list tables: %w", err)
	}

	sch := &schema.Schema{}
	for _, name := range names {
		t, err := d.readTable(ctx, name)
		if err != nil {
			return nil, err
		}
		sch.Tables = append(sch.Tables, t)
	}

	return sch, nil
}

func (d *DB) readTable(ctx context.Context, name string) (*schema.Table, error) {
	t := &schema.Table{Name: name}
	pkOrder := map[string]int{}

	err := d.each(ctx, func(rows *sql.Rows) error {
		var (
			c       schema.Column
			notNull bool
			pk      int
		)
		if err := scanRow(rows, &c.Name, &c.Type, &notNull, &c.HasDefault, &pk); err != nil {
			return err
		}
		c.Nullable = !notNull
		if pk > 0 {
			pkOrder[c.Name] = pk
			t.PrimaryKey = append(t.PrimaryKey, c.Name)
		}
		t.Columns = append(t.Columns, c)

		return nil
	}, `SELECT name, type, "notnull", dflt_value IS NOT NULL, pk FROM pragma_table_info(?)`, name)
	if err != nil {
		return nil, fmt.Errorf("read columns of %s: %w", name, err)
	}
	slices.SortFunc(t.PrimaryKey, func(a, b string) int { return pkOrder[a] - pkOrder[b] })

	// A single-column INTEGER PRIMARY KEY is an alias of the rowid: SQLite fills it.
	if len(t.PrimaryKey) == 1 {
		if c := t.Column(t.PrimaryKey[0]); strings.EqualFold(c.Type, "INTEGER") {
			c.HasDefault = true
		}
	}

	if t.ForeignKeys, err = d.readForeignKeys(ctx, name); err != nil {
		return nil, err
	}

	return t, nil
}

func (d *DB) readForeignKeys(ctx context.Context, table string) ([]schema.ForeignKey, error) {
	var fks []schema.ForeignKey
	lastID := -1
	err := d.each(ctx, func(rows *sql.Rows) error {
		var (
			id            int
			ref, from, to string
		)
		if err := scanRow(rows, &id, &ref, &from, &to); err != nil {
			return err
		}
		if id != lastID {
			fks = append(fks, schema.ForeignKey{RefTable: ref})
			lastID = id
		}
		fk := &fks[len(fks)-1]
		fk.Columns = append(fk.Columns, from)
		fk.RefColumns = append(fk.RefColumns, to)

		return nil
	}, `SELECT id, "table", "from", coalesce("to", '') FROM pragma_foreign_key_list(?) ORDER BY id, seq`, table)
	if err != nil {
		return nil, fmt.Errorf("read foreign keys of %s: %w", table, err)
	}

	return fks, nil
}

// CountRows implements app.TableAdmin.
func (d *DB) CountRows(ctx context.Context, table string) (int64, error) {
	var n int64
	if err := d.db.QueryRowContext(ctx, "SELECT count(*) FROM "+quote(table)).Scan(&n); err != nil {
		return 0, fmt.Errorf("count rows of %s: %w", table, err)
	}

	return n, nil
}

// Transaction implements app.RowWriter.
func (d *DB) Transaction(ctx context.Context, _ []string, fn func(app.BatchWriter) error) error {
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin transaction: %w", err)
	}
	if err := fn(&writer{tx: tx}); err != nil {
		return errors.Join(err, rollback(tx))
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit: %w", err)
	}

	return nil
}

func rollback(tx *sql.Tx) error {
	if err := tx.Rollback(); err != nil && !errors.Is(err, sql.ErrTxDone) {
		return fmt.Errorf("rollback: %w", err)
	}

	return nil
}

type writer struct {
	tx *sql.Tx
}

// WriteBatch implements app.BatchWriter with multi-row INSERT statements.
func (w *writer) WriteBatch(ctx context.Context, table string, columns []string, rows [][]any) error {
	perStatement := max(1, maxVariables/len(columns))
	for chunk := range slices.Chunk(rows, perStatement) {
		query, args := insert(table, columns, chunk)
		if _, err := w.tx.ExecContext(ctx, query, args...); err != nil {
			return fmt.Errorf("insert into %s: %w", table, err)
		}
	}

	return nil
}

func insert(table string, columns []string, rows [][]any) (query string, args []any) {
	var b strings.Builder
	b.WriteString("INSERT INTO ")
	b.WriteString(quote(table))
	b.WriteString(" (")
	for i, c := range columns {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(quote(c))
	}
	b.WriteString(") VALUES ")

	placeholders := "(" + strings.TrimSuffix(strings.Repeat("?, ", len(columns)), ", ") + ")"
	args = make([]any, 0, len(rows)*len(columns))
	for i, row := range rows {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(placeholders)
		args = append(args, row...)
	}

	return b.String(), args
}

// quote quotes an identifier.
func quote(ident string) string {
	return `"` + strings.ReplaceAll(ident, `"`, `""`) + `"`
}
