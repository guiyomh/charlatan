// Package expr compiles fixture values into expression trees, once, and
// evaluates them for each generated row.
package expr

import (
	"fmt"
	"math/rand/v2"
	"strings"
	"time"

	"github.com/brianvoe/gofakeit/v7"

	"github.com/guiyomh/charlatan/internal/fixture"
)

// Kind is the type of a Node.
type Kind int

// Node kinds.
const (
	Literal   Kind = iota // a fixed value: "dark", 42, true
	Faker                 // a generator call: {firstname}, {price:1,500}
	Concat                // a string mixing text and placeholders: "{firstname} {lastname}"
	Current               // {current}
	Ref                   // @customer_12, @seller_{current}
	RandomRef             // @customer_*
	ParentRef             // @parent
	Object                // a nested map (JSON object)
	List                  // a nested list (JSON array)
	Repeat                // '{1..3}x': item (JSON array of random size)
	Custom                // a custom generator call: {ticket_class}
)

// Node is a compiled expression.
type Node struct {
	Kind Kind
	Pos  fixture.Position

	// Value of a Literal.
	Value any

	// Name, Func and Params of a Faker call.
	Name   string
	Func   *gofakeit.Info
	Params *gofakeit.MapParams
	// clock replaces Func for generators that gofakeit bases on the clock.
	clock clockFunc

	// Parts of a Concat, or of the target name of a Ref.
	Parts []*Node

	// Prefix of a RandomRef.
	Prefix string

	// Keys and Items of an Object (Keys[i] → Items[i]), or Items of a List.
	Keys  []string
	Items []*Node

	// Min, Max and Item of a Repeat.
	Min, Max int
	Item     *Node

	// Gen is the generator of a Custom call (Name holds its name).
	Gen *Generator
}

// Resolver turns references into ids for the row being generated.
type Resolver interface {
	// Lookup returns the id of the row with this name.
	Lookup(name string) (int64, error)
	// Random returns the id of a row whose name starts with prefix, drawn with r.
	Random(prefix string, r *rand.Rand) (int64, error)
	// Parent returns the id of the parent row of a per-parent block.
	Parent() (int64, error)
}

// Context carries what an evaluation needs for one cell.
type Context struct {
	Rand    *rand.Rand
	Faker   *gofakeit.Faker
	Current any
	Refs    Resolver
	// Now is the reference date of date generators ({date}, {year}…);
	// the zero value means DefaultNow.
	Now time.Time
	// Row is the position of the row in its table (0-based, offset of
	// --append included); cycle generators follow it.
	Row int
}

// Eval computes the value of n. Scalars keep their type (string, int64,
// float64, bool, time.Time, nil); objects are map[string]any and lists []any.
func (n *Node) Eval(ctx *Context) (any, error) {
	switch n.Kind {
	case Literal:
		return n.Value, nil
	case Faker:
		generate := n.Func.Generate
		if n.clock != nil {
			now := ctx.Now
			if now.IsZero() {
				now = DefaultNow
			}
			generate = func(f *gofakeit.Faker, m *gofakeit.MapParams, info *gofakeit.Info) (any, error) {
				return n.clock(f, m, info, now)
			}
		}
		v, err := generate(ctx.Faker, n.Params, n.Func)
		if err != nil {
			return nil, n.errorf("{%s}: %v", n.Name, err)
		}

		return v, nil
	case Current:
		if ctx.Current == nil {
			return nil, n.errorf("{current} is only available in a series ({1..N}, {a,b}, {N..M per table})")
		}

		return ctx.Current, nil
	case Concat:
		return n.concat(ctx)
	case Ref:
		name, err := n.concat(ctx)
		if err != nil {
			return nil, err
		}

		return n.resolve(func() (int64, error) { return ctx.Refs.Lookup(name) })
	case RandomRef:
		return n.resolve(func() (int64, error) { return ctx.Refs.Random(n.Prefix, ctx.Rand) })
	case ParentRef:
		return n.resolve(ctx.Refs.Parent)
	case Object:
		obj := make(map[string]any, len(n.Keys))
		for i, k := range n.Keys {
			v, err := n.Items[i].Eval(ctx)
			if err != nil {
				return nil, err
			}
			obj[k] = v
		}

		return obj, nil
	case List:
		return evalItems(ctx, n.Items)
	case Repeat:
		count := n.Min + ctx.Rand.IntN(n.Max-n.Min+1)
		list := make([]any, count)
		for i := range count {
			v, err := n.Item.Eval(ctx)
			if err != nil {
				return nil, err
			}
			list[i] = v
		}

		return list, nil
	case Custom:
		return n.Gen.choose(ctx).Eval(ctx)
	default:
		return nil, n.errorf("unknown expression kind %d", n.Kind)
	}
}

func evalItems(ctx *Context, items []*Node) ([]any, error) {
	list := make([]any, len(items))
	for i, item := range items {
		v, err := item.Eval(ctx)
		if err != nil {
			return nil, err
		}
		list[i] = v
	}

	return list, nil
}

func (n *Node) concat(ctx *Context) (string, error) {
	var b strings.Builder
	for _, p := range n.Parts {
		v, err := p.Eval(ctx)
		if err != nil {
			return "", err
		}
		b.WriteString(Format(v))
	}

	return b.String(), nil
}

func (n *Node) resolve(f func() (int64, error)) (any, error) {
	id, err := f()
	if err != nil {
		return nil, &fixture.Error{Pos: n.Pos, Msg: err.Error()}
	}

	return id, nil
}

func (n *Node) errorf(format string, args ...any) error {
	return &fixture.Error{Pos: n.Pos, Msg: fmt.Sprintf(format, args...)}
}

// Format renders a scalar value as text, as it appears inside a string.
func Format(v any) string {
	switch v := v.(type) {
	case nil:
		return ""
	case string:
		return v
	case time.Time:
		return v.Format(time.RFC3339)
	default:
		return fmt.Sprint(v)
	}
}

// Walk calls f for n and every node below it, including the values of the
// custom generators it calls.
func (n *Node) Walk(f func(*Node)) {
	n.walk(f, true)
}

// walk visits the tree; deep also enters custom generators, which is only
// safe once the registry has rejected cycles.
func (n *Node) walk(f func(*Node), deep bool) {
	f(n)
	for _, p := range n.Parts {
		p.walk(f, deep)
	}
	for _, it := range n.Items {
		it.walk(f, deep)
	}
	if n.Item != nil {
		n.Item.walk(f, deep)
	}
	if deep && n.Gen != nil {
		for _, it := range n.Gen.Items {
			it.walk(f, deep)
		}
	}
}

// StaticPrefix is the literal beginning of a Ref target, up to its first placeholder.
// It reports whether the whole target is literal.
func (n *Node) StaticPrefix() (prefix string, complete bool) {
	var b strings.Builder
	for _, p := range n.Parts {
		if p.Kind != Literal {
			return b.String(), false
		}
		b.WriteString(Format(p.Value))
	}

	return b.String(), true
}
