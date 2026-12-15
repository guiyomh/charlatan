package fixture

import (
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

// Source is a file or directory of fixtures inside a file system.
type Source struct {
	FS fs.FS
	// Root is a file or directory inside FS; "." for the whole FS.
	Root string
	// Display is prepended to paths in error messages (e.g. the path given on the command line).
	Display string
}

var modifierRe = regexp.MustCompile(`^(.*?)\s*\(\s*(template|extends\s+([^()]+?))\s*\)\s*$`)

// rawBlock is a block before templates are applied.
type rawBlock struct {
	name     string
	template bool
	extends  string
	fields   []Field
	pos      Position
}

type rawTable struct {
	name   string
	blocks []*rawBlock
	pos    Position
}

// Load reads every .yml/.yaml file of the sources (directories are walked
// in lexical order), merges tables declared in several files and applies templates.
func Load(sources ...Source) (*Set, error) {
	var tables []*rawTable
	index := map[string]*rawTable{}

	for _, src := range sources {
		files, err := listFiles(src)
		if err != nil {
			return nil, err
		}
		for _, name := range files {
			data, err := fs.ReadFile(src.FS, name)
			if err != nil {
				return nil, fmt.Errorf("read fixture %s: %w", display(src, name), err)
			}
			if err := parseFile(display(src, name), data, &tables, index); err != nil {
				return nil, err
			}
		}
	}

	set := &Set{}
	for _, rt := range tables {
		t, err := resolveTemplates(rt)
		if err != nil {
			return nil, err
		}
		set.Tables = append(set.Tables, t)
	}

	return set, nil
}

func display(src Source, name string) string {
	if src.Display == "" {
		return name
	}
	if src.Root == name { // the source is a single file
		return path.Join(src.Display, path.Base(name))
	}

	return path.Join(src.Display, name)
}

func listFiles(src Source) ([]string, error) {
	root := src.Root
	if root == "" {
		root = "."
	}
	info, err := fs.Stat(src.FS, root)
	if err != nil {
		return nil, fmt.Errorf("fixtures %s: %w", path.Join(src.Display, root), err)
	}
	if !info.IsDir() {
		return []string{root}, nil
	}

	var files []string
	err = fs.WalkDir(src.FS, root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && (strings.HasSuffix(p, ".yml") || strings.HasSuffix(p, ".yaml")) {
			files = append(files, p)
		}

		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("walk fixtures %s: %w", path.Join(src.Display, root), err)
	}

	return files, nil
}

func parseFile(file string, data []byte, tables *[]*rawTable, index map[string]*rawTable) error {
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return fmt.Errorf("%s: %w", file, err)
	}
	if doc.Kind == 0 || len(doc.Content) == 0 { // empty file
		return nil
	}
	root := resolveAlias(doc.Content[0])
	if root.Kind != yaml.MappingNode {
		return errorf(pos(file, root), "expected a map of tables")
	}

	for i := 0; i < len(root.Content); i += 2 {
		keyNode, valNode := root.Content[i], resolveAlias(root.Content[i+1])
		name := keyNode.Value
		rt, ok := index[name]
		if !ok {
			rt = &rawTable{name: name, pos: pos(file, keyNode)}
			index[name] = rt
			*tables = append(*tables, rt)
		}
		if valNode.Kind == yaml.ScalarNode && valNode.Tag == "!!null" {
			continue
		}
		if valNode.Kind != yaml.MappingNode {
			return errorf(pos(file, valNode), "table %q: expected a map of blocks", name)
		}
		if err := parseBlocks(file, rt, valNode); err != nil {
			return err
		}
	}

	return nil
}

func parseBlocks(file string, rt *rawTable, node *yaml.Node) error {
	for i := 0; i < len(node.Content); i += 2 {
		keyNode, valNode := node.Content[i], resolveAlias(node.Content[i+1])
		b := &rawBlock{name: strings.TrimSpace(keyNode.Value), pos: pos(file, keyNode)}

		if m := modifierRe.FindStringSubmatch(b.name); m != nil {
			b.name = m[1]
			if m[2] == "template" {
				b.template = true
			} else {
				b.extends = strings.TrimSpace(m[3])
			}
		}
		for _, other := range rt.blocks {
			if other.name == b.name {
				return errorf(b.pos, "table %q: block %q is already declared at %s", rt.name, b.name, other.pos)
			}
		}

		switch {
		case valNode.Kind == yaml.ScalarNode && valNode.Tag == "!!null":
		case valNode.Kind == yaml.MappingNode:
			for j := 0; j < len(valNode.Content); j += 2 {
				fk := valNode.Content[j]
				v, err := convert(file, valNode.Content[j+1])
				if err != nil {
					return err
				}
				b.fields = setField(b.fields, Field{Name: fk.Value, Value: v})
			}
		default:
			return errorf(pos(file, valNode), "block %q: expected a map of fields", b.name)
		}
		rt.blocks = append(rt.blocks, b)
	}

	return nil
}

func resolveTemplates(rt *rawTable) (*Table, error) {
	t := &Table{Name: rt.name, Pos: rt.pos}
	byName := map[string]*rawBlock{}
	for _, b := range rt.blocks {
		byName[b.name] = b
	}

	for _, b := range rt.blocks {
		if b.template {
			continue
		}
		fields, err := inheritedFields(b, byName, nil)
		if err != nil {
			return nil, err
		}
		series, err := parseSeries(b.name, b.pos)
		if err != nil {
			return nil, err
		}
		t.Blocks = append(t.Blocks, &Block{Name: b.name, Series: series, Fields: fields, Pos: b.pos})
	}

	return t, nil
}

// inheritedFields returns the fields of b, after those of the template chain it extends.
func inheritedFields(b *rawBlock, byName map[string]*rawBlock, seen []string) ([]Field, error) {
	if b.extends == "" {
		return b.fields, nil
	}
	tpl, ok := byName[b.extends]
	if !ok || !tpl.template {
		return nil, errorf(b.pos, "block %q extends %q, which is not a template of the same table", b.name, b.extends)
	}
	if slices.Contains(seen, tpl.name) {
		return nil, errorf(b.pos, "template cycle: %s → %s", strings.Join(seen, " → "), tpl.name)
	}
	base, err := inheritedFields(tpl, byName, append(seen, b.name))
	if err != nil {
		return nil, err
	}

	fields := append([]Field(nil), base...)
	for _, f := range b.fields {
		fields = setField(fields, f)
	}

	return fields, nil
}

// setField adds f, or replaces the field with the same name in place.
func setField(fields []Field, f Field) []Field {
	for i := range fields {
		if fields[i].Name == f.Name {
			fields[i] = f

			return fields
		}
	}

	return append(fields, f)
}

func convert(file string, n *yaml.Node) (*Value, error) {
	n = resolveAlias(n)
	v := &Value{Pos: pos(file, n)}

	switch n.Kind {
	case yaml.ScalarNode:
		v.Kind = ScalarValue
		v.Text = n.Value
		v.Tag = n.ShortTag()
	case yaml.MappingNode:
		v.Kind = MapValue
		for i := 0; i < len(n.Content); i += 2 {
			item, err := convert(file, n.Content[i+1])
			if err != nil {
				return nil, err
			}
			v.Keys = append(v.Keys, n.Content[i].Value)
			v.Items = append(v.Items, item)
		}
	case yaml.SequenceNode:
		v.Kind = ListValue
		for _, c := range n.Content {
			item, err := convert(file, c)
			if err != nil {
				return nil, err
			}
			v.Items = append(v.Items, item)
		}
	default:
		return nil, errorf(v.Pos, "unsupported YAML node")
	}

	return v, nil
}

func resolveAlias(n *yaml.Node) *yaml.Node {
	for n.Kind == yaml.AliasNode && n.Alias != nil {
		n = n.Alias
	}

	return n
}

func pos(file string, n *yaml.Node) Position {
	return Position{File: file, Line: n.Line, Column: n.Column}
}
