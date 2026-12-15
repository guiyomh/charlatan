//go:build integration

package sqlserver_test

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
	"github.com/guiyomh/charlatan/internal/dialect/sqlserver"
	"github.com/guiyomh/charlatan/internal/schema"
	"github.com/guiyomh/charlatan/internal/testdb"
)

var ms *testdb.SQLServer

func TestMain(m *testing.M) {
	var err error
	if ms, err = testdb.StartSQLServer(context.Background()); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	code := m.Run()
	ms.Stop()
	os.Exit(code)
}

const ddl = `
CREATE TABLE customer (
  id BIGINT IDENTITY(1,1) PRIMARY KEY,
  email NVARCHAR(255) NOT NULL,
  prefs NVARCHAR(MAX),
  born DATETIME2(3),
  note NVARCHAR(20) DEFAULT 'none'
);
CREATE TABLE [order] (
  id INT IDENTITY(1,1) PRIMARY KEY,
  customer_id BIGINT NOT NULL CONSTRAINT fk_customer REFERENCES customer(id),
  total DECIMAL(10,2),
  paid BIT
);
CREATE TABLE pair (a INT NOT NULL, b INT NOT NULL, CONSTRAINT pk_pair PRIMARY KEY (b, a));
`

func open(t *testing.T) (db *sqlserver.DB, dsn string) {
	t.Helper()
	dsn = ms.NewDatabase(t, ddl)
	db, err := sqlserver.Open(t.Context(), dsn)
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
				{Name: "email", Type: "nvarchar"},
				{Name: "prefs", Type: "nvarchar", Nullable: true},
				{Name: "born", Type: "datetime2", Nullable: true},
				{Name: "note", Type: "nvarchar", Nullable: true, HasDefault: true},
			},
			PrimaryKey: []string{"id"},
		},
		{
			Name: "order",
			Columns: []schema.Column{
				{Name: "id", Type: "int", HasDefault: true},
				{Name: "customer_id", Type: "bigint"},
				{Name: "total", Type: "decimal", Nullable: true},
				{Name: "paid", Type: "bit", Nullable: true},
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

func TestWriteValuesKeepsIdentities(t *testing.T) {
	t.Parallel()
	db, dsn := open(t)
	ctx := t.Context()

	born := time.Date(1990, 5, 17, 10, 30, 0, 0, time.UTC)
	err := db.Transaction(ctx, nil, func(w app.BatchWriter) error {
		err := w.WriteBatch(ctx, "customer", []string{"id", "email", "prefs", "born"}, [][]any{
			{int64(1), "a@b.c", `{"x": [1, "a,'b"]}`, born},
			{int64(41), "", nil, "1990-05-17T10:30:00Z"},
		})
		if err != nil {
			return err
		}

		return w.WriteBatch(ctx, "order", []string{"id", "customer_id", "total", "paid"},
			[][]any{{int64(7), int64(1), 411.64, true}, {int64(8), int64(41), 12, false}})
	})
	if err != nil {
		t.Fatal(err)
	}

	raw := ms.Open(t, dsn)
	var (
		ids       string
		jsonValid bool
		got       time.Time
	)
	err = raw.QueryRowContext(ctx, `SELECT STRING_AGG(CAST(id AS varchar), ',') WITHIN GROUP (ORDER BY id) FROM customer`).Scan(&ids)
	if err != nil || ids != "1,41" {
		t.Errorf("ids = %q, %v; want 1,41 (explicit ids must be kept)", ids, err)
	}
	if err := raw.QueryRowContext(ctx, `SELECT CAST(ISJSON(prefs) AS bit), born FROM customer WHERE id = 1`).Scan(&jsonValid, &got); err != nil {
		t.Fatal(err)
	}
	if !jsonValid || !got.Equal(born) {
		t.Errorf("jsonValid=%v born=%v", jsonValid, got)
	}
	if err := raw.QueryRowContext(ctx, `SELECT born FROM customer WHERE id = 41`).Scan(&got); err != nil || !got.Equal(born) {
		t.Errorf("born from text = %v, %v; want %v", got, err, born)
	}

	var next int64
	if err := raw.QueryRowContext(ctx, `INSERT INTO customer (email) OUTPUT INSERTED.id VALUES ('new')`).Scan(&next); err != nil {
		t.Fatal(err)
	}
	if next != 42 {
		t.Errorf("next id = %d, want 42", next)
	}
}

func TestLargeBatchesAreSplit(t *testing.T) {
	t.Parallel()
	db, _ := open(t)
	ctx := t.Context()

	rows := make([][]any, 5000) // > 1,000 rows per VALUES and > 2,100 parameters
	for i := range rows {
		rows[i] = []any{int64(i + 1), "user@example.org"}
	}
	err := db.Transaction(ctx, nil, func(w app.BatchWriter) error {
		return w.WriteBatch(ctx, "customer", []string{"id", "email"}, rows)
	})
	if err != nil {
		t.Fatal(err)
	}
	if n, err := db.CountRows(ctx, "customer"); err != nil || n != 5000 {
		t.Errorf("CountRows = %d, %v; want 5000", n, err)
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
	if err == nil || !strings.Contains(err.Error(), "FOREIGN KEY") {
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
