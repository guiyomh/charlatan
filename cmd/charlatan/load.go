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
	"github.com/guiyomh/charlatan/internal/expr"
	"github.com/guiyomh/charlatan/internal/fixture"
	"github.com/guiyomh/charlatan/internal/seed"
	"github.com/guiyomh/charlatan/internal/terminal"
)

type loadCmd struct {
	Paths     []string `arg:"" name:"path" help:"Fixture files or directories." type:"path"`
	DSN       string   `help:"Database URL: mysql://…, postgres://…, sqlserver://… or sqlite://path.db." env:"CHARLATAN_DSN"`
	Seed      uint64   `help:"Seed for the generated data; the same seed always gives the same data." default:"${default_seed}"`
	Now       string   `help:"Reference date of date generators ({date}, {year}, {pastdate}…), as YYYY-MM-DD or RFC 3339; it never moves on its own, so data stays the same over time." default:"${default_now}"`
	DryRun    bool     `help:"Generate everything and print a summary, without touching the database."`
	Sample    int      `help:"Rows shown per table with --dry-run." default:"3"`
	BatchSize int      `help:"Rows sent per insert." default:"1000"`
	Append    bool     `help:"Add rows after the existing ones: ids start after MAX(id) of each table." xor:"mode"`
	Truncate  bool     `help:"Empty the target tables before loading, after typing the database name to confirm." xor:"mode"`
	Yes       bool     `help:"With --truncate, empty the tables without asking (CI, scripts)."`

	// prompt is where --truncate asks for confirmation; tests leave it empty.
	prompt prompt
}

// prompt is the terminal used to confirm --truncate.
type prompt struct {
	in          io.Reader
	out         io.Writer
	interactive bool
}

func (c *loadCmd) Run(ctx context.Context, kctx *kong.Context) error {
	c.prompt = prompt{in: os.Stdin, out: kctx.Stderr, interactive: terminal.IsTerminal(os.Stdin)}

	return c.run(ctx, kctx.Stdout)
}

func (c *loadCmd) options() (app.LoadOptions, error) {
	now, err := parseNow(c.Now)
	if err != nil {
		return app.LoadOptions{}, err
	}
	opts := app.LoadOptions{Seed: c.Seed, BatchSize: c.BatchSize, Now: now}
	switch {
	case c.Yes && !c.Truncate:
		return opts, errors.New("--yes only applies to --truncate")
	case c.Append:
		opts.Mode = app.ModeAppend
	case c.Truncate:
		opts.Mode = app.ModeTruncate
		target, name := describeTarget(c.DSN)
		out := c.prompt.out
		if out == nil {
			out = io.Discard
		}
		opts.Confirm = &terminal.Confirmer{
			In: c.prompt.in, Out: out, Interactive: c.prompt.interactive, AssumeYes: c.Yes,
			Target: target, Name: name,
		}
	}

	return opts, nil
}

func (c *loadCmd) run(ctx context.Context, out io.Writer) error {
	sources, err := sourcesFromPaths(c.Paths)
	if err != nil {
		return err
	}

	if c.DryRun {
		now, err := parseNow(c.Now)
		if err != nil {
			return err
		}
		report, err := app.Preview(ctx, sources, app.PreviewOptions{Seed: c.Seed, Sample: c.Sample, Now: now})
		if err != nil {
			return err
		}

		return printPreview(out, report)
	}

	if c.DSN == "" {
		return errors.New("--dsn is required (or use --dry-run)")
	}
	opts, err := c.options()
	if err != nil {
		return err
	}
	db, err := openDatabase(ctx, c.DSN)
	if err != nil {
		return err
	}
	report, err := app.Load(ctx, sources, db, opts)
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
	if len(r.Truncated) > 0 {
		rows := 0
		for _, t := range r.Truncated {
			rows += t.Rows
		}
		fmt.Fprintf(tw, "Emptied %d tables (%d rows).\n", len(r.Truncated), rows)
	}
	fmt.Fprintf(tw, "Loaded %d rows in %s (seed %d).\n\n", r.Rows, r.Duration.Round(time.Millisecond), r.Seed)
	fmt.Fprintln(tw, "#\tTABLE\tROWS\tIDS")
	for i, t := range r.Tables {
		ids := "-"
		if t.Rows > 0 {
			ids = fmt.Sprintf("%d..%d", t.FirstID, t.FirstID+int64(t.Rows)-1)
		}
		fmt.Fprintf(tw, "%d\t%s\t%d\t%s\n", i+1, t.Name, t.Rows, ids)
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

var defaultVars = kong.Vars{
	"default_seed": strconv.FormatUint(seed.Default, 10),
	"default_now":  expr.DefaultNow.Format(time.DateOnly),
}

// parseNow reads --now; empty means the default reference date.
func parseNow(s string) (time.Time, error) {
	if s == "" {
		return time.Time{}, nil
	}
	for _, layout := range []string{time.DateOnly, time.RFC3339} {
		if t, err := time.Parse(layout, s); err == nil {
			return t, nil
		}
	}

	return time.Time{}, fmt.Errorf("--now %q: expected YYYY-MM-DD or RFC 3339 (2026-01-01T12:00:00Z)", s)
}
