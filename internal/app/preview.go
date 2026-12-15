// Package app holds charlatan's use cases. Load writes to a database;
// Preview and Scaffold only read, and take no writer.
package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"time"

	"github.com/guiyomh/charlatan/internal/fixture"
	"github.com/guiyomh/charlatan/internal/gen"
	"github.com/guiyomh/charlatan/internal/plan"
)

// PreviewOptions tune a dry run.
type PreviewOptions struct {
	Seed uint64
	// Sample is the number of rows shown per table.
	Sample int
	// Now is the reference date of date generators; zero means the default.
	Now time.Time
}

// PreviewReport describes what a load would insert.
type PreviewReport struct {
	Seed uint64
	// Tables in insertion order.
	Tables []TablePreview
	// Rows is the total number of rows.
	Rows int
	// Digest is a SHA-256 of every generated row: equal digests mean identical data.
	Digest string
}

// TablePreview summarizes one table.
type TablePreview struct {
	Name       string
	PrimaryKey string
	Rows       int
	Sample     []SampleRow
}

// SampleRow is a generated row shown in a preview.
type SampleRow struct {
	Name    string
	ID      int64
	Columns []string
	Values  []any
}

// Preview loads the fixtures, builds the plan and generates every row
// without touching any database. Generating all rows validates every
// reference and generator, and feeds the digest.
func Preview(ctx context.Context, sources []fixture.Source, opts PreviewOptions) (*PreviewReport, error) {
	set, err := fixture.Load(sources...)
	if err != nil {
		return nil, err // fixture errors carry their file, line and column
	}
	p, err := plan.Build(set, plan.Options{Seed: opts.Seed, Now: opts.Now})
	if err != nil {
		return nil, err // plan errors carry their position or cycle path
	}

	report := &PreviewReport{Seed: opts.Seed}
	digest := sha256.New()

	for _, t := range p.Tables {
		tp := TablePreview{Name: t.Name, PrimaryKey: t.PrimaryKey, Rows: t.Count}
		for _, b := range t.Blocks {
			for row, err := range gen.Rows(p, b) {
				if err != nil {
					return nil, fmt.Errorf("generate %s.%s: %w", t.Name, b.Name, err)
				}
				if err := ctx.Err(); err != nil {
					return nil, fmt.Errorf("preview: %w", err)
				}
				line, err := json.Marshal([]any{t.Name, row.Name, row.ID, b.Columns, row.Values})
				if err != nil {
					return nil, fmt.Errorf("encode %s.%s: %w", t.Name, row.Name, err)
				}
				digest.Write(append(line, '\n'))
				if len(tp.Sample) < opts.Sample {
					tp.Sample = append(tp.Sample, SampleRow{Name: row.Name, ID: row.ID, Columns: b.Columns, Values: row.Values})
				}
			}
		}
		report.Rows += t.Count
		report.Tables = append(report.Tables, tp)
	}
	report.Digest = "sha256:" + hex.EncodeToString(digest.Sum(nil))

	return report, nil
}
