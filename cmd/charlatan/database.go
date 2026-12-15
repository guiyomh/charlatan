package main

import (
	"fmt"
	"io"
	"strings"

	"github.com/guiyomh/charlatan/internal/app"
	"github.com/guiyomh/charlatan/internal/dialect/sqlite"
)

// database is a dialect, ready for app.Load.
type database interface {
	app.Database
	io.Closer
}

// openDatabase picks the dialect from the DSN scheme.
func openDatabase(dsn string) (database, error) { //nolint:ireturn // the dialect is chosen at runtime
	scheme, _, ok := strings.Cut(dsn, "://")
	if !ok {
		return nil, fmt.Errorf("invalid DSN %q: expected scheme://…", dsn)
	}
	switch scheme {
	case sqlite.Scheme:
		db, err := sqlite.Open(dsn)
		if err != nil {
			return nil, fmt.Errorf("open database: %w", err)
		}

		return db, nil
	case "mysql", "postgres", "postgresql", "sqlserver":
		return nil, fmt.Errorf("%s is not supported yet: only sqlite:// is available for now", scheme)
	default:
		return nil, fmt.Errorf("unknown database %q: use mysql://, postgres://, sqlserver:// or sqlite://", scheme)
	}
}
