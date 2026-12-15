package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/alecthomas/kong"

	"github.com/guiyomh/charlatan/internal/app"
)

type scaffoldCmd struct {
	DSN    string   `help:"Database URL to read the schema from." env:"CHARLATAN_DSN" required:""`
	Tables []string `help:"Only these tables (comma-separated)." sep:","`
	Rows   int      `help:"Rows per table in the generated fixtures." default:"10"`
	Output string   `short:"o" help:"Write to this file instead of the standard output." type:"path"`
	Force  bool     `help:"Overwrite the --output file if it exists."`
}

func (c *scaffoldCmd) Run(ctx context.Context, kctx *kong.Context) error {
	return c.run(ctx, kctx.Stdout)
}

func (c *scaffoldCmd) run(ctx context.Context, out io.Writer) error {
	if c.Output != "" && !c.Force {
		if _, err := os.Stat(c.Output); err == nil {
			return fmt.Errorf("%s already exists: use --force to overwrite it", c.Output)
		}
	}

	db, err := openDatabase(ctx, c.DSN)
	if err != nil {
		return err
	}
	target, _ := describeTarget(c.DSN)
	data, err := app.Scaffold(ctx, db, app.ScaffoldOptions{Tables: c.Tables, Rows: c.Rows, Source: target})
	if err != nil {
		return errors.Join(err, db.Close())
	}
	if err := db.Close(); err != nil {
		return fmt.Errorf("close database: %w", err)
	}

	if c.Output == "" {
		if _, err := out.Write(data); err != nil {
			return fmt.Errorf("write fixtures: %w", err)
		}

		return nil
	}
	if err := os.WriteFile(c.Output, data, 0o644); err != nil { //nolint:gosec // G306: fixtures are meant to be shared.
		return fmt.Errorf("write fixtures: %w", err)
	}

	return nil
}
