package fixture

import (
	"regexp"
	"strconv"
	"strings"
)

// SeriesKind tells how many rows a block produces and how they are named.
type SeriesKind int

// Series kinds.
const (
	// Single is a block producing one row named after the block: "admin_1".
	Single SeriesKind = iota
	// Range produces one row per integer: "user_{1..10}".
	Range
	// List produces one row per item: "user_{bob,alice}".
	List
	// PerParent produces min..max rows for each row of a parent table: "order_{0..5 per customer}".
	PerParent
)

// Series describes the rows of a block.
type Series struct {
	Kind SeriesKind
	// Prefix and Suffix surround the {…} part of the name; for Single, Prefix is the whole name.
	Prefix string
	Suffix string
	// Min and Max bound a Range, or the number of children per parent for PerParent.
	Min int
	Max int
	// Items are the values of a List.
	Items []string
	// Parent is the parent table of a PerParent series.
	Parent string
}

var (
	rangeRe     = regexp.MustCompile(`^(\d+)\s*\.\.\s*(\d+)$`)
	perParentRe = regexp.MustCompile(`^(\d+)\s*\.\.\s*(\d+)\s+per\s+([A-Za-z_][\w.]*)$`)
)

// parseSeries parses a block name such as "order_{1..10}".
func parseSeries(name string, pos Position) (Series, error) {
	open := strings.IndexByte(name, '{')
	if open < 0 {
		if strings.ContainsAny(name, "}") {
			return Series{}, errorf(pos, "invalid block name %q: unbalanced braces", name)
		}

		return Series{Kind: Single, Prefix: name}, nil
	}

	closing := strings.IndexByte(name[open:], '}')
	if closing < 0 {
		return Series{}, errorf(pos, "invalid block name %q: missing '}'", name)
	}
	closing += open

	s := Series{Prefix: name[:open], Suffix: name[closing+1:]}
	if strings.ContainsAny(s.Suffix, "{}") {
		return Series{}, errorf(pos, "invalid block name %q: only one {…} part is allowed", name)
	}

	inner := strings.TrimSpace(name[open+1 : closing])
	switch {
	case perParentRe.MatchString(inner):
		m := perParentRe.FindStringSubmatch(inner)
		s.Kind = PerParent
		s.Min, _ = strconv.Atoi(m[1])
		s.Max, _ = strconv.Atoi(m[2])
		s.Parent = m[3]
	case rangeRe.MatchString(inner):
		m := rangeRe.FindStringSubmatch(inner)
		s.Kind = Range
		s.Min, _ = strconv.Atoi(m[1])
		s.Max, _ = strconv.Atoi(m[2])
	case strings.Contains(inner, ","):
		s.Kind = List
		for item := range strings.SplitSeq(inner, ",") {
			item = strings.TrimSpace(item)
			if item == "" {
				return Series{}, errorf(pos, "invalid block name %q: empty list item", name)
			}
			s.Items = append(s.Items, item)
		}
	default:
		return Series{}, errorf(pos, "invalid block name %q: expected {min..max}, {a,b,…} or {min..max per table}", name)
	}

	if (s.Kind == Range || s.Kind == PerParent) && s.Min > s.Max {
		return Series{}, errorf(pos, "invalid block name %q: %d is greater than %d", name, s.Min, s.Max)
	}

	return s, nil
}

// StaticCount is the number of rows of a Single, Range or List series.
// It returns -1 for PerParent, whose count depends on the parent table.
func (s *Series) StaticCount() int {
	switch s.Kind {
	case Single:
		return 1
	case Range:
		return s.Max - s.Min + 1
	case List:
		return len(s.Items)
	default:
		return -1
	}
}

// RowName is the name of the i-th row (0-based) of the series.
func (s *Series) RowName(i int) string {
	if s.Kind == Single {
		return s.Prefix
	}

	return s.Prefix + s.currentText(i) + s.Suffix
}

// Current is the value of {current} for the i-th row (0-based): an int for
// Range and PerParent, a string for List, nil for Single.
func (s *Series) Current(i int) any {
	switch s.Kind {
	case Range:
		return s.Min + i
	case PerParent:
		return i + 1
	case List:
		return s.Items[i]
	default:
		return nil
	}
}

func (s *Series) currentText(i int) string {
	switch s.Kind {
	case Range:
		return strconv.Itoa(s.Min + i)
	case PerParent:
		return strconv.Itoa(i + 1)
	case List:
		return s.Items[i]
	default:
		return ""
	}
}

// Match returns the 0-based index of the row with the given name.
// For PerParent, the index is not bounded: the caller checks it against the row count.
func (s *Series) Match(name string) (int, bool) {
	if s.Kind == Single {
		return 0, name == s.Prefix
	}
	if !strings.HasPrefix(name, s.Prefix) || !strings.HasSuffix(name, s.Suffix) ||
		len(name) < len(s.Prefix)+len(s.Suffix) {
		return 0, false
	}
	mid := name[len(s.Prefix) : len(name)-len(s.Suffix)]

	switch s.Kind {
	case List:
		for i, item := range s.Items {
			if item == mid {
				return i, true
			}
		}

		return 0, false
	default:
		n, err := strconv.Atoi(mid)
		if err != nil || strconv.Itoa(n) != mid {
			return 0, false
		}
		if s.Kind == PerParent {
			return n - 1, n >= 1
		}

		return n - s.Min, n >= s.Min && n <= s.Max
	}
}
