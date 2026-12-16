package gen_test

import (
	"slices"
	"testing"
	"testing/fstest"

	"github.com/google/go-cmp/cmp"

	"github.com/guiyomh/charlatan/internal/fixture"
	"github.com/guiyomh/charlatan/internal/gen"
	"github.com/guiyomh/charlatan/internal/plan"
)

func build(t *testing.T, yaml string, opts plan.Options) *plan.Plan {
	t.Helper()
	set, err := fixture.Load(fixture.Source{
		FS:   fstest.MapFS{"f.yaml": &fstest.MapFile{Data: []byte(yaml)}},
		Root: ".",
	})
	if err != nil {
		t.Fatal(err)
	}
	p, err := plan.Build(set, opts)
	if err != nil {
		t.Fatal(err)
	}

	return p
}

// column returns the values of a column, for every row of the ticket table.
func column(t *testing.T, p *plan.Plan, col string) []any {
	t.Helper()
	var out []any
	for _, b := range p.Table("ticket").Blocks {
		c := slices.Index(b.Columns, col)
		for row, err := range gen.Rows(p, b) {
			if err != nil {
				t.Fatal(err)
			}
			out = append(out, row.Values[c])
		}
	}

	return out
}

const tickets = `
class (generator):
  weighted:
    economy: 70
    business: 30
    lounge: 0
event (generator):
  pick: [Hellfest, Francofolies]
gate (generator):
  cycle: [A, B, 3]
seat (generator):
  pick: ['{gate}-{number:1,9}']
ticket:
  ticket_{1..1000}:
    class: '{class}'
    event: '{event}'
    gate: '{gate}'
    seat: '{seat}'
    label: 'TCK {event}'
`

func TestCustomGenerators(t *testing.T) {
	t.Parallel()

	p := build(t, tickets, plan.Options{Seed: 7})

	counts := map[any]int{}
	for _, v := range column(t, p, "class") {
		counts[v]++
	}
	if counts["lounge"] != 0 || counts["economy"]+counts["business"] != 1000 {
		t.Errorf("class counts = %v", counts)
	}
	if counts["economy"] < 620 || counts["economy"] > 780 {
		t.Errorf("economy = %d, want about 700", counts["economy"])
	}

	for _, v := range column(t, p, "event") {
		if v != "Hellfest" && v != "Francofolies" {
			t.Fatalf("event = %v", v)
		}
	}

	gates := column(t, p, "gate")
	if diff := cmp.Diff([]any{"A", "B", int64(3), "A", "B"}, gates[:5]); diff != "" {
		t.Errorf("cycle keeps the order and the YAML types (-want +got):\n%s", diff)
	}

	seats := column(t, p, "seat")
	if s, ok := seats[1].(string); !ok || s[:2] != "B-" {
		t.Errorf("seat = %v, want a template calling the cycle of row 2", seats[1])
	}
}

func TestCustomGeneratorsAreDeterministic(t *testing.T) {
	t.Parallel()

	a := build(t, tickets, plan.Options{Seed: 7})
	b := build(t, tickets, plan.Options{Seed: 7})
	c := build(t, tickets, plan.Options{Seed: 8})
	if diff := cmp.Diff(column(t, a, "seat"), column(t, b, "seat")); diff != "" {
		t.Errorf("same seed, different data (-a +b):\n%s", diff)
	}
	if cmp.Equal(column(t, a, "event"), column(t, c, "event")) {
		t.Error("different seeds should give different data")
	}
}

// A cycle continues after the existing rows in append mode.
func TestCycleFollowsTheTablePosition(t *testing.T) {
	t.Parallel()

	p := build(t, tickets, plan.Options{Offsets: map[string]int64{"ticket": 4}})
	if got := column(t, p, "gate")[0]; got != "B" {
		t.Errorf("first gate = %v, want B (5th row of the table)", got)
	}
}

func TestReferencesInsideGenerators(t *testing.T) {
	t.Parallel()

	p := build(t, `
buyer (generator):
  pick: ['@customer_*']
ticket:
  ticket_{1..20}:
    customer_id: '{buyer}'
customer:
  customer_{1..3}:
    name: x
`, plan.Options{})
	if p.Tables[0].Name != "customer" {
		t.Errorf("a reference inside a generator must order the tables, got %s first", p.Tables[0].Name)
	}
	for _, v := range column(t, p, "customer_id") {
		if id, ok := v.(int64); !ok || id < 1 || id > 3 {
			t.Fatalf("customer_id = %v", v)
		}
	}
}
