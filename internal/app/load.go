package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/guiyomh/charlatan/internal/fixture"
	"github.com/guiyomh/charlatan/internal/gen"
	"github.com/guiyomh/charlatan/internal/plan"
	"github.com/guiyomh/charlatan/internal/schema"
)

// DefaultBatchSize is the number of rows sent per insert when none is given.
const DefaultBatchSize = 1000

// Mode says how a load treats rows already in the target tables.
type Mode int

const (
	// ModeEmpty refuses to load into tables that contain rows.
	ModeEmpty Mode = iota
	// ModeAppend numbers new rows after the largest id of each table.
	ModeAppend
	// ModeTruncate empties the target tables first, once Confirm approves it.
	ModeTruncate
)

// LoadOptions tune a load.
type LoadOptions struct {
	Seed      uint64
	BatchSize int
	Mode      Mode
	// Now is the reference date of date generators; zero means the default.
	Now time.Time
	// Confirm approves emptying tables in ModeTruncate; without it, a
	// truncate fails with ErrConfirmationRequired.
	Confirm Confirmer
}

// LoadReport describes what was inserted.
type LoadReport struct {
	Seed uint64
	// Tables in insertion order.
	Tables   []TableLoad
	Rows     int
	Duration time.Duration
	// Truncated lists the tables emptied before the load, with the rows they held.
	Truncated []TableLoad
}

// TableLoad is a number of rows in a table.
type TableLoad struct {
	Name string
	Rows int
	// FirstID is the id of the first inserted row (after MAX(id) in ModeAppend).
	FirstID int64
}

// ErrTableNotEmpty is returned when a target table already contains rows.
var ErrTableNotEmpty = errors.New("target tables are not empty")

// ErrConfirmationRequired is returned by a truncate that nobody approved.
var ErrConfirmationRequired = errors.New("emptying tables needs a confirmation")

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
		"; charlatan assigns ids itself: use --append to add rows after the existing ones," +
		" or --truncate to empty the tables first"
}

// Is makes errors.Is(err, ErrTableNotEmpty) work.
func (e *NotEmptyError) Is(target error) bool { return target == ErrTableNotEmpty }

// Load generates the fixtures and inserts them into db, in one transaction.
// opts.Mode says what happens to rows already in the target tables.
func Load(ctx context.Context, sources []fixture.Source, db Database, opts LoadOptions) (*LoadReport, error) {
	start := time.Now()
	if opts.BatchSize <= 0 {
		opts.BatchSize = DefaultBatchSize
	}

	set, err := fixture.Load(sources...)
	if err != nil {
		return nil, err // fixture errors carry their file, line and column
	}
	sch, err := db.ReadSchema(ctx)
	if err != nil {
		return nil, fmt.Errorf("read database schema: %w", err)
	}
	if err := validate(set, sch); err != nil {
		return nil, err
	}
	primaryKey := func(table string) string { return sch.Table(table).PrimaryKey[0] }
	tables := make([]string, len(set.Tables))
	for i, t := range set.Tables {
		tables[i] = t.Name
	}

	var offsets map[string]int64
	if opts.Mode == ModeAppend {
		if offsets, err = maxIDs(ctx, db, tables, primaryKey); err != nil {
			return nil, err
		}
	}
	p, err := plan.Build(set, plan.Options{Seed: opts.Seed, PrimaryKey: primaryKey, Offsets: offsets, Now: opts.Now})
	if err != nil {
		return nil, err // plan errors carry their position or cycle path
	}
	names := make([]string, len(p.Tables))
	for i, t := range p.Tables {
		names[i] = t.Name
	}

	report := &LoadReport{Seed: opts.Seed}
	switch opts.Mode {
	case ModeEmpty:
		filled, err := countFilled(ctx, db, names)
		if err != nil {
			return nil, err
		}
		if len(filled) > 0 {
			return nil, &NotEmptyError{Tables: filled}
		}
	case ModeTruncate:
		if report.Truncated, err = confirmTruncate(ctx, db, names, opts.Confirm); err != nil {
			return nil, err
		}
	case ModeAppend:
	}

	err = db.Transaction(ctx, names, func(w BatchWriter) error {
		if opts.Mode == ModeTruncate {
			// Dependents first, so foreign keys hold at every step.
			reversed := slices.Clone(names)
			slices.Reverse(reversed)
			if err := w.Truncate(ctx, reversed); err != nil {
				return fmt.Errorf("empty tables: %w", err)
			}
		}
		for _, t := range p.Tables {
			for _, b := range t.Blocks {
				if err := writeBlock(ctx, w, p, b, opts.BatchSize); err != nil {
					return err
				}
			}
			report.Tables = append(report.Tables, TableLoad{Name: t.Name, Rows: t.Count, FirstID: t.ID(0)})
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

// countFilled returns the tables that contain rows, with their row counts.
func countFilled(ctx context.Context, db TableAdmin, tables []string) ([]TableLoad, error) {
	var filled []TableLoad
	for _, t := range tables {
		n, err := db.CountRows(ctx, t)
		if err != nil {
			return nil, fmt.Errorf("count rows of %s: %w", t, err)
		}
		if n > 0 {
			filled = append(filled, TableLoad{Name: t, Rows: int(n)})
		}
	}

	return filled, nil
}

// confirmTruncate asks to empty the target tables that contain rows; there
// is nothing to confirm when they are all empty.
func confirmTruncate(ctx context.Context, db TableAdmin, tables []string, confirm Confirmer) ([]TableLoad, error) {
	filled, err := countFilled(ctx, db, tables)
	if err != nil || len(filled) == 0 {
		return nil, err
	}
	if confirm == nil {
		return nil, ErrConfirmationRequired
	}
	if err := confirm.ConfirmTruncate(ctx, filled); err != nil {
		return nil, fmt.Errorf("truncate: %w", err)
	}

	return filled, nil
}

// maxIDs returns the largest id of each table, for ModeAppend.
func maxIDs(ctx context.Context, db TableAdmin, tables []string, primaryKey func(string) string) (map[string]int64, error) {
	offsets := make(map[string]int64, len(tables))
	for _, t := range tables {
		n, err := db.MaxID(ctx, t, primaryKey(t))
		if err != nil {
			return nil, fmt.Errorf("read the largest id of %s: %w", t, err)
		}
		offsets[t] = n
	}

	return offsets, nil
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
