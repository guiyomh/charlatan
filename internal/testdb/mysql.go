//go:build integration

package testdb

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"sync/atomic"
	"testing"

	driver "github.com/go-sql-driver/mysql"
	"github.com/testcontainers/testcontainers-go"
	tcmysql "github.com/testcontainers/testcontainers-go/modules/mysql"
)

// MySQLImage is the image used by integration tests.
const MySQLImage = "mysql:8.4"

// MySQL is a running MySQL container shared by the tests of a package.
type MySQL struct {
	container *tcmysql.MySQLContainer
	host      string
	next      atomic.Int64
}

// StartMySQL starts a container; call it from TestMain and Stop it after m.Run.
func StartMySQL(ctx context.Context) (*MySQL, error) {
	ctr, err := tcmysql.Run(ctx, MySQLImage,
		tcmysql.WithDatabase("charlatan"),
		tcmysql.WithUsername("root"),
		tcmysql.WithPassword("charlatan"),
	)
	if err != nil {
		return nil, fmt.Errorf("start mysql: %w", err)
	}
	host, err := ctr.PortEndpoint(ctx, "3306/tcp", "")
	if err != nil {
		return nil, fmt.Errorf("mysql endpoint: %w", err)
	}

	return &MySQL{container: ctr, host: host}, nil
}

// Stop removes the container.
func (m *MySQL) Stop() {
	if err := testcontainers.TerminateContainer(m.container); err != nil {
		fmt.Fprintln(os.Stderr, "stop mysql:", err)
	}
}

// NewDatabase creates an empty database, runs ddl in it and returns its mysql:// DSN.
func (m *MySQL) NewDatabase(t *testing.T, ddl string) string {
	t.Helper()
	ctx := t.Context()
	name := fmt.Sprintf("test_%d", m.next.Add(1))

	cfg := driver.NewConfig()
	cfg.User, cfg.Passwd, cfg.Net, cfg.Addr = "root", "charlatan", "tcp", m.host
	cfg.MultiStatements = true
	db, err := sql.Open("mysql", cfg.FormatDSN())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.ExecContext(ctx, "CREATE DATABASE "+name+"; USE "+name+"; "+ddl); err != nil {
		t.Fatal(err)
	}

	return fmt.Sprintf("mysql://root:charlatan@%s/%s", m.host, name)
}

// Open returns a plain connection to a database created by NewDatabase.
func (m *MySQL) Open(t *testing.T, dsn string) *sql.DB {
	t.Helper()
	cfg := driver.NewConfig()
	cfg.User, cfg.Passwd, cfg.Net, cfg.Addr = "root", "charlatan", "tcp", m.host
	cfg.DBName = dsn[len("mysql://root:charlatan@"+m.host+"/"):]
	cfg.ParseTime = true
	db, err := sql.Open("mysql", cfg.FormatDSN())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	return db
}
