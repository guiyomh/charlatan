package plan_test

import (
	"errors"
	"math/rand/v2"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/google/go-cmp/cmp"

	"github.com/guiyomh/charlatan/internal/fixture"
	"github.com/guiyomh/charlatan/internal/plan"
)

func build(t *testing.T, yaml string, opts plan.Options) (*plan.Plan, error) {
	t.Helper()
	set, err := fixture.Load(fixture.Source{
		FS:   fstest.MapFS{"f.yaml": &fstest.MapFile{Data: []byte(yaml)}},
		Root: ".",
	})
	if err != nil {
		t.Fatal(err)
	}

	return plan.Build(set, opts)
}

func tableNames(p *plan.Plan) []string {
	var names []string
	for _, t := range p.Tables {
		names = append(names, t.Name)
	}

	return names
}

func TestInsertionOrder(t *testing.T) {
	t.Parallel()

	p, err := build(t, `
order:
  order_{1..3}:
    customer_id: '@customer_*'
    seller_id: '@seller_{current}'
customer:
  customer_{1..3}:
    referrer: '@admin'
  admin:
seller:
  seller_{1..3}:
    owner: '@admin'
`, plan.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff([]string{"customer", "seller", "order"}, tableNames(p)); diff != "" {
		t.Errorf("order (-want +got):\n%s", diff)
	}
}

func TestCycle(t *testing.T) {
	t.Parallel()

	_, err := build(t, `
a:
  a_1:
    b: '@b_1'
b:
  b_1:
    c: '@c_1'
c:
  c_1:
    a: '@a_1'
`, plan.Options{})
	var cycle *plan.CycleError
	if !errors.As(err, &cycle) {
		t.Fatalf("error = %v, want a CycleError", err)
	}
	if diff := cmp.Diff([]string{"a", "b", "c", "a"}, cycle.Path); diff != "" {
		t.Errorf("path (-want +got):\n%s", diff)
	}
}

func TestIDsAndLookup(t *testing.T) {
	t.Parallel()

	p, err := build(t, `
user:
  admin:
  user_{1..10}:
post:
  post_1:
    author: '@user_*'
`, plan.Options{Offsets: map[string]int64{"user": 100}})
	if err != nil {
		t.Fatal(err)
	}
	user := p.Table("user")
	if user.Count != 11 {
		t.Fatalf("count = %d, want 11", user.Count)
	}
	for name, want := range map[string]int64{"admin": 101, "user_1": 102, "user_10": 111} {
		got, err := p.Lookup(name)
		if err != nil || got != want {
			t.Errorf("Lookup(%s) = %d, %v; want %d", name, got, err, want)
		}
	}
	if _, err := p.Lookup("user_11"); err == nil {
		t.Error("Lookup(user_11) should fail")
	}

	r := rand.New(rand.NewPCG(1, 1))
	for range 1000 {
		id, err := p.Random("user_", r)
		if err != nil || id < 102 || id > 111 {
			t.Fatalf("Random(user_) = %d, %v; want 102..111", id, err)
		}
	}
}

func TestPerParentCounts(t *testing.T) {
	t.Parallel()

	const doc = `
customer:
  customer_{1..500}:
order:
  order_{1..4 per customer}:
    customer_id: '@parent'
`
	p, err := build(t, doc, plan.Options{Seed: 1})
	if err != nil {
		t.Fatal(err)
	}
	b := p.Table("order").Blocks[0]
	if b.Count < 500 || b.Count > 2000 {
		t.Fatalf("count = %d, want 500..2000", b.Count)
	}

	perParent := map[int]int{}
	prev := 0
	for i := range b.Count {
		parent := b.ParentIndex(i)
		if parent < prev {
			t.Fatalf("parents are not in order at child %d", i)
		}
		prev = parent
		perParent[parent]++
	}
	if len(perParent) != 500 {
		t.Errorf("%d parents have children, want 500", len(perParent))
	}
	for parent, n := range perParent {
		if n < 1 || n > 4 {
			t.Errorf("parent %d has %d children, want 1..4", parent, n)
		}
	}

	again, err := build(t, doc, plan.Options{Seed: 1})
	if err != nil {
		t.Fatal(err)
	}
	if again.Table("order").Count != b.Count {
		t.Error("the same seed must give the same counts")
	}
}

func TestBuildErrors(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct{ yaml, want string }{
		"primary key set":   {"user:\n  u_1:\n    id: 3\n", "its values are assigned by charlatan"},
		"unknown reference": {"user:\n  u_1:\n    g: '@nope'\n", "@nope: no row with this name"},
		"ambiguous prefix":  {"a:\n  x_1:\nb:\n  x_2:\nc:\n  c_1:\n    r: '@x_*'\n", "exist in several tables (a, b)"},
		"parent outside":    {"user:\n  u_1:\n    p: '@parent'\n", "only available in a per-parent block"},
		"unknown parent":    {"user:\n  u_{1..2 per nope}:\n", `unknown parent table "nope"`},
		"generator cycle":   {"g (generator):\n  pick: ['{g}']\nuser:\n  u_1:\n", "generator cycle: g → g"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, err := build(t, tc.yaml, plan.Options{})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want %q", err, tc.want)
			}
		})
	}
}
