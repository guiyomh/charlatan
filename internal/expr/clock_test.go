package expr_test

import (
	"math/rand/v2"
	"strings"
	"testing"
	"time"

	"github.com/brianvoe/gofakeit/v7"

	"github.com/guiyomh/charlatan/internal/expr"
)

// evalAt evaluates text for several rows with the reference date now.
func evalAt(t *testing.T, text string, now time.Time, rows int) []any {
	t.Helper()
	n, err := expr.Compile(scalar(text, ""))
	if err != nil {
		t.Fatal(err)
	}
	values := make([]any, rows)
	for i := range values {
		src := rand.NewPCG(42, uint64(i))
		values[i], err = n.Eval(&expr.Context{Rand: rand.New(src), Faker: gofakeit.NewFaker(src, false), Now: now})
		if err != nil {
			t.Fatal(err)
		}
	}

	return values
}

func TestClockGeneratorsFollowTheReferenceDate(t *testing.T) {
	t.Parallel()
	now := time.Date(2031, time.June, 15, 12, 0, 0, 0, time.UTC)

	for _, v := range evalAt(t, "{year}", now, 200) {
		if y := v.(int); y < 1900 || y > 2031 {
			t.Fatalf("{year} = %d, want 1900..2031", y)
		}
	}
	for _, v := range evalAt(t, "{date:yyyy}", now, 200) {
		if y := v.(string); y < "1900" || y > "2031" {
			t.Fatalf("{date:yyyy} = %s, want 1900..2031", y)
		}
	}
	for _, v := range evalAt(t, "{pastdate}", now, 50) {
		if d := now.Sub(v.(time.Time)); d < time.Hour || d > 12*time.Hour {
			t.Fatalf("{pastdate} is %s before now, want 1h..12h", d)
		}
	}
	for _, v := range evalAt(t, "{futuredate}", now, 50) {
		if d := v.(time.Time).Sub(now); d < time.Hour || d > 12*time.Hour {
			t.Fatalf("{futuredate} is %s after now, want 1h..12h", d)
		}
	}
	for _, v := range evalAt(t, "{daterange:2031-06-14}", now, 50) {
		if s := v.(string); s != "2031-06-14" && s != "2031-06-15" {
			t.Fatalf("{daterange} without end = %s, want up to the reference date", s)
		}
	}
	for _, v := range evalAt(t, "{daterange:2031-06-14 00:00,,yyyy-MM-dd HH:mm}", now, 50) {
		if s := v.(string); s < "2031-06-14 00:00" || s > "2031-06-15 12:00" {
			t.Fatalf("{daterange} with a format = %s", s)
		}
	}
}

func TestClockGeneratorsDoNotReadTheClock(t *testing.T) {
	t.Parallel()
	a := evalAt(t, "{date} {year} {pastdate} {futuredate} {daterange}", expr.DefaultNow, 20)
	b := evalAt(t, "{date} {year} {pastdate} {futuredate} {daterange}", time.Time{}, 20) // zero → DefaultNow
	for i := range a {
		if a[i] != b[i] {
			t.Fatalf("row %d: %v != %v", i, a[i], b[i])
		}
	}
}

// With the current year as reference, {date} gives exactly gofakeit's values:
// fixtures written before the reference date existed keep their data.
func TestDateMatchesGofakeit(t *testing.T) {
	t.Parallel()
	got := evalAt(t, "{date}", time.Now(), 100)
	info := gofakeit.GetFuncLookup("date")
	for i := range got {
		want, err := info.Generate(gofakeit.NewFaker(rand.NewPCG(42, uint64(i)), false), nil, info)
		if err != nil {
			t.Fatal(err)
		}
		if got[i] != want {
			t.Fatalf("row %d: {date} = %v, gofakeit gives %v", i, got[i], want)
		}
	}
}

func TestClockRefusedGenerators(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"creditcard", "creditcardexp", "car", "person", "useragent", "firefoxuseragent"} {
		_, err := expr.Compile(scalar("{"+name+"}", ""))
		if err == nil || !strings.Contains(err.Error(), "depends on the current date") {
			t.Errorf("{%s}: error = %v", name, err)
		}
	}
}

func TestDateFormats(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, time.March, 4, 5, 6, 7, 0, time.UTC)
	tests := map[string]string{
		"{daterange:2026-03-04,2026-03-04}":                                               "2026-03-04",
		"{daterange:2026-03-04 05:06:07,2026-03-04 05:06:07,yyyy-MM-dd HH:mm:ss}":         "2026-03-04 05:06:07",
		"{daterange:04/03/2026,04/03/2026,dd/MM/yyyy}":                                    "04/03/2026",
		"{daterange:2026-03-04T05:06:07Z,2026-03-04T05:06:07Z,2006-01-02T15:04:05Z07:00}": "2026-03-04T05:06:07Z",
	}
	for text, want := range tests {
		if got := evalAt(t, text, now, 1)[0]; got != want {
			t.Errorf("%s = %v, want %s", text, got, want)
		}
	}
	if got := evalAt(t, "{date:'year' yyyy}", now, 1)[0].(string); !strings.HasPrefix(got, "year ") {
		t.Errorf("quoted literal: %q", got)
	}
}
