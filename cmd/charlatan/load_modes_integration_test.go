//go:build integration

package main

import (
	"context"
	"database/sql"
	"strings"
	"testing"

	_ "github.com/jackc/pgx/v5/stdlib" // registers the "pgx" driver
)

// TestModesOnServers runs load, --append and --truncate --yes on every server
// database, then checks that the database's own id counter continues after
// the loaded rows.
func TestModesOnServers(t *testing.T) {
	t.Parallel()

	for _, s := range servers() {
		t.Run(s.name, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			dsn := s.dsn(t)
			db := s.open(t, dsn)

			if _, err := load(t, dsn, shop); err != nil {
				t.Fatal(err)
			}
			out, err := loadWith(t, dsn, appendMode)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(out, "22..42") {
				t.Errorf("append output = %q", out)
			}
			var customers int
			if err := db.QueryRowContext(ctx, `SELECT count(*) FROM customer`).Scan(&customers); err != nil || customers != 42 {
				t.Fatalf("customers after append = %d, %v; want 42", customers, err)
			}
			if id, err := s.nextID(ctx, db); err != nil || id != 43 {
				t.Errorf("next id after append = %d, %v; want 43", id, err)
			}

			out, err = loadWith(t, dsn, truncateYes)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(out, "Emptied 3 tables (147 rows).") {
				t.Errorf("truncate output = %q", out)
			}
			if err := db.QueryRowContext(ctx, `SELECT count(*) FROM customer`).Scan(&customers); err != nil || customers != 21 {
				t.Errorf("customers after truncate = %d, %v; want 21", customers, err)
			}
			if id, err := s.nextID(ctx, db); err != nil || id != 22 {
				t.Errorf("next id after truncate = %d, %v; want 22 (counter reset)", id, err)
			}
		})
	}
}

// server is a database started by TestMain, with what tests need to check it.
type server struct {
	name   string
	dsn    func(t *testing.T) string
	open   func(t *testing.T, dsn string) *sql.DB
	nextID func(ctx context.Context, db *sql.DB) (int64, error)
}

func servers() []server {
	return []server{
		{
			name: "postgres",
			dsn:  func(t *testing.T) string { return pg.NewDatabase(t, shopPostgresDDL) },
			open: func(t *testing.T, dsn string) *sql.DB {
				t.Helper()
				db, err := sql.Open("pgx", dsn)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = db.Close() })

				return db
			},
			nextID: func(ctx context.Context, db *sql.DB) (id int64, err error) {
				err = db.QueryRowContext(ctx, `INSERT INTO customer (email) VALUES ('new') RETURNING id`).Scan(&id)

				return id, err
			},
		},
		{
			name: "mysql",
			dsn:  func(t *testing.T) string { return my.NewDatabase(t, shopMySQLDDL) },
			open: func(t *testing.T, dsn string) *sql.DB { t.Helper(); return my.Open(t, dsn) },
			nextID: func(ctx context.Context, db *sql.DB) (int64, error) {
				res, err := db.ExecContext(ctx, `INSERT INTO customer (email) VALUES ('new')`)
				if err != nil {
					return 0, err
				}

				return res.LastInsertId()
			},
		},
		{
			name: "sqlserver",
			dsn:  func(t *testing.T) string { return ms.NewDatabase(t, shopSQLServerDDL) },
			open: func(t *testing.T, dsn string) *sql.DB { t.Helper(); return ms.Open(t, dsn) },
			nextID: func(ctx context.Context, db *sql.DB) (id int64, err error) {
				err = db.QueryRowContext(ctx, `INSERT INTO customer (email) OUTPUT INSERTED.id VALUES ('new')`).Scan(&id)

				return id, err
			},
		},
	}
}

// TestScaffoldOnServers scaffolds each server database and loads the result back.
func TestScaffoldOnServers(t *testing.T) {
	t.Parallel()

	for _, s := range servers() {
		t.Run(s.name, func(t *testing.T) {
			t.Parallel()
			dsn := s.dsn(t)
			fixtures, out := scaffoldAndLoad(t, dsn)
			if !strings.Contains(out, "Loaded 15 rows") {
				t.Errorf("output = %q\n%s", out, fixtures)
			}
		})
	}
}
