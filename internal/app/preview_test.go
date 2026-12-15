package app_test

import (
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/guiyomh/charlatan/internal/app"
	"github.com/guiyomh/charlatan/internal/expr"
	"github.com/guiyomh/charlatan/internal/fixture"
)

var update = flag.Bool("update", false, "rewrite golden files")

func shop() []fixture.Source {
	return []fixture.Source{{FS: os.DirFS("../../testdata/shop"), Root: ".", Display: "shop"}}
}

func preview(t *testing.T, sources []fixture.Source, seed uint64) *app.PreviewReport {
	t.Helper()
	r, err := app.Preview(t.Context(), sources, app.PreviewOptions{Seed: seed, Sample: 1000})
	if err != nil {
		t.Fatal(err)
	}

	return r
}

// TestGoldenDigest pins the data generated for testdata/shop. If it changes
// without a deliberate change to generation, determinism is broken (an
// upgraded gofakeit can also change it). Run with -update to accept.
func TestGoldenDigest(t *testing.T) {
	t.Parallel()

	golden := filepath.Join("testdata", "shop.digest")
	got := preview(t, shop(), 42).Digest
	if *update {
		if err := os.MkdirAll("testdata", 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(golden, []byte(got+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatalf("%v (run go test ./internal/app -update)", err)
	}
	if strings.TrimSpace(string(want)) != got {
		t.Errorf("digest = %s, golden = %s", got, strings.TrimSpace(string(want)))
	}
}

func TestSameSeedSameData(t *testing.T) {
	t.Parallel()

	a, b, c := preview(t, shop(), 1), preview(t, shop(), 1), preview(t, shop(), 2)
	if a.Digest != b.Digest {
		t.Error("the same seed must give the same digest")
	}
	if a.Digest == c.Digest {
		t.Error("different seeds should give different data")
	}
}

// Adding a table or a column must not change the data generated elsewhere.
func TestIsolation(t *testing.T) {
	t.Parallel()

	base := `
customer:
  customer_{1..50}:
    email: '{email}'
    name: '{name}'
`
	extended := `
audit:
  audit_{1..10}:
    note: '{sentence}'
customer:
  customer_{1..50}:
    age: '{number:18,99}'
    email: '{email}'
    name: '{name}'
`
	rows := func(doc string) map[string][]any {
		r := preview(t, []fixture.Source{{FS: fstest.MapFS{"f.yaml": {Data: []byte(doc)}}, Root: "."}}, 3)
		out := map[string][]any{}
		for _, tbl := range r.Tables {
			if tbl.Name != "customer" {
				continue
			}
			for _, s := range tbl.Sample {
				for i, c := range s.Columns {
					if c == "email" || c == "name" {
						out[s.Name] = append(out[s.Name], s.Values[i])
					}
				}
			}
		}

		return out
	}
	if diff := cmp.Diff(rows(base), rows(extended)); diff != "" {
		t.Errorf("customer data changed (-base +extended):\n%s", diff)
	}
}

func TestReferencesPointToExistingRows(t *testing.T) {
	t.Parallel()

	r := preview(t, shop(), 5)
	counts := map[string]int64{}
	for _, tbl := range r.Tables {
		counts[tbl.Name] = int64(tbl.Rows)
	}
	refs := map[string]string{"customer_id": "customer", "seller_id": "seller", "manager_id": "customer"}
	for _, tbl := range r.Tables {
		for _, s := range tbl.Sample {
			for i, c := range s.Columns {
				target, ok := refs[c]
				if !ok {
					continue
				}
				id, ok := s.Values[i].(int64)
				if !ok || id < 1 || id > counts[target] {
					t.Errorf("%s.%s = %v, want an id of %s (1..%d)", s.Name, c, s.Values[i], target, counts[target])
				}
			}
		}
	}
}

// TestReferenceDate checks that dates follow --now, not the clock: the
// golden digest above holds with the default reference date whatever the
// day, and another reference date gives other dates.
func TestReferenceDate(t *testing.T) {
	t.Parallel()
	digest := func(now time.Time) string {
		r, err := app.Preview(t.Context(), shop(), app.PreviewOptions{Seed: 42, Now: now})
		if err != nil {
			t.Fatal(err)
		}

		return r.Digest
	}
	if digest(time.Time{}) != digest(expr.DefaultNow) {
		t.Error("the zero reference date must mean expr.DefaultNow")
	}
	if digest(expr.DefaultNow) == digest(time.Date(2040, 1, 1, 0, 0, 0, 0, time.UTC)) {
		t.Error("another reference date must change {date} values")
	}
}
