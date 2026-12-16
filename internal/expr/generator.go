package expr

import (
	"fmt"
	"sort"
	"strings"

	"github.com/brianvoe/gofakeit/v7"

	"github.com/guiyomh/charlatan/internal/fixture"
)

// Generator is a compiled custom generator.
type Generator struct {
	Name     string
	Strategy fixture.Strategy
	// Items are the compiled values.
	Items []*Node
	Pos   fixture.Position

	// cumulative[i] is the sum of the weights of items 0..i (weighted only).
	cumulative []int
}

// choose returns the value to evaluate for this cell.
func (g *Generator) choose(ctx *Context) *Node {
	switch g.Strategy {
	case fixture.Cycle:
		return g.Items[ctx.Row%len(g.Items)]
	case fixture.Weighted:
		r := ctx.Rand.IntN(g.cumulative[len(g.cumulative)-1])
		// The first item whose cumulative weight is above r: items of weight 0 are never chosen.
		return g.Items[sort.SearchInts(g.cumulative, r+1)]
	default:
		return g.Items[ctx.Rand.IntN(len(g.Items))]
	}
}

// Registry holds the custom generators of a fixture set. A nil Registry
// knows no custom generator.
type Registry struct {
	byName map[string]*Generator
	order  []*Generator
}

// NewRegistry compiles custom generators. Their values may call gofakeit
// generators and other custom generators, but not in a cycle.
func NewRegistry(defs []*fixture.Generator) (*Registry, error) {
	r := &Registry{byName: make(map[string]*Generator, len(defs))}
	for _, d := range defs {
		if gofakeit.GetFuncLookup(d.Name) != nil {
			return nil, &fixture.Error{Pos: d.Pos, Msg: fmt.Sprintf("generator %q: a gofakeit generator already has this name", d.Name)}
		}
		g := &Generator{Name: d.Name, Strategy: d.Strategy, Pos: d.Pos}
		r.byName[d.Name] = g
		r.order = append(r.order, g)
	}

	// Compile once every name is known, so generators can call each other
	// whatever their order.
	for i, d := range defs {
		g := r.order[i]
		total := 0
		for j, v := range d.Values {
			n, err := compile(v, r)
			if err != nil {
				return nil, err
			}
			g.Items = append(g.Items, n)
			if d.Strategy == fixture.Weighted {
				total += d.Weights[j]
				g.cumulative = append(g.cumulative, total)
			}
		}
	}

	if err := r.checkCycles(); err != nil {
		return nil, err
	}

	return r, nil
}

// Compile turns a fixture value into an expression tree, like the package
// Compile, with the custom generators of r.
func (r *Registry) Compile(v *fixture.Value) (*Node, error) {
	return compile(v, r)
}

func (r *Registry) lookup(name string) *Generator {
	if r == nil {
		return nil
	}

	return r.byName[name]
}

// checkCycles rejects generators that call themselves, directly or not.
func (r *Registry) checkCycles() error {
	const (
		unvisited = iota
		visiting
		done
	)
	state := make(map[*Generator]int, len(r.order))
	var visit func(g *Generator, path []string) error
	visit = func(g *Generator, path []string) error {
		path = append(path, g.Name)
		switch state[g] {
		case done:
			return nil
		case visiting:
			start := 0
			for path[start] != g.Name {
				start++
			}

			return &fixture.Error{Pos: g.Pos, Msg: "generator cycle: " + strings.Join(path[start:], " → ")}
		}
		state[g] = visiting
		var err error
		for _, it := range g.Items {
			it.walk(func(n *Node) {
				if err == nil && n.Kind == Custom {
					err = visit(n.Gen, path)
				}
			}, false)
		}
		state[g] = done

		return err
	}
	for _, g := range r.order {
		if err := visit(g, nil); err != nil {
			return err
		}
	}

	return nil
}
