package plan

import (
	"errors"
	"fmt"
	"math/rand/v2"

	"github.com/guiyomh/charlatan/internal/fixture"
)

// Lookup returns the id of the row with this exact name.
func (p *Plan) Lookup(name string) (int64, error) {
	var (
		id    int64
		found int
	)
	for _, t := range p.Tables {
		for _, b := range t.Blocks {
			i, ok := b.Series.Match(name)
			if !ok || i >= b.Count {
				continue
			}
			id = t.ID(b.Start + i)
			found++
		}
	}
	switch found {
	case 0:
		return 0, fmt.Errorf("reference @%s: no row with this name", name)
	case 1:
		return id, nil
	default:
		return 0, fmt.Errorf("reference @%s is ambiguous", name)
	}
}

// Random returns the id of a row whose name starts with prefix, drawn with r.
func (p *Plan) Random(prefix string, r *rand.Rand) (int64, error) {
	c := p.randoms[prefix]
	if c == nil || c.total == 0 {
		return 0, fmt.Errorf("reference @%s*: no row to pick from", prefix)
	}
	n := r.IntN(c.total)
	for _, s := range c.spans {
		if n < s.count {
			return c.table.ID(s.start + n), nil
		}
		n -= s.count
	}

	return 0, fmt.Errorf("reference @%s*: internal error, index out of range", prefix)
}

// RowResolver resolves references for one row of a block.
type RowResolver struct {
	Plan  *Plan
	Block *Block
	// Index is the block-level index of the row.
	Index int
}

// Lookup implements expr.Resolver.
func (r *RowResolver) Lookup(name string) (int64, error) { return r.Plan.Lookup(name) }

// Random implements expr.Resolver.
func (r *RowResolver) Random(prefix string, rnd *rand.Rand) (int64, error) {
	return r.Plan.Random(prefix, rnd)
}

// Parent implements expr.Resolver.
func (r *RowResolver) Parent() (int64, error) {
	b := r.Block
	if b.Series.Kind != fixture.PerParent {
		return 0, errors.New("@parent is only available in a per-parent block")
	}

	return b.Parent.ID(b.ParentIndex(r.Index)), nil
}
