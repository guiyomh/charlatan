package main

import (
	"bytes"
	"database/sql"
	"errors"
	"strings"
	"testing"

	"github.com/guiyomh/charlatan/internal/app"
	"github.com/guiyomh/charlatan/internal/terminal"
)

const shop = "../../testdata/shop"

// loadWith runs `charlatan load testdata/shop` with the given flags set by edit.
func loadWith(t *testing.T, dsn string, edit func(*loadCmd)) (string, error) {
	t.Helper()
	var out bytes.Buffer
	cmd := &loadCmd{Paths: []string{shop}, DSN: dsn, Seed: 42, BatchSize: 7}
	edit(cmd)
	err := cmd.run(t.Context(), &out)

	return out.String(), err
}

func appendMode(c *loadCmd)  { c.Append = true }
func truncateYes(c *loadCmd) { c.Truncate, c.Yes = true, true }
func typed(answer string) func(*loadCmd) {
	return func(c *loadCmd) {
		c.Truncate = true
		c.prompt = prompt{in: strings.NewReader(answer + "\n"), out: &bytes.Buffer{}, interactive: true}
	}
}

func TestAppendNumbersAfterExistingRows(t *testing.T) {
	t.Parallel()
	dsn, db := newDB(t, shopDDL)
	if _, err := load(t, dsn, shop); err != nil {
		t.Fatal(err)
	}

	out, err := loadWith(t, dsn, appendMode)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "customer  21    22..42") {
		t.Errorf("output does not show the appended ids:\n%s", out)
	}
	if n := count(t, db, "customer"); n != 42 {
		t.Errorf("customers = %d, want 42", n)
	}
	// New values, not a copy of the first load: generated emails stay unique
	// (customer_william has a fixed email, in both loads).
	var distinct int
	err = db.QueryRowContext(t.Context(),
		`SELECT count(DISTINCT email) FROM customer WHERE email <> 'freedom@example.org'`).Scan(&distinct)
	if err != nil {
		t.Fatal(err)
	}
	if distinct != 40 {
		t.Errorf("distinct generated emails = %d, want 40", distinct)
	}
	// References only target rows of this load.
	var stray int
	err = db.QueryRowContext(t.Context(), `SELECT count(*) FROM "order" WHERE id > 50 AND customer_id <= 21`).Scan(&stray)
	if err != nil || stray != 0 {
		t.Errorf("appended orders pointing at old customers = %d, %v", stray, err)
	}
}

func TestAppendIsDeterministic(t *testing.T) {
	t.Parallel()
	dump := func() string {
		dsn, db := newDB(t, shopDDL)
		for _, edit := range []func(*loadCmd){func(*loadCmd) {}, appendMode} {
			if _, err := loadWith(t, dsn, edit); err != nil {
				t.Fatal(err)
			}
		}

		return dumpCustomers(t, db)
	}
	if a, b := dump(), dump(); a != b {
		t.Errorf("two appends from the same state differ:\n%s\n%s", a, b)
	}
}

func TestTruncate(t *testing.T) {
	t.Parallel()
	fresh, freshDB := newDB(t, shopDDL)
	if _, err := load(t, fresh, shop); err != nil {
		t.Fatal(err)
	}
	want := dumpCustomers(t, freshDB)

	tests := []struct {
		name    string
		edit    func(*loadCmd)
		wantErr error
	}{
		{name: "typed database name", edit: typed("shop.db")},
		{name: "--yes", edit: truncateYes},
		{name: "wrong name", edit: typed("prod"), wantErr: terminal.ErrNotConfirmed},
		{name: "no terminal, no --yes", edit: func(c *loadCmd) { c.Truncate = true }, wantErr: app.ErrConfirmationRequired},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			dsn, db := newDB(t, shopDDL)
			if _, err := load(t, dsn, shop); err != nil {
				t.Fatal(err)
			}
			if _, err := loadWith(t, dsn, appendMode); err != nil {
				t.Fatal(err)
			}

			out, err := loadWith(t, dsn, tt.edit)
			if !errors.Is(err, tt.wantErr) || (tt.wantErr == nil && err != nil) {
				t.Fatalf("error = %v, want %v", err, tt.wantErr)
			}
			if tt.wantErr != nil {
				if n := count(t, db, "customer"); n != 42 {
					t.Errorf("a refused truncate changed the data: %d customers, want 42", n)
				}

				return
			}
			if !strings.Contains(out, "Emptied 3 tables (146 rows).") {
				t.Errorf("output = %q", out)
			}
			if got := dumpCustomers(t, db); got != want {
				t.Errorf("truncate + load differs from a load into empty tables:\n%s\n%s", got, want)
			}
		})
	}
}

func TestTruncateEmptyTablesNeedsNoConfirmation(t *testing.T) {
	t.Parallel()
	dsn, _ := newDB(t, shopDDL)
	out, err := loadWith(t, dsn, func(c *loadCmd) { c.Truncate = true })
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "Emptied") {
		t.Errorf("output = %q", out)
	}
}

func TestModeFlags(t *testing.T) {
	t.Parallel()
	dsn, _ := newDB(t, shopDDL)
	if _, err := loadWith(t, dsn, func(c *loadCmd) { c.Yes = true }); err == nil || !strings.Contains(err.Error(), "--yes") {
		t.Errorf("--yes without --truncate: error = %v", err)
	}
}

func TestDescribeTarget(t *testing.T) {
	t.Parallel()
	tests := []struct{ dsn, target, name string }{
		{"postgres://app:secret@db:5432/shop?sslmode=disable", "postgres://app@db:5432/shop", "shop"},
		{"mysql://root:pw@localhost/shop", "mysql://root@localhost/shop", "shop"},
		{"sqlserver://sa:pw@db:1433?database=shop", "sqlserver://sa@db:1433/shop", "shop"},
		{"sqlite://./var/shop.db?_pragma=x", "the SQLite file ./var/shop.db", "shop.db"},
	}
	for _, tt := range tests {
		target, name := describeTarget(tt.dsn)
		if target != tt.target || name != tt.name {
			t.Errorf("describeTarget(%q) = %q, %q; want %q, %q", tt.dsn, target, name, tt.target, tt.name)
		}
	}
}

func dumpCustomers(t *testing.T, db *sql.DB) string {
	t.Helper()
	var s string
	err := db.QueryRowContext(t.Context(),
		`SELECT group_concat(id || ' ' || email, '|') FROM (SELECT id, email FROM customer ORDER BY id)`).Scan(&s)
	if err != nil {
		t.Fatal(err)
	}

	return s
}

func TestNowFlag(t *testing.T) {
	t.Parallel()
	for _, now := range []string{"2030-05-01", "2030-05-01T10:00:00Z"} {
		if _, err := parseNow(now); err != nil {
			t.Errorf("parseNow(%q): %v", now, err)
		}
	}
	dsn, _ := newDB(t, shopDDL)
	if _, err := loadWith(t, dsn, func(c *loadCmd) { c.Now = "01/05/2030" }); err == nil || !strings.Contains(err.Error(), "--now") {
		t.Errorf("invalid --now: error = %v", err)
	}
}
