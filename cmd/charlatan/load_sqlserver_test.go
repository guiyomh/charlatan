//go:build integration

package main

import (
	"errors"
	"strings"
	"testing"

	"github.com/guiyomh/charlatan/internal/app"
)

const shopSQLServerDDL = `
CREATE TABLE customer (
  id BIGINT IDENTITY PRIMARY KEY,
  first_name NVARCHAR(100), last_name NVARCHAR(100), email NVARCHAR(255) NOT NULL,
  vip BIT, preferences NVARCHAR(MAX), tags NVARCHAR(MAX)
);
CREATE TABLE seller (id INT IDENTITY PRIMARY KEY, name NVARCHAR(100), manager_id BIGINT REFERENCES customer(id));
CREATE TABLE [order] (
  id BIGINT IDENTITY PRIMARY KEY,
  customer_id BIGINT NOT NULL REFERENCES customer(id),
  seller_id INT REFERENCES seller(id),
  reference NVARCHAR(50), total DECIMAL(10,2), created_at DATETIME2
);
`

func TestLoadIntoSQLServer(t *testing.T) {
	t.Parallel()
	dsn := ms.NewDatabase(t, shopSQLServerDDL)
	ctx := t.Context()

	out, err := load(t, dsn, "../../testdata/shop")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "Loaded 73 rows") {
		t.Errorf("output = %q", out)
	}

	db := ms.Open(t, dsn)
	var customers, orders, jsonOK int
	err = db.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM customer), (SELECT count(*) FROM [order]),
		(SELECT count(*) FROM customer WHERE preferences IS NULL OR ISJSON(tags) = 1)`).Scan(&customers, &orders, &jsonOK)
	if err != nil {
		t.Fatal(err)
	}
	if customers != 21 || orders != 50 || jsonOK != 21 {
		t.Errorf("customers=%d orders=%d jsonOK=%d", customers, orders, jsonOK)
	}

	// Same seed, same data as SQLite.
	sqliteDSN, sqliteDB := newDB(t, shopDDL)
	if _, err := load(t, sqliteDSN, "../../testdata/shop"); err != nil {
		t.Fatal(err)
	}
	var fromSQLServer, fromSQLite string
	err = db.QueryRowContext(ctx, `SELECT STRING_AGG(email, '|') WITHIN GROUP (ORDER BY id) FROM customer`).Scan(&fromSQLServer)
	if err != nil {
		t.Fatal(err)
	}
	err = sqliteDB.QueryRowContext(ctx, `SELECT group_concat(email, '|') FROM (SELECT email FROM customer ORDER BY id)`).Scan(&fromSQLite)
	if err != nil {
		t.Fatal(err)
	}
	if fromSQLServer != fromSQLite {
		t.Errorf("sqlserver and sqlite data differ:\n%s\n%s", fromSQLServer, fromSQLite)
	}

	if _, err := load(t, dsn, "../../testdata/shop"); !errors.Is(err, app.ErrTableNotEmpty) {
		t.Errorf("second load: error = %v, want ErrTableNotEmpty", err)
	}
}
