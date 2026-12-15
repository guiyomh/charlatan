// Command charlatan loads deterministic fake data into SQL databases from YAML fixtures.
package main

import (
	"fmt"
	"os"

	"github.com/alecthomas/kong"
)

// Build information, set at link time by goreleaser.
var (
	version = "dev"
	commit  = "none"
	date    = "unknown"
)

type cli struct {
	Version versionCmd `cmd:"" help:"Print the version and exit."`
}

type versionCmd struct{}

func (versionCmd) Run(ctx *kong.Context) error {
	if _, err := fmt.Fprintf(ctx.Stdout, "charlatan %s (%s, %s)\n", version, commit, date); err != nil {
		return fmt.Errorf("print version: %w", err)
	}

	return nil
}

func main() {
	ctx := kong.Parse(&cli{},
		kong.Name("charlatan"),
		kong.Description("Expressive, deterministic fixtures generator for SQL databases."),
		kong.UsageOnError(),
		kong.Writers(os.Stdout, os.Stderr),
	)
	ctx.FatalIfErrorf(ctx.Run())
}
