//go:build integration

package main

import (
	"context"
	"fmt"
	"os"
	"testing"

	"golang.org/x/sync/errgroup"

	"github.com/guiyomh/charlatan/internal/testdb"
)

var (
	pg *testdb.Postgres
	my *testdb.MySQL
	ms *testdb.SQLServer
)

// TestMain starts one container per database, in parallel, for the whole package.
func TestMain(m *testing.M) {
	var g errgroup.Group
	g.Go(func() (err error) { pg, err = testdb.StartPostgres(context.Background()); return err })
	g.Go(func() (err error) { my, err = testdb.StartMySQL(context.Background()); return err })
	g.Go(func() (err error) { ms, err = testdb.StartSQLServer(context.Background()); return err })
	err := g.Wait()

	code := 1
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
	} else {
		code = m.Run()
	}
	if pg != nil {
		pg.Stop()
	}
	if my != nil {
		my.Stop()
	}
	if ms != nil {
		ms.Stop()
	}
	os.Exit(code)
}
