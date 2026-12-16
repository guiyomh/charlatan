// Package gen generates the rows of a plan, deterministically.
//
// Every cell gets its own random generator, derived from the plan seed and
// the (table, column, row) identity, so rows can be generated in any order,
// in parallel or not, and always come out the same.
package gen

import (
	"iter"
	"math/rand/v2"

	"github.com/brianvoe/gofakeit/v7"

	"github.com/guiyomh/charlatan/internal/expr"
	"github.com/guiyomh/charlatan/internal/plan"
	"github.com/guiyomh/charlatan/internal/seed"
)

// Row is a generated row of a block.
type Row struct {
	// Name is the fixture name of the row, e.g. "customer_12".
	Name string
	ID   int64
	// Values are aligned with the block's Columns.
	Values []any
}

// Rows yields the rows of a block, in order. It stops at the first error.
func Rows(p *plan.Plan, b *plan.Block) iter.Seq2[Row, error] {
	return func(yield func(Row, error) bool) {
		for i := range b.Count {
			row, err := Generate(p, b, i)
			if !yield(row, err) || err != nil {
				return
			}
		}
	}
}

// Generate computes the i-th row (block-level index) of a block.
func Generate(p *plan.Plan, b *plan.Block, i int) (Row, error) {
	index := b.Start + i
	row := Row{
		Name:   b.RowName(i),
		ID:     b.Table.ID(index),
		Values: make([]any, len(b.Exprs)),
	}
	refs := &plan.RowResolver{Plan: p, Block: b, Index: i}
	current := b.Series.Current(i)

	for c, e := range b.Exprs {
		// Seeded by the row's position in the table, not in this load: in
		// append mode, new rows get new values (no duplicate emails).
		src := seed.Source(p.Seed, b.Table.Name, b.Columns[c], int(row.ID-1))
		v, err := e.Eval(&expr.Context{
			Rand:    rand.New(src), // shares the stream with the faker
			Faker:   gofakeit.NewFaker(src, false),
			Current: current,
			Refs:    refs,
			Now:     p.Now,
			Row:     int(row.ID - 1),
		})
		if err != nil {
			return Row{}, err
		}
		row.Values[c] = v
	}

	return row, nil
}
