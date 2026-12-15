package main

import (
	"context"
	"fmt"
	"io"
	"net/url"
	"path/filepath"
	"slices"
	"strings"

	"github.com/guiyomh/charlatan/internal/app"
	"github.com/guiyomh/charlatan/internal/dialect/mysql"
	"github.com/guiyomh/charlatan/internal/dialect/postgres"
	"github.com/guiyomh/charlatan/internal/dialect/sqlite"
	"github.com/guiyomh/charlatan/internal/dialect/sqlserver"
)

// database is a dialect, ready for app.Load.
type database interface {
	app.Database
	io.Closer
}

// openDatabase picks the dialect from the DSN scheme.
func openDatabase(ctx context.Context, dsn string) (database, error) { //nolint:ireturn // the dialect is chosen at runtime
	scheme, _, ok := strings.Cut(dsn, "://")
	if !ok {
		return nil, fmt.Errorf("invalid DSN %q: expected scheme://…", dsn)
	}
	switch {
	case scheme == sqlite.Scheme:
		db, err := sqlite.Open(dsn)
		if err != nil {
			return nil, fmt.Errorf("open database: %w", err)
		}

		return db, nil
	case slices.Contains(postgres.Schemes, scheme):
		db, err := postgres.Open(ctx, dsn)
		if err != nil {
			return nil, fmt.Errorf("open database: %w", err)
		}

		return db, nil
	case scheme == mysql.Scheme:
		db, err := mysql.Open(ctx, dsn)
		if err != nil {
			return nil, fmt.Errorf("open database: %w", err)
		}

		return db, nil
	case scheme == sqlserver.Scheme:
		db, err := sqlserver.Open(ctx, dsn)
		if err != nil {
			return nil, fmt.Errorf("open database: %w", err)
		}

		return db, nil
	default:
		return nil, fmt.Errorf("unknown database %q: use mysql://, postgres://, sqlserver:// or sqlite://", scheme)
	}
}

// describeTarget returns the database of a DSN without its password, and
// the name to type to confirm --truncate.
func describeTarget(dsn string) (target, name string) {
	scheme, rest, _ := strings.Cut(dsn, "://")
	if scheme == sqlite.Scheme {
		file, _, _ := strings.Cut(rest, "?")

		return "the SQLite file " + file, filepath.Base(file)
	}

	u, err := url.Parse(dsn)
	if err != nil {
		return scheme + " database", scheme
	}
	name = strings.TrimPrefix(u.Path, "/")
	if db := u.Query().Get("database"); db != "" { // sqlserver
		name = db
	}
	if u.User != nil {
		u.User = url.User(u.User.Username())
	}
	u.RawQuery, u.Path = "", "/"+name

	return u.String(), name
}
