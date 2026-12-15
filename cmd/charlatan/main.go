// Command charlatan loads deterministic fake data into SQL databases from YAML fixtures.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"

	"github.com/alecthomas/kong"
)

// Build information, set at link time by goreleaser.
var (
	version = "dev"
	commit  = "none"
	date    = "unknown"
)

type cli struct {
	Load     loadCmd     `cmd:"" help:"Load fixtures into a database (or preview them with --dry-run)."`
	Scaffold scaffoldCmd `cmd:"" help:"Read a database schema and write starter fixtures for it."`
	Version  versionCmd  `cmd:"" help:"Print the version and exit."`
}

type versionCmd struct{}

func (versionCmd) Run(ctx *kong.Context) error {
	if _, err := fmt.Fprintf(ctx.Stdout, "charlatan %s (%s, %s)\n", version, commit, date); err != nil {
		return fmt.Errorf("print version: %w", err)
	}

	return nil
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	kctx := kong.Parse(&cli{},
		kong.Name("charlatan"),
		kong.Description("Expressive, deterministic fixtures generator for SQL databases."),
		kong.UsageOnError(),
		kong.Writers(os.Stdout, os.Stderr),
		kong.BindTo(ctx, (*context.Context)(nil)),
		defaultVars,
	)
	kctx.FatalIfErrorf(kctx.Run())
}
