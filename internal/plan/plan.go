// Package plan computes, before touching any database, the insertion order
// of tables, the number of rows of each block, their ids and how references
// resolve to those ids.
package plan

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/guiyomh/charlatan/internal/expr"
	"github.com/guiyomh/charlatan/internal/fixture"
	"github.com/guiyomh/charlatan/internal/seed"
)

// DefaultPrimaryKey is the primary key column assumed when none is given.
const DefaultPrimaryKey = "id"

// Options tune how a plan is built.
type Options struct {
	// Seed makes the whole generation reproducible.
	Seed uint64
	// PrimaryKey returns the primary key column of a table; DefaultPrimaryKey when nil or empty.
	PrimaryKey func(table string) string
	// Offsets are added to generated ids, per table (MAX(id) in append mode).
	Offsets map[string]int64
	// Now is the reference date of date generators; zero means expr.DefaultNow.
	Now time.Time
}

// Plan is the full, ordered description of what will be generated.
type Plan struct {
	Seed uint64
	// Now is the reference date of date generators ({date}, {year}…).
	Now time.Time
	// Tables in insertion order: every table comes after the tables it references.
	Tables []*Table

	byName  map[string]*Table
	randoms map[string]*candidates
}

// Table is a database table to fill.
type Table struct {
	Name       string
	PrimaryKey string
	// Offset is added to the row index to compute ids: id = Offset + index + 1.
	Offset int64
	// Count is the total number of rows of the table.
	Count  int
	Blocks []*Block
	Pos    fixture.Position

	deps []*Table
}

// ID returns the id of the row at index.
func (t *Table) ID(index int) int64 { return t.Offset + int64(index) + 1 }

// Block is a set of rows generated from the same fixture block.
type Block struct {
	Table  *Table
	Name   string
	Series fixture.Series
	// Columns and Exprs are aligned; the primary key is not part of them.
	Columns []string
	Exprs   []*expr.Node
	// Start is the table-level index of the first row of the block.
	Start int
	Count int
	// Parent is the parent table of a per-parent block.
	Parent *Table
	Pos    fixture.Position

	// cumulative[i] is the number of rows generated for parents 0..i.
	cumulative []int
}

// RowName returns the name of the i-th row of the block (0-based, block-level).
func (b *Block) RowName(i int) string { return b.Series.RowName(i) }

// ParentIndex returns the index, in the parent table, of the parent of the
// i-th row of a per-parent block.
func (b *Block) ParentIndex(i int) int {
	return sort.Search(len(b.cumulative), func(p int) bool { return b.cumulative[p] > i })
}

// candidates are the rows a random reference can point to.
type candidates struct {
	table *Table
	spans []span
	total int
}

type span struct{ start, count int }

// Build compiles every field and computes the plan.
func Build(set *fixture.Set, opts Options) (*Plan, error) {
	now := opts.Now
	if now.IsZero() {
		now = expr.DefaultNow
	}
	p := &Plan{Seed: opts.Seed, Now: now.UTC(), byName: map[string]*Table{}, randoms: map[string]*candidates{}}
	reg, err := expr.NewRegistry(set.Generators)
	if err != nil {
		return nil, err
	}

	for _, ft := range set.Tables {
		t := &Table{Name: ft.Name, PrimaryKey: primaryKey(opts, ft.Name), Offset: opts.Offsets[ft.Name], Pos: ft.Pos}
		for _, fb := range ft.Blocks {
			b, err := compileBlock(t, fb, reg)
			if err != nil {
				return nil, err
			}
			t.Blocks = append(t.Blocks, b)
		}
		p.Tables = append(p.Tables, t)
		p.byName[t.Name] = t
	}

	if err := p.linkDependencies(); err != nil {
		return nil, err
	}
	if err := p.sort(); err != nil {
		return nil, err
	}
	p.count()
	p.spanRandoms()

	return p, nil
}

func primaryKey(opts Options, table string) string {
	if opts.PrimaryKey != nil {
		if pk := opts.PrimaryKey(table); pk != "" {
			return pk
		}
	}

	return DefaultPrimaryKey
}

func compileBlock(t *Table, fb *fixture.Block, reg *expr.Registry) (*Block, error) {
	b := &Block{Table: t, Name: fb.Name, Series: fb.Series, Pos: fb.Pos}
	for _, f := range fb.Fields {
		if f.Name == t.PrimaryKey {
			return nil, &fixture.Error{
				Pos: f.Value.Pos,
				Msg: fmt.Sprintf("table %q: column %q is the primary key, its values are assigned by charlatan", t.Name, f.Name),
			}
		}
		n, err := reg.Compile(f.Value)
		if err != nil {
			return nil, err
		}
		b.Columns = append(b.Columns, f.Name)
		b.Exprs = append(b.Exprs, n)
	}

	return b, nil
}

// Table returns the table with this name, or nil.
func (p *Plan) Table(name string) *Table { return p.byName[name] }

// linkDependencies finds, for every table, the tables its references point to.
func (p *Plan) linkDependencies() error {
	for _, t := range p.Tables {
		for _, b := range t.Blocks {
			if b.Series.Kind == fixture.PerParent {
				parent := p.byName[b.Series.Parent]
				if parent == nil {
					return &fixture.Error{Pos: b.Pos, Msg: fmt.Sprintf("block %q: unknown parent table %q", b.Name, b.Series.Parent)}
				}
				if parent == t {
					return &fixture.Error{Pos: b.Pos, Msg: fmt.Sprintf("block %q: a table cannot be its own parent", b.Name)}
				}
				b.Parent = parent
				t.addDep(parent)
			}
			for _, e := range b.Exprs {
				if err := p.linkExpr(t, b, e); err != nil {
					return err
				}
			}
		}
	}

	return nil
}

func (p *Plan) linkExpr(t *Table, b *Block, root *expr.Node) error {
	var err error
	root.Walk(func(n *expr.Node) {
		if err != nil {
			return
		}
		var target *Table
		switch n.Kind {
		case expr.ParentRef:
			if b.Parent == nil {
				err = &fixture.Error{Pos: n.Pos, Msg: "@parent is only available in a per-parent block ({min..max per table})"}

				return
			}
		case expr.RandomRef:
			target, err = p.tableByPrefix(n.Prefix, n.Pos)
			if err == nil {
				p.randoms[n.Prefix] = &candidates{table: target}
			}
		case expr.Ref:
			prefix, complete := n.StaticPrefix()
			if complete {
				target, _, err = p.lookupStatic(prefix, n.Pos)
			} else {
				target, err = p.tableByPrefix(prefix, n.Pos)
			}
		default:
		}
		if target != nil {
			t.addDep(target)
		}
	})

	return err
}

func (t *Table) addDep(dep *Table) {
	if dep != t && !slices.Contains(t.deps, dep) {
		t.deps = append(t.deps, dep)
	}
}

// lookupStatic finds the table owning the row with this exact name.
func (p *Plan) lookupStatic(name string, pos fixture.Position) (*Table, *Block, error) {
	var found []*Block
	for _, t := range p.Tables {
		for _, b := range t.Blocks {
			if i, ok := b.Series.Match(name); ok && (b.Series.Kind == fixture.PerParent || i < b.Series.StaticCount()) {
				found = append(found, b)
			}
		}
	}
	switch len(found) {
	case 0:
		return nil, nil, &fixture.Error{Pos: pos, Msg: fmt.Sprintf("reference @%s: no row with this name", name)}
	case 1:
		return found[0].Table, found[0], nil
	default:
		return nil, nil, &fixture.Error{Pos: pos, Msg: fmt.Sprintf("reference @%s is ambiguous: %s", name, blockList(found))}
	}
}

// tableByPrefix finds the single table whose row names can start with prefix.
func (p *Plan) tableByPrefix(prefix string, pos fixture.Position) (*Table, error) {
	var tables []*Table
	for _, t := range p.Tables {
		for _, b := range t.Blocks {
			if blockMatchesPrefix(b, prefix) && !slices.Contains(tables, t) {
				tables = append(tables, t)
			}
		}
	}
	switch len(tables) {
	case 0:
		return nil, &fixture.Error{Pos: pos, Msg: fmt.Sprintf("reference @%s…: no row name starts with %q", prefix, prefix)}
	case 1:
		return tables[0], nil
	default:
		names := make([]string, len(tables))
		for i, t := range tables {
			names[i] = t.Name
		}

		return nil, &fixture.Error{
			Pos: pos,
			Msg: fmt.Sprintf("reference @%s…: rows starting with %q exist in several tables (%s)", prefix, prefix, strings.Join(names, ", ")),
		}
	}
}

// blockMatchesPrefix reports whether all rows of b start with prefix.
func blockMatchesPrefix(b *Block, prefix string) bool {
	return strings.HasPrefix(b.Series.Prefix, prefix)
}

func blockList(blocks []*Block) string {
	names := make([]string, len(blocks))
	for i, b := range blocks {
		names[i] = b.Table.Name + "." + b.Name
	}

	return strings.Join(names, ", ")
}

// sort orders tables so that each one comes after its dependencies (Kahn's
// algorithm, stable on declaration order).
func (p *Plan) sort() error {
	placed := make(map[*Table]bool, len(p.Tables))
	sorted := make([]*Table, 0, len(p.Tables))

	for len(sorted) < len(p.Tables) {
		progress := false
		for _, t := range p.Tables {
			if placed[t] || !allPlaced(t.deps, placed) {
				continue
			}
			placed[t] = true
			sorted = append(sorted, t)
			progress = true
		}
		if !progress {
			return p.cycleError(placed)
		}
	}
	p.Tables = sorted

	return nil
}

func allPlaced(deps []*Table, placed map[*Table]bool) bool {
	for _, d := range deps {
		if !placed[d] {
			return false
		}
	}

	return true
}

// CycleError reports tables that reference each other in a loop.
type CycleError struct {
	Path []string
}

func (e *CycleError) Error() string {
	return "tables reference each other in a cycle: " + strings.Join(e.Path, " → ")
}

func (p *Plan) cycleError(placed map[*Table]bool) error {
	// Follow unplaced dependencies from an unplaced table until a table repeats.
	var start *Table
	for _, t := range p.Tables {
		if !placed[t] {
			start = t

			break
		}
	}
	var path []*Table
	for t := start; ; {
		if i := slices.Index(path, t); i >= 0 {
			names := make([]string, 0, len(path)-i+1)
			for _, c := range path[i:] {
				names = append(names, c.Name)
			}

			return &CycleError{Path: append(names, t.Name)}
		}
		path = append(path, t)
		for _, d := range t.deps {
			if !placed[d] {
				t = d

				break
			}
		}
	}
}

// count computes row counts, in insertion order so that parents are counted first.
func (p *Plan) count() {
	for _, t := range p.Tables {
		start := 0
		for _, b := range t.Blocks {
			b.Start = start
			if b.Series.Kind == fixture.PerParent {
				b.drawChildren(p.Seed)
				if len(b.cumulative) > 0 {
					b.Count = b.cumulative[len(b.cumulative)-1]
				}
			} else {
				b.Count = b.Series.StaticCount()
			}
			start += b.Count
		}
		t.Count = start
	}
}

func (b *Block) drawChildren(s uint64) {
	b.cumulative = make([]int, b.Parent.Count)
	span := b.Series.Max - b.Series.Min + 1
	total := 0
	for i := range b.cumulative {
		r := seed.Rand(s, b.Table.Name, "children:"+b.Name, i)
		total += b.Series.Min + r.IntN(span)
		b.cumulative[i] = total
	}
}

// spanRandoms computes, once counts are known, which rows each random reference can pick.
func (p *Plan) spanRandoms() {
	for prefix, c := range p.randoms {
		for _, b := range c.table.Blocks {
			if blockMatchesPrefix(b, prefix) && b.Count > 0 {
				c.spans = append(c.spans, span{start: b.Start, count: b.Count})
				c.total += b.Count
			}
		}
	}
}
