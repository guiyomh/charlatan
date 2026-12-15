package expr

import (
	"strings"
	"time"

	"github.com/brianvoe/gofakeit/v7"
)

// DefaultNow is the reference date used when none is given: generators
// that gofakeit bases on the clock ("now", "this year") use it instead, so
// the same seed gives the same data whatever the day. Changing it changes
// the generated data.
var DefaultNow = time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)

// clockFunc is a generator computed from the reference date.
type clockFunc func(f *gofakeit.Faker, m *gofakeit.MapParams, info *gofakeit.Info, now time.Time) (any, error)

// clockGenerators replace the gofakeit generators that read the clock.
// They draw the same random numbers in the same order as gofakeit, so with
// a reference date in the current year they give the values gofakeit gives.
var clockGenerators = map[string]clockFunc{
	"date": genDate,
	"year": func(f *gofakeit.Faker, _ *gofakeit.MapParams, _ *gofakeit.Info, now time.Time) (any, error) {
		return f.Number(1900, now.Year()), nil
	},
	"pastdate": func(f *gofakeit.Faker, _ *gofakeit.MapParams, _ *gofakeit.Info, now time.Time) (any, error) {
		return now.Add(-time.Duration(f.Number(1, 12)) * time.Hour), nil
	},
	"futuredate": func(f *gofakeit.Faker, _ *gofakeit.MapParams, _ *gofakeit.Info, now time.Time) (any, error) {
		return now.Add(time.Duration(f.Number(1, 12)) * time.Hour), nil
	},
	"daterange": genDateRange,
}

// clockRefused lists gofakeit generators that read the clock deep inside,
// where the reference date cannot reach: their values would change over time.
var clockRefused = map[string]string{ //nolint:gosec // G101: generator names, not credentials.
	"creditcard":       "use {creditcardnumber}, {creditcardtype} and {creditcardcvv}",
	"creditcardexp":    "write the expiry yourself, e.g. '{number:1,12}/{number:27,35}'",
	"car":              "use {carmaker}, {carmodel} and {number:1990,2025}",
	"person":           "use {firstname}, {lastname}, {email}…",
	"useragent":        "use {chromeuseragent}, {safariuseragent} or {operauseragent}",
	"firefoxuseragent": "use {chromeuseragent}, {safariuseragent} or {operauseragent}",
}

func genDate(f *gofakeit.Faker, m *gofakeit.MapParams, info *gofakeit.Info, now time.Time) (any, error) {
	format, err := info.GetString(m, "format")
	if err != nil {
		return nil, err //nolint:wrapcheck // reported with the generator name by Eval.
	}
	// Same draws, in the same order, as gofakeit's date().
	t := time.Date(f.Number(1900, now.Year()), time.Month(f.Month()), f.Day(),
		f.Hour(), f.Minute(), f.Second(), f.NanoSecond(), time.UTC)

	return t.Format(layout(format)), nil
}

func genDateRange(f *gofakeit.Faker, m *gofakeit.MapParams, info *gofakeit.Info, now time.Time) (any, error) {
	if end := endDate(m); end == "" {
		// gofakeit's default end date is the day the program started.
		format, err := info.GetString(m, "format")
		if err != nil {
			return nil, err //nolint:wrapcheck // reported with the generator name by Eval.
		}
		withEnd := gofakeit.NewMapParams()
		if m != nil {
			for k, v := range *m {
				if k != "enddate" {
					(*withEnd)[k] = v
				}
			}
		}
		withEnd.Add("enddate", now.Format(layout(format)))
		m = withEnd
	}

	return info.Generate(f, m, info) //nolint:wrapcheck // reported with the generator name by Eval.
}

func endDate(m *gofakeit.MapParams) string {
	if m == nil {
		return ""
	}
	if v := m.Get("enddate"); len(v) > 0 {
		return v[0]
	}

	return ""
}

var namedLayouts = map[string]string{
	"": time.RFC3339, "ANSIC": time.ANSIC, "UnixDate": time.UnixDate, "RubyDate": time.RubyDate,
	"RFC822": time.RFC822, "RFC822Z": time.RFC822Z, "RFC850": time.RFC850, "RFC1123": time.RFC1123,
	"RFC1123Z": time.RFC1123Z, "RFC3339": time.RFC3339, "RFC3339Nano": time.RFC3339Nano,
}

// layout turns a date format, named or Java style (yyyy-MM-dd HH:mm:ss), into a Go layout.
func layout(format string) string {
	if l, ok := namedLayouts[format]; ok {
		return l
	}

	return javaToGo(format)
}

// javaTokens map Java date tokens to Go layout parts, longest first (the
// table gofakeit uses).
var javaTokens = []struct{ java, golang string }{
	{"zz:zz", "Z07:00"},
	{"zzzz", "Z0700"},
	{"yyyy", "2006"},
	{"MMMM", "January"},
	{"EEEE", "Monday"},
	{"SSS", "000"},
	{"ddd", "_2"},
	{"MMM", "Jan"},
	{"HH", "15"},
	{"hh", "03"},
	{"mm", "04"},
	{"ss", "05"},
	{"yy", "06"},
	{"aa", "PM"},
	{"ZZ", "-0700"},
	{"dd", "02"},
	{"MM", "01"},
	{"d", "2"},
	{"H", "15"},
	{"h", "3"},
	{"m", "4"},
	{"s", "5"},
	{"y", "06"},
	{"a", "pm"},
	{"M", "1"},
	{"Z", "-07"},
	{"z", "MST"},
	{"E", "Mon"},
}

func javaToGo(format string) string {
	var b strings.Builder
	for i := 0; i < len(format); {
		if format[i] == '\'' { // quoted literal; '' is an apostrophe
			end := strings.IndexByte(format[i+1:], '\'')
			if end < 0 {
				b.WriteString(format[i+1:])

				break
			}
			if end == 0 {
				b.WriteByte('\'')
			}
			b.WriteString(format[i+1 : i+1+end])
			i += end + 2

			continue
		}
		if tok, repl, ok := javaToken(format, i); ok {
			b.WriteString(repl)
			i += len(tok)

			continue
		}
		b.WriteByte(format[i])
		i++
	}

	return b.String()
}

func javaToken(format string, i int) (tok, repl string, ok bool) {
	for _, t := range javaTokens {
		end := i + len(t.java)
		if end > len(format) || format[i:end] != t.java {
			continue
		}
		if t.java == "Z" && strings.HasPrefix(format[end:], "07") {
			continue // Z07:00 is already a Go layout
		}
		if (i > 0 && isLetter(format[i-1])) || (end < len(format) && isLetter(format[end])) {
			continue
		}

		return t.java, t.golang, true
	}

	return "", "", false
}

func isLetter(c byte) bool { return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') }
