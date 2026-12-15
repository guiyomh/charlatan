package main

import (
	"bytes"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/guiyomh/charlatan/internal/app"
)

const shopDDL = `
CREATE TABLE customer (id INTEGER PRIMARY KEY, first_name TEXT, last_name TEXT, email TEXT NOT NULL,
  vip BOOLEAN, preferences TEXT, tags TEXT);
CREATE TABLE seller (id INTEGER PRIMARY KEY, name TEXT, manager_id INTEGER REFERENCES customer(id));
CREATE TABLE "order" (id INTEGER PRIMARY KEY, customer_id INTEGER NOT NULL REFERENCES customer(id),
  seller_id INTEGER REFERENCES seller(id), reference TEXT, total REAL, created_at DATETIME);
`

func newDB(t *testing.T, ddl string) (string, *sql.DB) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "shop.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.ExecContext(t.Context(), ddl); err != nil {
		t.Fatal(err)
	}

	return "sqlite://" + path, db
}

func load(t *testing.T, dsn string, paths ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	cmd := &loadCmd{Paths: paths, DSN: dsn, Seed: 42, BatchSize: 7}
	err := cmd.run(t.Context(), &out)

	return out.String(), err
}

func count(t *testing.T, db *sql.DB, table string) int {
	t.Helper()
	var n int
	if err := db.QueryRowContext(t.Context(), `SELECT count(*) FROM "`+table+`"`).Scan(&n); err != nil {
		t.Fatal(err)
	}

	return n
}

func TestLoadIntoSQLite(t *testing.T) {
	t.Parallel()
	dsn, db := newDB(t, shopDDL)

	out, err := load(t, dsn, "../../testdata/shop")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "Loaded 73 rows") {
		t.Errorf("output = %q", out)
	}
	for table, want := range map[string]int{"customer": 21, "seller": 2, "order": 50} {
		if got := count(t, db, table); got != want {
			t.Errorf("%s: %d rows, want %d", table, got, want)
		}
	}

	// Every order points to an existing customer and seller (foreign keys are enforced too).
	var orphans int
	err = db.QueryRowContext(t.Context(), `SELECT count(*) FROM "order" o
		LEFT JOIN customer c ON c.id = o.customer_id LEFT JOIN seller s ON s.id = o.seller_id
		WHERE c.id IS NULL OR s.id IS NULL`).Scan(&orphans)
	if err != nil || orphans != 0 {
		t.Errorf("orphan orders = %d, %v", orphans, err)
	}

	// JSON columns hold valid JSON.
	var valid int
	err = db.QueryRowContext(t.Context(),
		`SELECT count(*) FROM customer WHERE preferences IS NULL OR (json_valid(preferences) AND json_valid(tags))`).Scan(&valid)
	if err != nil || valid != 21 {
		t.Errorf("rows with valid JSON = %d, %v; want 21", valid, err)
	}

	// A second load is refused: the tables are not empty anymore.
	_, err = load(t, dsn, "../../testdata/shop")
	if !errors.Is(err, app.ErrTableNotEmpty) {
		t.Errorf("second load: error = %v, want ErrTableNotEmpty", err)
	}
}

func TestLoadIsDeterministic(t *testing.T) {
	t.Parallel()

	dump := func() string {
		dsn, db := newDB(t, shopDDL)
		if _, err := load(t, dsn, "../../testdata/shop"); err != nil {
			t.Fatal(err)
		}
		var out strings.Builder
		rows, err := db.QueryContext(t.Context(), `SELECT id, customer_id, seller_id, reference, total, created_at FROM "order" ORDER BY id`)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		for rows.Next() {
			var id, c, s int
			var ref, created string
			var total float64
			if err := rows.Scan(&id, &c, &s, &ref, &total, &created); err != nil {
				t.Fatal(err)
			}
			out.WriteString(ref + "|" + created + "\n")
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}

		return out.String()
	}
	first, second := dump(), dump()
	if first == "" || first != second {
		t.Error("two loads with the same seed gave different data")
	}
}

func TestLoadValidatesAgainstSchema(t *testing.T) {
	t.Parallel()

	dsn, db := newDB(t, `CREATE TABLE customer (id INTEGER PRIMARY KEY, email TEXT);`)
	dir := t.TempDir()
	fixture := "customer:\n  customer_{1..3}:\n    email: '{email}'\n    nickname: '{username}'\ngroup:\n  group_1:\n    name: x\n"
	if err := os.WriteFile(filepath.Join(dir, "f.yaml"), []byte(fixture), 0o600); err != nil {
		t.Fatal(err)
	}

	_, err := load(t, dsn, dir)
	if err == nil {
		t.Fatal("load should fail")
	}
	for _, want := range []string{`table "customer" has no column "nickname"`, `table "group" does not exist`, "f.yaml:4:15"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q should contain %q", err, want)
		}
	}
	if n := count(t, db, "customer"); n != 0 {
		t.Errorf("customer has %d rows, want 0", n)
	}
}

func TestLoadRequiresDSN(t *testing.T) {
	t.Parallel()

	if _, err := load(t, "", "../../testdata/shop"); err == nil || !strings.Contains(err.Error(), "--dsn") {
		t.Errorf("error = %v", err)
	}
	if _, err := load(t, "sqlserver://localhost/db", "../../testdata/shop"); err == nil ||
		!strings.Contains(err.Error(), "not supported yet") {
		t.Errorf("error = %v", err)
	}
}
