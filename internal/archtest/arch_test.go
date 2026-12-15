// Package archtest enforces the dependency rules described in doc/v2/architecture.md.
//
// depguard (golangci-lint) only sees direct imports; this test also checks
// transitive dependencies between the project's own packages and SQL drivers.
package archtest

import (
	"encoding/json"
	"errors"
	"io"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

const module = "github.com/guiyomh/charlatan"

type pkg struct {
	ImportPath string
	Imports    []string
	Deps       []string
}

type rule struct {
	name string
	// applies reports whether the rule targets the given package (module-relative path).
	applies func(rel string) bool
	// forbiddenDeps are module-relative or absolute import path prefixes,
	// checked against all transitive dependencies.
	forbiddenDeps []string
	// forbiddenImports are import paths checked against direct imports only
	// (standard library packages that third-party dependencies may legitimately use).
	forbiddenImports []string
}

var drivers = []string{
	"github.com/go-sql-driver/mysql",
	"github.com/jackc/pgx",
	"github.com/microsoft/go-mssqldb",
	"modernc.org/sqlite",
}

func isCore(rel string) bool {
	for _, p := range []string{"internal/fixture", "internal/expr", "internal/plan", "internal/gen", "internal/seed"} {
		if rel == p || strings.HasPrefix(rel, p+"/") {
			return true
		}
	}

	return false
}

func under(prefix string) func(string) bool {
	return func(rel string) bool { return rel == prefix || strings.HasPrefix(rel, prefix+"/") }
}

var rules = []rule{
	{
		name:    "core is pure",
		applies: isCore,
		forbiddenDeps: append([]string{
			"internal/app", "internal/dialect", "internal/terminal", "internal/schema", "cmd",
		}, drivers...),
		forbiddenImports: []string{"database/sql", "net", "net/http", "os/exec"},
	},
	{
		name:          "app goes through ports",
		applies:       under("internal/app"),
		forbiddenDeps: append([]string{"internal/dialect", "internal/terminal", "cmd"}, drivers...),
	},
	{
		name: "adapters do not depend on the CLI",
		applies: func(rel string) bool {
			return under("internal/dialect")(rel) || under("internal/terminal")(rel)
		},
		forbiddenDeps: []string{"cmd"},
	},
}

func TestDependencyRules(t *testing.T) {
	t.Parallel()

	pkgs := listPackages(t)
	if len(pkgs) == 0 {
		t.Fatal("go list returned no package")
	}

	for _, p := range pkgs {
		rel := relative(p.ImportPath)
		for _, r := range rules {
			if !r.applies(rel) {
				continue
			}
			for _, dep := range p.Deps {
				if matches(dep, r.forbiddenDeps) {
					t.Errorf("%s: %s → %s is forbidden", r.name, rel, relative(dep))
				}
			}
			for _, imp := range p.Imports {
				if slices.Contains(r.forbiddenImports, imp) {
					t.Errorf("%s: %s imports %s", r.name, rel, imp)
				}
			}
		}
	}
}

func listPackages(t *testing.T) []pkg {
	t.Helper()

	cmd := exec.CommandContext(t.Context(), "go", "list", "-tags=integration", "-json=ImportPath,Imports,Deps", "./...")
	cmd.Dir = "../.."
	out, err := cmd.Output()
	if err != nil {
		if exitErr, ok := errors.AsType[*exec.ExitError](err); ok {
			t.Fatalf("go list: %v\n%s", err, exitErr.Stderr)
		}
		t.Fatalf("go list: %v", err)
	}

	var pkgs []pkg
	dec := json.NewDecoder(strings.NewReader(string(out)))
	for {
		var p pkg
		if err := dec.Decode(&p); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			t.Fatalf("decode go list output: %v", err)
		}
		pkgs = append(pkgs, p)
	}

	return pkgs
}

func relative(importPath string) string {
	if importPath == module {
		return "."
	}

	return strings.TrimPrefix(importPath, module+"/")
}

func matches(dep string, prefixes []string) bool {
	rel := relative(dep)
	for _, p := range prefixes {
		if rel == p || strings.HasPrefix(rel, p+"/") || dep == p || strings.HasPrefix(dep, p+"/") {
			return true
		}
	}

	return false
}
