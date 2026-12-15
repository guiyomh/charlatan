package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/alecthomas/kong"

	"github.com/guiyomh/charlatan/internal/app"
	"github.com/guiyomh/charlatan/internal/fixture"
	"github.com/guiyomh/charlatan/internal/seed"
)

type loadCmd struct {
	Paths     []string `arg:"" name:"path" help:"Fixture files or directories." type:"path"`
	DSN       string   `help:"Database URL: mysql://…, postgres://…, sqlserver://… or sqlite://path.db." env:"CHARLATAN_DSN"`
	Seed      uint64   `help:"Seed for the generated data; the same seed always gives the same data." default:"${default_seed}"`
	DryRun    bool     `help:"Generate everything and print a summary, without touching the database."`
	Sample    int      `help:"Rows shown per table with --dry-run." default:"3"`
	BatchSize int      `help:"Rows sent per insert." default:"1000"`
}

func (c *loadCmd) Run(ctx context.Context, kctx *kong.Context) error {
	return c.run(ctx, kctx.Stdout)
}

func (c *loadCmd) run(ctx context.Context, out io.Writer) error {
	sources, err := sourcesFromPaths(c.Paths)
	if err != nil {
		return err
	}

	if c.DryRun {
		report, err := app.Preview(ctx, sources, app.PreviewOptions{Seed: c.Seed, Sample: c.Sample})
		if err != nil {
			return err
		}

		return printPreview(out, report)
	}

	if c.DSN == "" {
		return errors.New("--dsn is required (or use --dry-run)")
	}
	db, err := openDatabase(ctx, c.DSN)
	if err != nil {
		return err
	}
	report, err := app.Load(ctx, sources, db, app.LoadOptions{Seed: c.Seed, BatchSize: c.BatchSize})
	if err != nil {
		return errors.Join(err, db.Close())
	}
	if err := db.Close(); err != nil {
		return fmt.Errorf("close database: %w", err)
	}

	return printLoad(out, report)
}

func printLoad(w io.Writer, r *app.LoadReport) error {
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintf(tw, "Loaded %d rows in %s (seed %d).\n\n", r.Rows, r.Duration.Round(time.Millisecond), r.Seed)
	fmt.Fprintln(tw, "#\tTABLE\tROWS")
	for i, t := range r.Tables {
		fmt.Fprintf(tw, "%d\t%s\t%d\n", i+1, t.Name, t.Rows)
	}
	if err := tw.Flush(); err != nil {
		return fmt.Errorf("print report: %w", err)
	}

	return nil
}

// sourcesFromPaths turns command-line paths into fixture sources.
func sourcesFromPaths(paths []string) ([]fixture.Source, error) {
	sources := make([]fixture.Source, 0, len(paths))
	for _, p := range paths {
		info, err := os.Stat(p)
		if err != nil {
			return nil, fmt.Errorf("fixtures: %w", err)
		}
		display := relativeToCwd(p)
		if info.IsDir() {
			sources = append(sources, fixture.Source{FS: os.DirFS(p), Root: ".", Display: display})

			continue
		}
		sources = append(sources, fixture.Source{
			FS:      os.DirFS(filepath.Dir(p)),
			Root:    filepath.Base(p),
			Display: filepath.ToSlash(filepath.Dir(display)),
		})
	}

	return sources, nil
}

func relativeToCwd(p string) string {
	wd, err := os.Getwd()
	if err != nil {
		return p
	}
	if rel, err := filepath.Rel(wd, p); err == nil && !strings.HasPrefix(rel, "..") {
		return filepath.ToSlash(rel)
	}

	return filepath.ToSlash(p)
}

func printPreview(w io.Writer, r *app.PreviewReport) error {
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintf(tw, "Dry run (seed %d): nothing was written.\n\n", r.Seed)
	fmt.Fprintln(tw, "#\tTABLE\tROWS")
	for i, t := range r.Tables {
		fmt.Fprintf(tw, "%d\t%s\t%d\n", i+1, t.Name, t.Rows)
	}
	fmt.Fprintf(tw, "\t%s\t%d\n", "total", r.Rows)
	if err := tw.Flush(); err != nil {
		return fmt.Errorf("print preview: %w", err)
	}

	for _, t := range r.Tables {
		if len(t.Sample) == 0 {
			continue
		}
		fmt.Fprintf(w, "\n%s (first %d rows)\n", t.Name, len(t.Sample))
		for _, s := range t.Sample {
			obj := make(map[string]any, len(s.Columns)+1)
			obj[t.PrimaryKey] = s.ID
			for i, c := range s.Columns {
				obj[c] = s.Values[i]
			}
			data, err := json.Marshal(obj)
			if err != nil {
				return fmt.Errorf("print %s: %w", s.Name, err)
			}
			fmt.Fprintf(w, "  %s  %s\n", s.Name, data)
		}
	}

	_, err := fmt.Fprintf(w, "\nDigest: %s\n", r.Digest)
	if err != nil {
		return fmt.Errorf("print preview: %w", err)
	}

	return nil
}

var defaultVars = kong.Vars{"default_seed": strconv.FormatUint(seed.Default, 10)}
