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
