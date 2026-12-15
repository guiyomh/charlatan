//go:build integration

package mysql_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/guiyomh/charlatan/internal/app"
	"github.com/guiyomh/charlatan/internal/dialect/mysql"
	"github.com/guiyomh/charlatan/internal/schema"
	"github.com/guiyomh/charlatan/internal/testdb"
)

var my *testdb.MySQL

func TestMain(m *testing.M) {
	var err error
	if my, err = testdb.StartMySQL(context.Background()); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	code := m.Run()
	my.Stop()
	os.Exit(code)
}

const ddl = `
CREATE TABLE customer (
  id BIGINT AUTO_INCREMENT PRIMARY KEY,
  email VARCHAR(255) NOT NULL,
  mood ENUM('happy', 'sad'),
  prefs JSON,
  born DATETIME(3),
  note VARCHAR(20) DEFAULT 'none'
);
CREATE TABLE ` + "`order`" + ` (
  id INT AUTO_INCREMENT PRIMARY KEY,
  customer_id BIGINT NOT NULL,
  total DECIMAL(10,2),
  paid BOOLEAN,
  CONSTRAINT fk_customer FOREIGN KEY (customer_id) REFERENCES customer(id)
);
CREATE TABLE pair (a INT, b INT, PRIMARY KEY (b, a));
`

func open(t *testing.T) (db *mysql.DB, dsn string) {
	t.Helper()
	dsn = my.NewDatabase(t, ddl)
	db, err := mysql.Open(t.Context(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	return db, dsn
}

func TestReadSchema(t *testing.T) {
	t.Parallel()
	db, _ := open(t)

	sch, err := db.ReadSchema(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	want := &schema.Schema{Tables: []*schema.Table{
		{
			Name: "customer",
			Columns: []schema.Column{
				{Name: "id", Type: "bigint", HasDefault: true},
				{Name: "email", Type: "varchar(255)"},
				{Name: "mood", Type: "enum('happy','sad')", Nullable: true},
				{Name: "prefs", Type: "json", Nullable: true},
				{Name: "born", Type: "datetime(3)", Nullable: true},
				{Name: "note", Type: "varchar(20)", Nullable: true, HasDefault: true},
			},
			PrimaryKey: []string{"id"},
		},
		{
			Name: "order",
			Columns: []schema.Column{
				{Name: "id", Type: "int", HasDefault: true},
				{Name: "customer_id", Type: "bigint"},
				{Name: "total", Type: "decimal(10,2)", Nullable: true},
				{Name: "paid", Type: "tinyint(1)", Nullable: true},
			},
			PrimaryKey:  []string{"id"},
			ForeignKeys: []schema.ForeignKey{{Columns: []string{"customer_id"}, RefTable: "customer", RefColumns: []string{"id"}}},
		},
		{
			Name:       "pair",
			Columns:    []schema.Column{{Name: "a", Type: "int"}, {Name: "b", Type: "int"}},
			PrimaryKey: []string{"b", "a"},
		},
	}}
	if diff := cmp.Diff(want, sch); diff != "" {
		t.Errorf("schema (-want +got):\n%s", diff)
	}
}

func TestWriteValuesAndAutoIncrement(t *testing.T) {
	t.Parallel()
	db, dsn := open(t)
	ctx := t.Context()
	if _, err := db.ReadSchema(ctx); err != nil { // as app.Load does: types drive conversions
		t.Fatal(err)
	}

	born := time.Date(1990, 5, 17, 10, 30, 0, 0, time.UTC)
	err := db.Transaction(ctx, nil, func(w app.BatchWriter) error {
		err := w.WriteBatch(ctx, "customer", []string{"id", "email", "mood", "prefs", "born"}, [][]any{
			{int64(1), "a@b.c", "happy", `{"x": [1, "a,'b"]}`, born},
			{int64(41), "", nil, nil, "1990-05-17T10:30:00Z"}, // RFC 3339 text into DATETIME
		})
		if err != nil {
			return err
		}

		return w.WriteBatch(ctx, "order", []string{"id", "customer_id", "total", "paid"},
			[][]any{{int64(1), int64(1), 411.64, true}, {int64(2), int64(41), 12, false}})
	})
	if err != nil {
		t.Fatal(err)
	}

	raw := my.Open(t, dsn)
	var (
		mood       string
		prefsValid bool
		got        time.Time
	)
	if err := raw.QueryRowContext(ctx, `SELECT mood, JSON_VALID(prefs), born FROM customer WHERE id = 1`).Scan(&mood, &prefsValid, &got); err != nil {
		t.Fatal(err)
	}
	if mood != "happy" || !prefsValid || !got.Equal(born) {
		t.Errorf("mood=%s prefsValid=%v born=%v", mood, prefsValid, got)
	}
	if err := raw.QueryRowContext(ctx, `SELECT born FROM customer WHERE id = 41`).Scan(&got); err != nil || !got.Equal(born) {
		t.Errorf("born from text = %v, %v; want %v", got, err, born)
	}

	res, err := raw.ExecContext(ctx, `INSERT INTO customer (email) VALUES ('new')`)
	if err != nil {
		t.Fatal(err)
	}
	if id, _ := res.LastInsertId(); id != 42 {
		t.Errorf("next id = %d, want 42", id)
	}
}

func TestLargeBatchesAreSplit(t *testing.T) {
	t.Parallel()
	db, _ := open(t)
	ctx := t.Context()

	rows := make([][]any, 40000) // 2 columns × 40,000 > 60,000 placeholders
	for i := range rows {
		rows[i] = []any{int64(i + 1), strings.Repeat("x", 200)}
	}
	err := db.Transaction(ctx, nil, func(w app.BatchWriter) error {
		return w.WriteBatch(ctx, "customer", []string{"id", "email"}, rows)
	})
	if err != nil {
		t.Fatal(err)
	}
	if n, err := db.CountRows(ctx, "customer"); err != nil || n != 40000 {
		t.Errorf("CountRows = %d, %v; want 40000", n, err)
	}
}

func TestTransactionRollsBack(t *testing.T) {
	t.Parallel()
	db, _ := open(t)
	ctx := t.Context()

	err := db.Transaction(ctx, nil, func(w app.BatchWriter) error {
		if err := w.WriteBatch(ctx, "customer", []string{"id", "email"}, [][]any{{int64(1), "a"}}); err != nil {
			return err
		}

		return w.WriteBatch(ctx, "order", []string{"id", "customer_id"}, [][]any{{int64(1), int64(99)}})
	})
	if err == nil || !strings.Contains(err.Error(), "foreign key") {
		t.Fatalf("error = %v, want a foreign key violation", err)
	}
	if n, err := db.CountRows(ctx, "customer"); err != nil || n != 0 {
		t.Errorf("customer rows = %d, %v; want 0", n, err)
	}

	boom := errors.New("boom")
	if err := db.Transaction(ctx, nil, func(app.BatchWriter) error { return boom }); !errors.Is(err, boom) {
		t.Errorf("error = %v, want boom", err)
	}
}

func TestOpenRejectsBadDSN(t *testing.T) {
	t.Parallel()

	for _, dsn := range []string{"postgres://x/y", "mysql://localhost"} {
		if _, err := mysql.Open(t.Context(), dsn); err == nil {
			t.Errorf("Open(%q) should fail", dsn)
		}
	}
}
