//go:build integration

// Package testdb starts throwaway databases for integration tests.
package testdb

import (
	"context"
	"fmt"
	"os"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/testcontainers/testcontainers-go"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"
)

// PostgresImage is the image used by integration tests.
const PostgresImage = "postgres:16.13-alpine"

// Postgres is a running PostgreSQL container shared by the tests of a package.
type Postgres struct {
	container *tcpostgres.PostgresContainer
	adminDSN  string
	next      atomic.Int64
}

// StartPostgres starts a container; call it from TestMain and Stop it after m.Run.
func StartPostgres(ctx context.Context) (*Postgres, error) {
	ctr, err := tcpostgres.Run(ctx, PostgresImage,
		tcpostgres.WithDatabase("charlatan"),
		tcpostgres.WithUsername("charlatan"),
		tcpostgres.WithPassword("charlatan"),
		tcpostgres.BasicWaitStrategies(),
	)
	if err != nil {
		return nil, fmt.Errorf("start postgres: %w", err)
	}
	dsn, err := ctr.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		return nil, fmt.Errorf("postgres dsn: %w", err)
	}

	return &Postgres{container: ctr, adminDSN: dsn}, nil
}

// Stop removes the container.
func (p *Postgres) Stop() {
	if err := testcontainers.TerminateContainer(p.container); err != nil {
		fmt.Fprintln(os.Stderr, "stop postgres:", err)
	}
}

// NewDatabase creates an empty database, runs ddl in it and returns its DSN.
// Databases are never shared between tests.
func (p *Postgres) NewDatabase(t *testing.T, ddl string) string {
	t.Helper()
	ctx := t.Context()

	admin, err := pgx.Connect(ctx, p.adminDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close(context.WithoutCancel(ctx))

	name := fmt.Sprintf("test_%d", p.next.Add(1))
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatal(err)
	}

	cfg, err := pgx.ParseConfig(p.adminDSN)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Database = name
	dsn := fmt.Sprintf("postgres://%s:%s@%s:%d/%s?sslmode=disable", cfg.User, cfg.Password, cfg.Host, cfg.Port, name)

	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(context.WithoutCancel(ctx))
	if _, err := conn.Exec(ctx, ddl); err != nil {
		t.Fatal(err)
	}

	return dsn
}
