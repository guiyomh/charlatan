//go:build integration

package testdb

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"sync/atomic"
	"testing"

	_ "github.com/microsoft/go-mssqldb" // registers the "sqlserver" driver
	"github.com/testcontainers/testcontainers-go"
	tcmssql "github.com/testcontainers/testcontainers-go/modules/mssql"
)

// SQLServerImage is the image used by integration tests (amd64 only: emulated on arm64 hosts).
const SQLServerImage = "mcr.microsoft.com/mssql/server:2022-latest"

const sqlServerPassword = "Charlatan_2026x"

// SQLServer is a running SQL Server container shared by the tests of a package.
type SQLServer struct {
	container *tcmssql.MSSQLServerContainer
	adminDSN  string
	next      atomic.Int64
}

// StartSQLServer starts a container; call it from TestMain and Stop it after m.Run.
func StartSQLServer(ctx context.Context) (*SQLServer, error) {
	ctr, err := tcmssql.Run(ctx, SQLServerImage,
		tcmssql.WithAcceptEULA(),
		tcmssql.WithPassword(sqlServerPassword),
	)
	if err != nil {
		return nil, fmt.Errorf("start sqlserver: %w", err)
	}
	dsn, err := ctr.ConnectionString(ctx)
	if err != nil {
		return nil, fmt.Errorf("sqlserver dsn: %w", err)
	}

	return &SQLServer{container: ctr, adminDSN: dsn}, nil
}

// Stop removes the container.
func (s *SQLServer) Stop() {
	if err := testcontainers.TerminateContainer(s.container); err != nil {
		fmt.Fprintln(os.Stderr, "stop sqlserver:", err)
	}
}

// NewDatabase creates an empty database, runs ddl in it and returns its sqlserver:// DSN.
func (s *SQLServer) NewDatabase(t *testing.T, ddl string) string {
	t.Helper()
	ctx := t.Context()
	name := fmt.Sprintf("test_%d", s.next.Add(1))

	admin, err := sql.Open("sqlserver", s.adminDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	if _, err := admin.ExecContext(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatal(err)
	}

	u, err := url.Parse(s.adminDSN)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	q.Set("database", name)
	u.RawQuery = q.Encode()
	dsn := u.String()

	db := s.Open(t, dsn)
	if _, err := db.ExecContext(ctx, ddl); err != nil {
		t.Fatal(err)
	}

	return dsn
}

// Open returns a plain connection to a database created by NewDatabase.
func (s *SQLServer) Open(t *testing.T, dsn string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlserver", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	return db
}
