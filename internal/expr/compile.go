package expr

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/brianvoe/gofakeit/v7"

	"github.com/guiyomh/charlatan/internal/fixture"
)

var repeatRe = regexp.MustCompile(`^\{\s*(\d+)\s*\.\.\s*(\d+)\s*\}x$`)

// Compile turns a fixture value into an expression tree. Generator names
// are checked here, so typos fail before any row is generated.
// Only gofakeit generators are known: use Registry.Compile for custom ones.
func Compile(v *fixture.Value) (*Node, error) {
	return compile(v, nil)
}

func compile(v *fixture.Value, reg *Registry) (*Node, error) {
	switch v.Kind {
	case fixture.MapValue:
		if len(v.Keys) == 1 {
			if m := repeatRe.FindStringSubmatch(v.Keys[0]); m != nil {
				return compileRepeat(v, m, reg)
			}
		}
		n := &Node{Kind: Object, Pos: v.Pos, Keys: v.Keys}
		for _, it := range v.Items {
			c, err := compile(it, reg)
			if err != nil {
				return nil, err
			}
			n.Items = append(n.Items, c)
		}

		return n, nil
	case fixture.ListValue:
		n := &Node{Kind: List, Pos: v.Pos}
		for _, it := range v.Items {
			c, err := compile(it, reg)
			if err != nil {
				return nil, err
			}
			n.Items = append(n.Items, c)
		}

		return n, nil
	default:
		return compileScalar(v, reg)
	}
}

func compileRepeat(v *fixture.Value, m []string, reg *Registry) (*Node, error) {
	minN, _ := strconv.Atoi(m[1])
	maxN, _ := strconv.Atoi(m[2])
	if minN > maxN {
		return nil, &fixture.Error{Pos: v.Pos, Msg: "repeat: " + m[1] + " is greater than " + m[2]}
	}
	item, err := compile(v.Items[0], reg)
	if err != nil {
		return nil, err
	}

	return &Node{Kind: Repeat, Pos: v.Pos, Min: minN, Max: maxN, Item: item}, nil
}

func compileScalar(v *fixture.Value, reg *Registry) (*Node, error) {
	lit := func(val any) *Node { return &Node{Kind: Literal, Pos: v.Pos, Value: val} }

	switch v.Tag {
	case "!!null":
		return lit(nil), nil
	case "!!bool":
		b, err := strconv.ParseBool(strings.ToLower(v.Text))
		if err != nil {
			return nil, &fixture.Error{Pos: v.Pos, Msg: "invalid boolean " + strconv.Quote(v.Text)}
		}

		return lit(b), nil
	case "!!int":
		i, err := strconv.ParseInt(strings.ReplaceAll(v.Text, "_", ""), 0, 64)
		if err != nil {
			return nil, &fixture.Error{Pos: v.Pos, Msg: "invalid integer " + strconv.Quote(v.Text)}
		}

		return lit(i), nil
	case "!!float":
		f, err := strconv.ParseFloat(strings.ReplaceAll(v.Text, "_", ""), 64)
		if err != nil {
			return nil, &fixture.Error{Pos: v.Pos, Msg: "invalid number " + strconv.Quote(v.Text)}
		}

		return lit(f), nil
	}

	s := v.Text
	switch {
	case strings.HasPrefix(s, `\@`):
		return compileTemplate(s[1:], v.Pos, reg)
	case s == "@parent":
		return &Node{Kind: ParentRef, Pos: v.Pos}, nil
	case strings.HasPrefix(s, "@") && strings.HasSuffix(s, "*"):
		prefix := s[1 : len(s)-1]
		if prefix == "" || strings.ContainsAny(prefix, "{}*") {
			return nil, &fixture.Error{Pos: v.Pos, Msg: "invalid random reference " + strconv.Quote(s) + ": expected @prefix*"}
		}

		return &Node{Kind: RandomRef, Pos: v.Pos, Prefix: prefix}, nil
	case strings.HasPrefix(s, "@") && len(s) > 1:
		target, err := compileTemplate(s[1:], v.Pos, reg)
		if err != nil {
			return nil, err
		}
		ref := &Node{Kind: Ref, Pos: v.Pos, Parts: []*Node{target}}
		if target.Kind == Concat {
			ref.Parts = target.Parts
		}

		return ref, nil
	default:
		return compileTemplate(s, v.Pos, reg)
	}
}

// compileTemplate parses text with {placeholders}. A string made of a single
// placeholder keeps the generator's type; otherwise the result is a string.
// "\{" and "\}" produce literal braces.
func compileTemplate(s string, pos fixture.Position, reg *Registry) (*Node, error) {
	var parts []*Node
	var text strings.Builder
	flush := func() {
		if text.Len() > 0 {
			parts = append(parts, &Node{Kind: Literal, Pos: pos, Value: text.String()})
			text.Reset()
		}
	}

	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '\\' && i+1 < len(s) && (s[i+1] == '{' || s[i+1] == '}'):
			text.WriteByte(s[i+1])
			i++
		case c == '{':
			end := matchingBrace(s, i)
			if end < 0 {
				return nil, &fixture.Error{Pos: pos, Msg: "unclosed '{' in " + strconv.Quote(s)}
			}
			flush()
			p, err := compilePlaceholder(s[i+1:end], pos, reg)
			if err != nil {
				return nil, err
			}
			parts = append(parts, p)
			i = end
		default:
			text.WriteByte(c)
		}
	}
	flush()

	switch len(parts) {
	case 0:
		return &Node{Kind: Literal, Pos: pos, Value: ""}, nil
	case 1:
		return parts[0], nil
	default:
		return &Node{Kind: Concat, Pos: pos, Parts: parts}, nil
	}
}

func matchingBrace(s string, start int) int {
	depth := 0
	for j := start; j < len(s); j++ {
		switch s[j] {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return j
			}
		}
	}

	return -1
}

func compilePlaceholder(inner string, pos fixture.Position, reg *Registry) (*Node, error) {
	name, args, hasArgs := strings.Cut(strings.TrimSpace(inner), ":")
	name = strings.TrimSpace(name)
	if name == "current" && !hasArgs {
		return &Node{Kind: Current, Pos: pos}, nil
	}
	if g := reg.lookup(name); g != nil {
		if hasArgs {
			return nil, &fixture.Error{Pos: pos, Msg: "{" + name + "} is a custom generator, it takes no arguments"}
		}

		return &Node{Kind: Custom, Pos: pos, Name: name, Gen: g}, nil
	}

	info := gofakeit.GetFuncLookup(name)
	if info == nil {
		return nil, &fixture.Error{Pos: pos, Msg: "unknown generator {" + name + "}"}
	}
	if hint, refused := clockRefused[name]; refused {
		return nil, &fixture.Error{Pos: pos, Msg: "{" + name + "} depends on the current date, so its values would change over time: " + hint}
	}
	n := &Node{Kind: Faker, Pos: pos, Name: name, Func: info, clock: clockGenerators[name]}
	if !hasArgs || args == "" {
		return n, nil
	}

	params := gofakeit.NewMapParams()
	if len(info.Params) == 1 && info.Params[0].Type == "string" {
		params.Add(info.Params[0].Field, args)
	} else {
		values := splitArgs(args)
		if len(values) > len(info.Params) {
			return nil, &fixture.Error{
				Pos: pos,
				Msg: "{" + name + "} takes at most " + strconv.Itoa(len(info.Params)) + " arguments",
			}
		}
		for i, val := range values {
			if inner, ok := strings.CutPrefix(val, "["); ok {
				// An array argument: [fr,en,es] gives one value per item.
				for _, item := range splitArgs(strings.TrimSuffix(inner, "]")) {
					params.Add(info.Params[i].Field, item)
				}

				continue
			}
			params.Add(info.Params[i].Field, val)
		}
	}
	n.Params = params

	return n, nil
}

// splitArgs splits "1,[a,b],x" on commas that are not inside brackets.
func splitArgs(s string) []string {
	var out []string
	depth, start := 0, 0
	for i := range len(s) {
		switch s[i] {
		case '[':
			depth++
		case ']':
			depth--
		case ',':
			if depth == 0 {
				out = append(out, strings.TrimSpace(s[start:i]))
				start = i + 1
			}
		}
	}

	return append(out, strings.TrimSpace(s[start:]))
}
