package expr_test

import (
	"errors"
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/brianvoe/gofakeit/v7"
	"github.com/google/go-cmp/cmp"

	"github.com/guiyomh/charlatan/internal/expr"
	"github.com/guiyomh/charlatan/internal/fixture"
)

type fakeRefs struct{}

func (fakeRefs) Lookup(name string) (int64, error) {
	if name == "user_3" {
		return 3, nil
	}

	return 0, errors.New("no row " + name)
}
func (fakeRefs) Random(string, *rand.Rand) (int64, error) { return 7, nil }
func (fakeRefs) Parent() (int64, error)                   { return 9, nil }

func scalar(text, tag string) *fixture.Value {
	return &fixture.Value{Kind: fixture.ScalarValue, Text: text, Tag: tag}
}

func eval(t *testing.T, v *fixture.Value, current any) any {
	t.Helper()
	n, err := expr.Compile(v)
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	src := rand.NewPCG(1, 2)
	got, err := n.Eval(&expr.Context{
		Rand: rand.New(src), Faker: gofakeit.NewFaker(src, false), Current: current, Refs: fakeRefs{},
	})
	if err != nil {
		t.Fatalf("eval: %v", err)
	}

	return got
}

func TestEvalScalars(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		v       *fixture.Value
		current any
		want    any
	}{
		"string":           {scalar("dark", "!!str"), nil, "dark"},
		"quoted number":    {scalar("42", "!!str"), nil, "42"},
		"int":              {scalar("42", "!!int"), nil, int64(42)},
		"float":            {scalar("1.5", "!!float"), nil, 1.5},
		"bool":             {scalar("true", "!!bool"), nil, true},
		"null":             {scalar("", "!!null"), nil, nil},
		"current alone":    {scalar("{current}", "!!str"), 3, 3},
		"current in text":  {scalar("Bob {current}", "!!str"), 3, "Bob 3"},
		"escaped braces":   {scalar(`\{current\}`, "!!str"), nil, "{current}"},
		"exact reference":  {scalar("@user_{current}", "!!str"), 3, int64(3)},
		"random reference": {scalar("@user_*", "!!str"), nil, int64(7)},
		"parent":           {scalar("@parent", "!!str"), nil, int64(9)},
		"escaped at":       {scalar(`\@user`, "!!str"), nil, "@user"},
		"array argument":   {scalar("{randomstring:[fr]}", "!!str"), nil, "fr"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if diff := cmp.Diff(tc.want, eval(t, tc.v, tc.current)); diff != "" {
				t.Errorf("(-want +got):\n%s", diff)
			}
		})
	}
}

func TestGeneratorsKeepTheirType(t *testing.T) {
	t.Parallel()

	if _, ok := eval(t, scalar("{bool}", "!!str"), nil).(bool); !ok {
		t.Error("{bool} should give a bool")
	}
	if _, ok := eval(t, scalar("{number:1,10}", "!!str"), nil).(int); !ok {
		t.Error("{number:1,10} should give an int")
	}
	if s, ok := eval(t, scalar("{firstname} {lastname}", "!!str"), nil).(string); !ok || !strings.Contains(s, " ") {
		t.Errorf("concat should give a string, got %v", s)
	}
}

func TestEvalNested(t *testing.T) {
	t.Parallel()

	v := &fixture.Value{Kind: fixture.MapValue, Keys: []string{"theme", "tags"}, Items: []*fixture.Value{
		scalar("dark", "!!str"),
		{Kind: fixture.MapValue, Keys: []string{"{2..4}x"}, Items: []*fixture.Value{scalar("x", "!!str")}},
	}}
	got, ok := eval(t, v, nil).(map[string]any)
	if !ok || got["theme"] != "dark" {
		t.Fatalf("got %#v", got)
	}
	tags, ok := got["tags"].([]any)
	if !ok || len(tags) < 2 || len(tags) > 4 {
		t.Errorf("tags = %#v, want 2 to 4 items", got["tags"])
	}
}

func TestCompileErrors(t *testing.T) {
	t.Parallel()

	for text, want := range map[string]string{
		"{nope}":           "unknown generator {nope}",
		"{firstname":       "unclosed '{'",
		"@{word}_*":        "invalid random reference",
		"{number:1,2,3,4}": "takes at most",
	} {
		_, err := expr.Compile(scalar(text, "!!str"))
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("Compile(%q) error = %v, want %q", text, err, want)
		}
	}

	list := &fixture.Value{Kind: fixture.ListValue, Items: []*fixture.Value{scalar("ok", "!!str"), scalar("{nope}", "!!str")}}
	if _, err := expr.Compile(list); err == nil || !strings.Contains(err.Error(), "unknown generator {nope}") {
		t.Errorf("Compile(list) error = %v, want the error of its item", err)
	}
}

func TestRegistryErrors(t *testing.T) {
	t.Parallel()

	pick := func(name string, values ...string) *fixture.Generator {
		g := &fixture.Generator{Name: name, Strategy: fixture.Pick}
		for _, v := range values {
			g.Values = append(g.Values, scalar(v, "!!str"))
		}

		return g
	}
	for name, tc := range map[string]struct {
		defs []*fixture.Generator
		want string
	}{
		"gofakeit name":    {[]*fixture.Generator{pick("email", "a")}, "a gofakeit generator already has this name"},
		"self cycle":       {[]*fixture.Generator{pick("a", "x{a}")}, "generator cycle: a → a"},
		"indirect cycle":   {[]*fixture.Generator{pick("a", "{b}"), pick("b", "ok", "{a}")}, "generator cycle: a → b → a"},
		"cycle further on": {[]*fixture.Generator{pick("a", "{b}"), pick("b", "{c}"), pick("c", "{b}")}, "generator cycle: b → c → b"},
		"unknown in value": {[]*fixture.Generator{pick("a", "{nope}")}, "unknown generator {nope}"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, err := expr.NewRegistry(tc.defs)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want %q", err, tc.want)
			}
		})
	}

	reg, err := expr.NewRegistry([]*fixture.Generator{pick("a", "x")})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := reg.Compile(scalar("{a:1}", "!!str")); err == nil || !strings.Contains(err.Error(), "takes no arguments") {
		t.Errorf("error = %v, want a refusal of arguments", err)
	}
	if _, err := expr.Compile(scalar("{a}", "!!str")); err == nil {
		t.Error("the package Compile must not know custom generators")
	}
}
