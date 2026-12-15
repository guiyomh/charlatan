package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/guiyomh/charlatan/internal/fixture"
	"github.com/guiyomh/charlatan/internal/gen"
	"github.com/guiyomh/charlatan/internal/plan"
	"github.com/guiyomh/charlatan/internal/schema"
)

// DefaultBatchSize is the number of rows sent per insert when none is given.
const DefaultBatchSize = 1000

// LoadOptions tune a load.
type LoadOptions struct {
	Seed      uint64
	BatchSize int
}

// LoadReport describes what was inserted.
type LoadReport struct {
	Seed uint64
	// Tables in insertion order.
	Tables   []TableLoad
	Rows     int
	Duration time.Duration
}

// TableLoad is the number of rows inserted into a table.
type TableLoad struct {
	Name string
	Rows int
}

// ErrTableNotEmpty is returned when a target table already contains rows.
var ErrTableNotEmpty = errors.New("target tables are not empty")

// NotEmptyError lists the target tables that already contain rows.
type NotEmptyError struct {
	Tables []TableLoad
}

func (e *NotEmptyError) Error() string {
	parts := make([]string, len(e.Tables))
	for i, t := range e.Tables {
		parts[i] = fmt.Sprintf("%s (%d rows)", t.Name, t.Rows)
	}

	return "target tables are not empty: " + strings.Join(parts, ", ") +
		"; charlatan assigns ids itself, so it only loads into empty tables"
}

// Is makes errors.Is(err, ErrTableNotEmpty) work.
func (e *NotEmptyError) Is(target error) bool { return target == ErrTableNotEmpty }

// Load generates the fixtures and inserts them into db, in one transaction.
// Target tables must be empty.
func Load(ctx context.Context, sources []fixture.Source, db Database, opts LoadOptions) (*LoadReport, error) {
	start := time.Now()
	if opts.BatchSize <= 0 {
		opts.BatchSize = DefaultBatchSize
	}

	set, err := fixture.Load(sources...)
	if err != nil {
		return nil, fmt.Errorf("load fixtures: %w", err)
	}
	sch, err := db.ReadSchema(ctx)
	if err != nil {
		return nil, fmt.Errorf("read database schema: %w", err)
	}
	if err := validate(set, sch); err != nil {
		return nil, err
	}
	p, err := plan.Build(set, plan.Options{
		Seed:       opts.Seed,
		PrimaryKey: func(table string) string { return sch.Table(table).PrimaryKey[0] },
	})
	if err != nil {
		return nil, fmt.Errorf("plan: %w", err)
	}
	if err := checkEmpty(ctx, db, p); err != nil {
		return nil, err
	}

	report := &LoadReport{Seed: opts.Seed}
	names := make([]string, len(p.Tables))
	for i, t := range p.Tables {
		names[i] = t.Name
	}
	err = db.Transaction(ctx, names, func(w BatchWriter) error {
		for _, t := range p.Tables {
			for _, b := range t.Blocks {
				if err := writeBlock(ctx, w, p, b, opts.BatchSize); err != nil {
					return err
				}
			}
			report.Tables = append(report.Tables, TableLoad{Name: t.Name, Rows: t.Count})
			report.Rows += t.Count
		}

		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("load: %w", err)
	}
	report.Duration = time.Since(start)

	return report, nil
}

// validate checks the fixtures against the database schema.
func validate(set *fixture.Set, sch *schema.Schema) error {
	var errs []error
	for _, ft := range set.Tables {
		st := sch.Table(ft.Name)
		if st == nil {
			errs = append(errs, &fixture.Error{Pos: ft.Pos, Msg: fmt.Sprintf("table %q does not exist in the database", ft.Name)})

			continue
		}
		if len(st.PrimaryKey) != 1 {
			errs = append(errs, &fixture.Error{
				Pos: ft.Pos,
				Msg: fmt.Sprintf("table %q must have a single-column primary key (found %d)", ft.Name, len(st.PrimaryKey)),
			})

			continue
		}
		for _, b := range ft.Blocks {
			for _, f := range b.Fields {
				if st.Column(f.Name) == nil {
					errs = append(errs, &fixture.Error{
						Pos: f.Value.Pos,
						Msg: fmt.Sprintf("table %q has no column %q", ft.Name, f.Name),
					})
				}
			}
		}
	}

	return errors.Join(errs...)
}

func checkEmpty(ctx context.Context, db TableAdmin, p *plan.Plan) error {
	var filled []TableLoad
	for _, t := range p.Tables {
		n, err := db.CountRows(ctx, t.Name)
		if err != nil {
			return fmt.Errorf("count rows of %s: %w", t.Name, err)
		}
		if n > 0 {
			filled = append(filled, TableLoad{Name: t.Name, Rows: int(n)})
		}
	}
	if len(filled) > 0 {
		return &NotEmptyError{Tables: filled}
	}

	return nil
}

func writeBlock(ctx context.Context, w BatchWriter, p *plan.Plan, b *plan.Block, size int) error {
	columns := append([]string{b.Table.PrimaryKey}, b.Columns...)
	batch := make([][]any, 0, min(size, b.Count))
	flush := func() error {
		if len(batch) == 0 {
			return nil
		}
		if err := w.WriteBatch(ctx, b.Table.Name, columns, batch); err != nil {
			return fmt.Errorf("insert into %s (block %s): %w", b.Table.Name, b.Name, err)
		}
		batch = batch[:0]

		return nil
	}

	for row, err := range gen.Rows(p, b) {
		if err != nil {
			return fmt.Errorf("generate %s.%s: %w", b.Table.Name, b.Name, err)
		}
		values := make([]any, 0, len(columns))
		values = append(values, row.ID)
		for _, v := range row.Values {
			nv, err := toSQL(v)
			if err != nil {
				return fmt.Errorf("%s.%s: %w", b.Table.Name, row.Name, err)
			}
			values = append(values, nv)
		}
		batch = append(batch, values)
		if len(batch) == size {
			if err := flush(); err != nil {
				return err
			}
		}
	}

	return flush()
}

// toSQL serializes nested values (JSON columns) and keeps scalars as they are.
func toSQL(v any) (any, error) {
	switch v.(type) {
	case map[string]any, []any:
		data, err := json.Marshal(v)
		if err != nil {
			return nil, fmt.Errorf("encode JSON: %w", err)
		}

		return string(data), nil
	default:
		return v, nil
	}
}
