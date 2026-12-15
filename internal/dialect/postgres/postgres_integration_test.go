//go:build integration

package postgres_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/jackc/pgx/v5"

	"github.com/guiyomh/charlatan/internal/app"
	"github.com/guiyomh/charlatan/internal/dialect/postgres"
	"github.com/guiyomh/charlatan/internal/schema"
	"github.com/guiyomh/charlatan/internal/testdb"
)

var pg *testdb.Postgres

func TestMain(m *testing.M) {
	var err error
	if pg, err = testdb.StartPostgres(context.Background()); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	code := m.Run()
	pg.Stop()
	os.Exit(code)
}

const ddl = `
CREATE TYPE mood AS ENUM ('happy', 'sad');
CREATE TABLE customer (
  id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  email text NOT NULL,
  mood mood,
  token uuid,
  prefs jsonb,
  born timestamptz,
  note text DEFAULT 'none'
);
CREATE TABLE "order" (
  id serial PRIMARY KEY,
  customer_id bigint NOT NULL REFERENCES customer(id),
  total numeric(10,2),
  paid boolean
);
CREATE TABLE pair (a int, b int, PRIMARY KEY (b, a));
`

func open(t *testing.T) (*postgres.DB, *pgx.Conn) {
	t.Helper()
	dsn := pg.NewDatabase(t, ddl)
	db, err := postgres.Open(t.Context(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	raw, err := pgx.Connect(t.Context(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = raw.Close(context.Background()) })

	return db, raw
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
				{Name: "email", Type: "text"},
				{Name: "mood", Type: "mood", Nullable: true},
				{Name: "token", Type: "uuid", Nullable: true},
				{Name: "prefs", Type: "jsonb", Nullable: true},
				{Name: "born", Type: "timestamp with time zone", Nullable: true},
				{Name: "note", Type: "text", Nullable: true, HasDefault: true},
			},
			PrimaryKey: []string{"id"},
		},
		{
			Name: "order",
			Columns: []schema.Column{
				{Name: "id", Type: "integer", HasDefault: true},
				{Name: "customer_id", Type: "bigint"},
				{Name: "total", Type: "numeric(10,2)", Nullable: true},
				{Name: "paid", Type: "boolean", Nullable: true},
			},
			PrimaryKey:  []string{"id"},
			ForeignKeys: []schema.ForeignKey{{Columns: []string{"customer_id"}, RefTable: "customer", RefColumns: []string{"id"}}},
		},
		{
			Name:       "pair",
			Columns:    []schema.Column{{Name: "a", Type: "integer"}, {Name: "b", Type: "integer"}},
			PrimaryKey: []string{"b", "a"},
		},
	}}
	if diff := cmp.Diff(want, sch); diff != "" {
		t.Errorf("schema (-want +got):\n%s", diff)
	}
}

// Values arrive as Go types from generators; PostgreSQL parses their text form.
func TestCopyParsesEveryType(t *testing.T) {
	t.Parallel()
	db, raw := open(t)
	ctx := t.Context()

	born := time.Date(1990, 5, 17, 10, 30, 0, 0, time.UTC)
	rows := [][]any{
		{int64(1), "a@b.c", "happy", "6ba7b810-9dad-11d1-80b4-00c04fd430c8", `{"x": [1, "a,\"b\""]}`, born},
		{int64(2), "", nil, nil, nil, "1990-05-17T10:30:00Z"},
	}
	err := db.Transaction(ctx, []string{"customer", "order"}, func(w app.BatchWriter) error {
		if err := w.WriteBatch(ctx, "customer", []string{"id", "email", "mood", "token", "prefs", "born"}, rows); err != nil {
			return err
		}

		return w.WriteBatch(ctx, "order", []string{"id", "customer_id", "total", "paid"},
			[][]any{{int64(1), int64(1), 411.64, true}, {int64(2), int64(2), 12, false}})
	})
	if err != nil {
		t.Fatal(err)
	}

	var (
		email        string
		mood, token  *string
		prefs        map[string]any
		gotBorn      time.Time
		emptyIsEmpty bool
	)
	err = raw.QueryRow(ctx, `SELECT email, mood::text, token::text, prefs, born FROM customer WHERE id = 1`).
		Scan(&email, &mood, &token, &prefs, &gotBorn)
	if err != nil {
		t.Fatal(err)
	}
	if *mood != "happy" || *token != "6ba7b810-9dad-11d1-80b4-00c04fd430c8" || !gotBorn.Equal(born) {
		t.Errorf("got mood=%v token=%v born=%v", *mood, *token, gotBorn)
	}
	if diff := cmp.Diff(map[string]any{"x": []any{float64(1), `a,"b"`}}, prefs); diff != "" {
		t.Errorf("prefs (-want +got):\n%s", diff)
	}
	if err := raw.QueryRow(ctx, `SELECT email = '' AND mood IS NULL FROM customer WHERE id = 2`).Scan(&emptyIsEmpty); err != nil {
		t.Fatal(err)
	}
	if !emptyIsEmpty {
		t.Error("an empty string must stay an empty string, and nil must become NULL")
	}
}

func TestSequencesMovePastLoadedIDs(t *testing.T) {
	t.Parallel()
	db, raw := open(t)
	ctx := t.Context()

	err := db.Transaction(ctx, []string{"customer", "order"}, func(w app.BatchWriter) error {
		if err := w.WriteBatch(ctx, "customer", []string{"id", "email"}, [][]any{{int64(1), "a"}, {int64(41), "b"}}); err != nil {
			return err
		}

		return w.WriteBatch(ctx, "order", []string{"id", "customer_id"}, [][]any{{int64(7), int64(1)}})
	})
	if err != nil {
		t.Fatal(err)
	}

	var customerID, orderID int64
	if err := raw.QueryRow(ctx, `INSERT INTO customer (email) VALUES ('new') RETURNING id`).Scan(&customerID); err != nil {
		t.Fatal(err)
	}
	if err := raw.QueryRow(ctx, `INSERT INTO "order" (customer_id) VALUES (1) RETURNING id`).Scan(&orderID); err != nil {
		t.Fatal(err)
	}
	if customerID != 42 || orderID != 8 {
		t.Errorf("next ids = %d, %d; want 42, 8", customerID, orderID)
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
	err = db.Transaction(ctx, nil, func(app.BatchWriter) error { return boom })
	if !errors.Is(err, boom) {
		t.Errorf("error = %v, want boom", err)
	}
}
