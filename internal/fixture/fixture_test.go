package fixture_test

import (
	"strings"
	"testing"
	"testing/fstest"

	"github.com/google/go-cmp/cmp"

	"github.com/guiyomh/charlatan/internal/fixture"
)

func load(t *testing.T, files map[string]string) (*fixture.Set, error) {
	t.Helper()
	fsys := fstest.MapFS{}
	for name, content := range files {
		fsys[name] = &fstest.MapFile{Data: []byte(content)}
	}

	return fixture.Load(fixture.Source{FS: fsys, Root: ".", Display: "fixtures"})
}

func TestLoadMergesFilesAndAppliesTemplates(t *testing.T) {
	t.Parallel()

	set, err := load(t, map[string]string{
		"a.yaml": `
user:
  user_tpl (template):
    first_name: '{firstname}'
    role: reader
  admin:
    role: admin
`,
		"sub/b.yml": `
user:
  user_{1..3} (extends user_tpl):
    role: writer
    email: '{email}'
group:
  group_{a,b}:
`,
		"ignored.txt": "not: yaml",
	})
	if err != nil {
		t.Fatal(err)
	}

	var got []string
	for _, tbl := range set.Tables {
		for _, b := range tbl.Blocks {
			var fields []string
			for _, f := range b.Fields {
				fields = append(fields, f.Name+"="+f.Value.Text)
			}
			got = append(got, tbl.Name+"."+b.Name+" "+strings.Join(fields, ","))
		}
	}
	want := []string{
		"user.admin role=admin",
		"user.user_{1..3} first_name={firstname},role=writer,email={email}",
		"group.group_{a,b} ",
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("blocks (-want +got):\n%s", diff)
	}
}

func TestLoadErrors(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		files map[string]string
		want  string
	}{
		"duplicate block across files": {
			files: map[string]string{"a.yaml": "user:\n  u_1:\n    a: 1\n", "b.yaml": "user:\n  u_1:\n    a: 2\n"},
			want:  `fixtures/b.yaml:2:3: table "user": block "u_1" is already declared at fixtures/a.yaml:2:3`,
		},
		"unknown template": {
			files: map[string]string{"a.yaml": "user:\n  u_1 (extends nope):\n    a: 1\n"},
			want:  `block "u_1" extends "nope", which is not a template of the same table`,
		},
		"bad range": {
			files: map[string]string{"a.yaml": "user:\n  u_{5..1}:\n    a: 1\n"},
			want:  "5 is greater than 1",
		},
		"bad series": {
			files: map[string]string{"a.yaml": "user:\n  u_{oops}:\n    a: 1\n"},
			want:  "expected {min..max}",
		},
		"not a map": {
			files: map[string]string{"a.yaml": "- a\n- b\n"},
			want:  "expected a map of tables",
		},
		"duplicate generator": {
			files: map[string]string{"a.yaml": "g (generator):\n  pick: [a]\n", "b.yaml": "g (generator):\n  pick: [b]\n"},
			want:  `fixtures/b.yaml:1:1: generator "g" is already declared at fixtures/a.yaml:1:1`,
		},
		"generator name": {
			files: map[string]string{"a.yaml": "my-gen (generator):\n  pick: [a]\n"},
			want:  `invalid generator name "my-gen"`,
		},
		"reserved generator name": {
			files: map[string]string{"a.yaml": "current (generator):\n  pick: [a]\n"},
			want:  `generator name "current" is reserved`,
		},
		"unknown strategy": {
			files: map[string]string{"a.yaml": "g (generator):\n  shuffle: [a]\n"},
			want:  `unknown strategy "shuffle"`,
		},
		"two strategies": {
			files: map[string]string{"a.yaml": "g (generator):\n  pick: [a]\n  cycle: [b]\n"},
			want:  "expected one strategy",
		},
		"empty pick": {
			files: map[string]string{"a.yaml": "g (generator):\n  pick: []\n"},
			want:  "pick expects a non-empty list",
		},
		"weighted list": {
			files: map[string]string{"a.yaml": "g (generator):\n  weighted: [a]\n"},
			want:  "weighted expects a non-empty map",
		},
		"bad weight": {
			files: map[string]string{"a.yaml": "g (generator):\n  weighted:\n    a: 1.5\n"},
			want:  `weight of "a" must be a positive integer`,
		},
		"zero weights": {
			files: map[string]string{"a.yaml": "g (generator):\n  weighted:\n    a: 0\n"},
			want:  "the weights add up to 0",
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, err := load(t, tc.files)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want it to contain %q", err, tc.want)
			}
		})
	}
}

func TestLoadGenerators(t *testing.T) {
	t.Parallel()

	set, err := load(t, map[string]string{"a.yaml": `
class (generator):
  weighted:
    economy: 7
    1: 2
event (generator):
  pick: [Hellfest, 42]
ticket:
  ticket_1:
    class: '{class}'
`})
	if err != nil {
		t.Fatal(err)
	}

	type gen struct {
		Name     string
		Strategy fixture.Strategy
		Values   []string
		Weights  []int
	}
	var got []gen
	for _, g := range set.Generators {
		var values []string
		for _, v := range g.Values {
			values = append(values, v.Text+" "+v.Tag)
		}
		got = append(got, gen{g.Name, g.Strategy, values, g.Weights})
	}
	want := []gen{
		{"class", fixture.Weighted, []string{"economy !!str", "1 !!int"}, []int{7, 2}},
		{"event", fixture.Pick, []string{"Hellfest !!str", "42 !!int"}, nil},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("generators (-want +got):\n%s", diff)
	}
	if len(set.Tables) != 1 || set.Tables[0].Name != "ticket" {
		t.Errorf("generators must not be tables, got %d tables", len(set.Tables))
	}
}

func TestSeries(t *testing.T) {
	t.Parallel()

	set, err := load(t, map[string]string{"a.yaml": `
t:
  one:
  r_{3..5}_x:
  l_{bob, alice}:
  p_{0..2 per other}:
`})
	if err != nil {
		t.Fatal(err)
	}
	blocks := set.Table("t").Blocks

	type row struct {
		Name    string
		Current any
	}
	rows := func(s fixture.Series, n int) []row {
		var out []row
		for i := range n {
			out = append(out, row{s.RowName(i), s.Current(i)})
		}

		return out
	}

	if diff := cmp.Diff([]row{{"one", nil}}, rows(blocks[0].Series, 1)); diff != "" {
		t.Errorf("single: %s", diff)
	}
	if diff := cmp.Diff([]row{{"r_3_x", 3}, {"r_4_x", 4}, {"r_5_x", 5}}, rows(blocks[1].Series, 3)); diff != "" {
		t.Errorf("range: %s", diff)
	}
	if diff := cmp.Diff([]row{{"l_bob", "bob"}, {"l_alice", "alice"}}, rows(blocks[2].Series, 2)); diff != "" {
		t.Errorf("list: %s", diff)
	}
	p := blocks[3].Series
	if p.Kind != fixture.PerParent || p.Parent != "other" || p.Min != 0 || p.Max != 2 || p.StaticCount() != -1 {
		t.Errorf("per parent: %+v", p)
	}

	for _, tc := range []struct {
		s     fixture.Series
		name  string
		index int
		ok    bool
	}{
		{blocks[1].Series, "r_4_x", 1, true},
		{blocks[1].Series, "r_6_x", 0, false},
		{blocks[1].Series, "r_04_x", 0, false},
		{blocks[2].Series, "l_alice", 1, true},
		{p, "p_7", 6, true},
		{p, "p_0", 0, false},
	} {
		i, ok := tc.s.Match(tc.name)
		if ok != tc.ok || (ok && i != tc.index) {
			t.Errorf("Match(%q) = %d, %v; want %d, %v", tc.name, i, ok, tc.index, tc.ok)
		}
	}
}
