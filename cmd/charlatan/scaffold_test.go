package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// scaffoldAndLoad scaffolds dsn into a file, then loads that file back.
func scaffoldAndLoad(t *testing.T, dsn string) (fixtures, out string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "fixtures.yaml")
	cmd := &scaffoldCmd{DSN: dsn, Rows: 5, Output: path}
	if err := cmd.run(t.Context(), &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	out, err = load(t, dsn, path)
	if err != nil {
		t.Fatalf("loading the scaffold failed: %v\n%s", err, data)
	}

	return string(data), out
}

func TestScaffoldLoadsBack(t *testing.T) {
	t.Parallel()
	dsn, db := newDB(t, shopDDL)

	fixtures, out := scaffoldAndLoad(t, dsn)
	if !strings.Contains(fixtures, "customer_id: '@customer_*'") {
		t.Errorf("fixtures:\n%s", fixtures)
	}
	if !strings.Contains(out, "Loaded 15 rows") {
		t.Errorf("output = %q", out)
	}
	var orphans int
	err := db.QueryRowContext(t.Context(),
		`SELECT count(*) FROM "order" WHERE customer_id NOT IN (SELECT id FROM customer)`).Scan(&orphans)
	if err != nil || orphans != 0 {
		t.Errorf("orphan orders = %d, %v", orphans, err)
	}
}

func TestScaffoldToStdoutAndOverwrite(t *testing.T) {
	t.Parallel()
	dsn, _ := newDB(t, shopDDL)

	var out bytes.Buffer
	if err := (&scaffoldCmd{DSN: dsn, Tables: []string{"customer"}, Rows: 2}).run(t.Context(), &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "customer_{1..2}:") || strings.Contains(out.String(), "order:") {
		t.Errorf("output = %q", out.String())
	}

	path := filepath.Join(t.TempDir(), "fixtures.yaml")
	if err := os.WriteFile(path, []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	err := (&scaffoldCmd{DSN: dsn, Output: path}).run(t.Context(), &out)
	if err == nil || !strings.Contains(err.Error(), "--force") {
		t.Errorf("overwriting without --force: error = %v", err)
	}
	if err := (&scaffoldCmd{DSN: dsn, Output: path, Force: true}).run(t.Context(), &out); err != nil {
		t.Errorf("--force: %v", err)
	}
}
