// Package mysql is the MySQL / MariaDB dialect, built on go-sql-driver/mysql.
//
// Rows are sent as multi-row INSERT statements, split under the server's
// max_allowed_packet. InnoDB moves AUTO_INCREMENT past explicit ids by
// itself, so nothing has to be reset after a load.
package mysql

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"strings"

	driver "github.com/go-sql-driver/mysql"

	"github.com/guiyomh/charlatan/internal/app"
	"github.com/guiyomh/charlatan/internal/schema"
)

// Scheme is the URL scheme of MySQL DSNs: mysql://user:pass@host:3306/db.
const Scheme = "mysql"

// maxPlaceholders stays under MySQL's limit of 65,535 placeholders per statement.
const maxPlaceholders = 60000

// DB is a MySQL database: the one named in the DSN.
type DB struct {
	db *sql.DB
	// maxStatement is the largest statement we build, in bytes.
	maxStatement int
	schema       *schema.Schema
}

// Open connects to the database of a mysql:// DSN.
func Open(ctx context.Context, dsn string) (*DB, error) {
	cfg, err := config(dsn)
	if err != nil {
		return nil, err
	}
	connector, err := driver.NewConnector(cfg)
	if err != nil {
		return nil, fmt.Errorf("mysql DSN: %w", err)
	}
	db := sql.OpenDB(connector)
	// One connection: the transaction and the session settings must share it.
	db.SetMaxOpenConns(1)

	var packet int
	if err := db.QueryRowContext(ctx, "SELECT @@max_allowed_packet").Scan(&packet); err != nil {
		return nil, errors.Join(fmt.Errorf("connect to mysql: %w", err), db.Close())
	}

	return &DB{db: db, maxStatement: packet / 2}, nil
}

// config turns mysql://user:pass@host:port/db?params into a driver configuration.
func config(dsn string) (*driver.Config, error) {
	u, err := url.Parse(dsn)
	if err != nil || u.Scheme != Scheme {
		return nil, errors.New("not a mysql DSN: expected mysql://user:password@host:3306/database")
	}
	cfg := driver.NewConfig()
	cfg.Net = "tcp"
	cfg.Addr = u.Host
	if u.Port() == "" {
		cfg.Addr = u.Host + ":3306"
	}
	cfg.User = u.User.Username()
	cfg.Passwd, _ = u.User.Password()
	cfg.DBName = strings.TrimPrefix(u.Path, "/")
	if cfg.DBName == "" {
		return nil, errors.New("mysql DSN has no database name")
	}
	cfg.ParseTime = true
	cfg.Params = map[string]string{}
	for k, v := range u.Query() {
		if len(v) > 0 {
			cfg.Params[k] = v[len(v)-1]
		}
	}

	return cfg, nil
}

// Close closes the database.
func (d *DB) Close() error {
	if err := d.db.Close(); err != nil {
		return fmt.Errorf("close mysql: %w", err)
	}

	return nil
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
	if err := fn(&writer{db: d, tx: tx}); err != nil {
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
	db *DB
	tx *sql.Tx
}

// WriteBatch implements app.BatchWriter with multi-row INSERT statements.
func (w *writer) WriteBatch(ctx context.Context, table string, columns []string, rows [][]any) error {
	types := w.db.columnTypes(table, columns)
	head := insertHead(table, columns)
	row := "(" + strings.TrimSuffix(strings.Repeat("?, ", len(columns)), ", ") + ")"

	var (
		b    strings.Builder
		args []any
		size int
	)
	flush := func() error {
		if len(args) == 0 {
			return nil
		}
		if _, err := w.tx.ExecContext(ctx, b.String(), args...); err != nil {
			return fmt.Errorf("insert into %s: %w", table, err)
		}
		b.Reset()
		args = args[:0]
		size = 0

		return nil
	}

	for _, r := range rows {
		values, rowSize, err := convertRow(r, types)
		if err != nil {
			return fmt.Errorf("%s: %w", table, err)
		}
		if len(args) > 0 && (len(args)+len(values) > maxPlaceholders || size+rowSize > w.db.maxStatement) {
			if err := flush(); err != nil {
				return err
			}
		}
		if len(args) == 0 {
			b.WriteString(head)
		} else {
			b.WriteString(", ")
		}
		b.WriteString(row)
		args = append(args, values...)
		size += rowSize
	}

	return flush()
}

func insertHead(table string, columns []string) string {
	quoted := make([]string, len(columns))
	for i, c := range columns {
		quoted[i] = quote(c)
	}

	return "INSERT INTO " + quote(table) + " (" + strings.Join(quoted, ", ") + ") VALUES "
}

// columnTypes returns the declared type of each column, from the schema read before the load.
func (d *DB) columnTypes(table string, columns []string) []string {
	types := make([]string, len(columns))
	if d.schema == nil {
		return types
	}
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
	return "`" + strings.ReplaceAll(ident, "`", "``") + "`"
}
