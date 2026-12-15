//go:build integration

package main

import (
	"errors"
	"strings"
	"testing"

	"github.com/guiyomh/charlatan/internal/app"
)

const shopMySQLDDL = `
CREATE TABLE customer (
  id BIGINT AUTO_INCREMENT PRIMARY KEY,
  first_name VARCHAR(100), last_name VARCHAR(100), email VARCHAR(255) NOT NULL,
  vip BOOLEAN, preferences JSON, tags JSON
);
CREATE TABLE seller (
  id INT AUTO_INCREMENT PRIMARY KEY, name VARCHAR(100), manager_id BIGINT,
  FOREIGN KEY (manager_id) REFERENCES customer(id)
);
CREATE TABLE ` + "`order`" + ` (
  id BIGINT AUTO_INCREMENT PRIMARY KEY,
  customer_id BIGINT NOT NULL, seller_id INT,
  reference VARCHAR(50), total DECIMAL(10,2), created_at DATETIME,
  FOREIGN KEY (customer_id) REFERENCES customer(id),
  FOREIGN KEY (seller_id) REFERENCES seller(id)
);
`

func TestLoadIntoMySQL(t *testing.T) {
	t.Parallel()
	dsn := my.NewDatabase(t, shopMySQLDDL)
	ctx := t.Context()

	out, err := load(t, dsn, "../../testdata/shop")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "Loaded 73 rows") {
		t.Errorf("output = %q", out)
	}

	db := my.Open(t, dsn)
	var customers, orders, jsonOK int
	err = db.QueryRowContext(ctx, "SELECT (SELECT count(*) FROM customer), (SELECT count(*) FROM `order`),"+
		" (SELECT count(*) FROM customer WHERE preferences IS NULL OR JSON_TYPE(tags) = 'ARRAY')").
		Scan(&customers, &orders, &jsonOK)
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
	var fromMySQL, fromSQLite string
	err = db.QueryRowContext(ctx, "SELECT group_concat(email ORDER BY id SEPARATOR '|') FROM customer").Scan(&fromMySQL)
	if err != nil {
		t.Fatal(err)
	}
	err = sqliteDB.QueryRowContext(ctx, "SELECT group_concat(email, '|') FROM (SELECT email FROM customer ORDER BY id)").Scan(&fromSQLite)
	if err != nil {
		t.Fatal(err)
	}
	if fromMySQL != fromSQLite {
		t.Errorf("mysql and sqlite data differ:\n%s\n%s", fromMySQL, fromSQLite)
	}

	if _, err := load(t, dsn, "../../testdata/shop"); !errors.Is(err, app.ErrTableNotEmpty) {
		t.Errorf("second load: error = %v, want ErrTableNotEmpty", err)
	}
}
