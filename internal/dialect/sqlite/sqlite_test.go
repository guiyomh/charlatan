package sqlite_test

import (
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/guiyomh/charlatan/internal/app"
	"github.com/guiyomh/charlatan/internal/dialect/sqlite"
	"github.com/guiyomh/charlatan/internal/schema"
)

const ddl = `
CREATE TABLE customer (id INTEGER PRIMARY KEY, email TEXT NOT NULL, note TEXT DEFAULT 'none');
CREATE TABLE "order" (
  id INTEGER PRIMARY KEY,
  customer_id INTEGER NOT NULL REFERENCES customer(id),
  total REAL
);
CREATE TABLE pair (a INTEGER, b INTEGER, PRIMARY KEY (b, a));
`

func open(t *testing.T) *sqlite.DB {
	t.Helper()
	db, _ := openWith(t, ddl)

	return db
}

// openWith creates a database from script and returns it with a plain connection.
func openWith(t *testing.T, script string) (db *sqlite.DB, raw *sql.DB) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "test.db")
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = raw.Close() })
	if _, err := raw.ExecContext(t.Context(), script); err != nil {
		t.Fatal(err)
	}

	db, err = sqlite.Open("sqlite://" + path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	return db, raw
}

func TestReadSchema(t *testing.T) {
	t.Parallel()
	db := open(t)

	sch, err := db.ReadSchema(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	want := &schema.Schema{Tables: []*schema.Table{
		{
			Name: "customer",
			Columns: []schema.Column{
				{Name: "id", Type: "INTEGER", Nullable: true, HasDefault: true},
				{Name: "email", Type: "TEXT"},
				{Name: "note", Type: "TEXT", Nullable: true, HasDefault: true},
			},
			PrimaryKey: []string{"id"},
		},
		{
			Name: "order",
			Columns: []schema.Column{
				{Name: "id", Type: "INTEGER", Nullable: true, HasDefault: true},
				{Name: "customer_id", Type: "INTEGER"},
				{Name: "total", Type: "REAL", Nullable: true},
			},
			PrimaryKey:  []string{"id"},
			ForeignKeys: []schema.ForeignKey{{Columns: []string{"customer_id"}, RefTable: "customer", RefColumns: []string{"id"}}},
		},
		{
			Name: "pair",
			Columns: []schema.Column{
				{Name: "a", Type: "INTEGER", Nullable: true},
				{Name: "b", Type: "INTEGER", Nullable: true},
			},
			PrimaryKey: []string{"b", "a"},
		},
	}}
	if diff := cmp.Diff(want, sch); diff != "" {
		t.Errorf("schema (-want +got):\n%s", diff)
	}
}

func TestWriteBatchAndCount(t *testing.T) {
	t.Parallel()
	db := open(t)
	ctx := t.Context()

	rows := make([][]any, 20000) // more than one statement: 2 columns × 20000 > 32000 variables
	for i := range rows {
		rows[i] = []any{int64(i + 1), "user@example.org"}
	}
	err := db.Transaction(ctx, nil, func(w app.BatchWriter) error {
		return w.WriteBatch(ctx, "customer", []string{"id", "email"}, rows)
	})
	if err != nil {
		t.Fatal(err)
	}
	n, err := db.CountRows(ctx, "customer")
	if err != nil || n != 20000 {
		t.Fatalf("CountRows = %d, %v; want 20000", n, err)
	}
}

func TestTransactionRollsBackAndForeignKeysAreEnforced(t *testing.T) {
	t.Parallel()
	db := open(t)
	ctx := t.Context()

	err := db.Transaction(ctx, nil, func(w app.BatchWriter) error {
		if err := w.WriteBatch(ctx, "customer", []string{"id", "email"}, [][]any{{int64(1), "a@b.c"}}); err != nil {
			return err
		}

		return w.WriteBatch(ctx, "order", []string{"id", "customer_id"}, [][]any{{int64(1), int64(99)}})
	})
	if err == nil || !strings.Contains(strings.ToLower(err.Error()), "foreign key") {
		t.Fatalf("error = %v, want a foreign key violation", err)
	}
	if n, _ := db.CountRows(ctx, "customer"); n != 0 {
		t.Errorf("customer has %d rows after rollback, want 0", n)
	}

	boom := errors.New("boom")
	err = db.Transaction(ctx, nil, func(w app.BatchWriter) error {
		if err := w.WriteBatch(ctx, "customer", []string{"id", "email"}, [][]any{{int64(1), "a@b.c"}}); err != nil {
			return err
		}

		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("error = %v, want boom", err)
	}
	if n, _ := db.CountRows(ctx, "customer"); n != 0 {
		t.Errorf("customer has %d rows after rollback, want 0", n)
	}
}

func TestOpenRejectsOtherSchemes(t *testing.T) {
	t.Parallel()

	for _, dsn := range []string{"mysql://x", "sqlite://", "file.db"} {
		if _, err := sqlite.Open(dsn); err == nil {
			t.Errorf("Open(%q) should fail", dsn)
		}
	}
}

func TestTruncateResetsAutoincrement(t *testing.T) {
	t.Parallel()
	db, raw := openWith(t, `
CREATE TABLE parent (id INTEGER PRIMARY KEY AUTOINCREMENT, name TEXT);
CREATE TABLE child (id INTEGER PRIMARY KEY, parent_id INTEGER REFERENCES parent(id));
INSERT INTO parent (name) VALUES ('a'), ('b'), ('c');
INSERT INTO child (parent_id) VALUES (3);`)
	ctx := t.Context()

	err := db.Transaction(ctx, nil, func(w app.BatchWriter) error {
		if err := w.Truncate(ctx, []string{"child", "parent"}); err != nil {
			return err
		}

		return w.WriteBatch(ctx, "parent", []string{"id", "name"}, [][]any{{int64(1), "x"}})
	})
	if err != nil {
		t.Fatal(err)
	}
	if n, err := db.MaxID(ctx, "parent", "id"); err != nil || n != 1 {
		t.Errorf("MaxID = %d, %v; want 1", n, err)
	}
	res, err := raw.ExecContext(ctx, `INSERT INTO parent (name) VALUES ('next')`)
	if err != nil {
		t.Fatal(err)
	}
	if id, _ := res.LastInsertId(); id != 2 {
		t.Errorf("next AUTOINCREMENT id = %d, want 2 (counter reset)", id)
	}
	if n, err := db.CountRows(ctx, "child"); err != nil || n != 0 {
		t.Errorf("child rows = %d, %v; want 0", n, err)
	}
}
