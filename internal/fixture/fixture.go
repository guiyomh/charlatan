// Package fixture reads YAML fixture files into an ordered, merged model of
// tables and blocks, with templates already applied.
//
// It does no I/O on its own: files are read through the fs.FS of each Source.
package fixture

import (
	"fmt"
)

// Position locates a node in a fixture file.
type Position struct {
	File   string
	Line   int
	Column int
}

func (p Position) String() string {
	if p.Line == 0 {
		return p.File
	}

	return fmt.Sprintf("%s:%d:%d", p.File, p.Line, p.Column)
}

// Error is a fixture error tied to a position in a file.
type Error struct {
	Pos Position
	Msg string
}

func (e *Error) Error() string { return e.Pos.String() + ": " + e.Msg }

func errorf(pos Position, format string, args ...any) *Error {
	return &Error{Pos: pos, Msg: fmt.Sprintf(format, args...)}
}

// Set is the merged content of all fixture files.
type Set struct {
	// Tables in order of first declaration.
	Tables []*Table
	// Generators are the custom generators, in order of declaration.
	Generators []*Generator
}

// Strategy is how a custom generator picks one of its values.
type Strategy string

// Strategies of custom generators.
const (
	Pick     Strategy = "pick"     // uniform draw
	Weighted Strategy = "weighted" // draw proportional to the weights
	Cycle    Strategy = "cycle"    // values in turn, following the row's position in its table
)

// Generator is a custom generator, declared at the top level of a file as
// "name (generator):" and called in values as {name}.
type Generator struct {
	Name     string
	Strategy Strategy
	// Values are the entries; each one is a value like a field's, so it can
	// contain generators and references.
	Values []*Value
	// Weights are aligned with Values for the weighted strategy.
	Weights []int
	Pos     Position
}

// Table returns the table with the given name, or nil.
func (s *Set) Table(name string) *Table {
	for _, t := range s.Tables {
		if t.Name == name {
			return t
		}
	}

	return nil
}

// Table groups the blocks declared for one database table.
type Table struct {
	Name   string
	Blocks []*Block
	Pos    Position
}

// Block is one entry of a table, such as "customer_{1..10}", with templates applied.
type Block struct {
	// Name is the block key without its modifiers, e.g. "order_{1..10}".
	Name   string
	Series Series
	Fields []Field
	Pos    Position
}

// Field is a column and its raw value.
type Field struct {
	Name  string
	Value *Value
}

// ValueKind is the shape of a Value.
type ValueKind int

// Value kinds.
const (
	ScalarValue ValueKind = iota
	MapValue
	ListValue
)

// Value is a YAML value, kept with its type tag and position.
type Value struct {
	Kind ValueKind
	// Text and Tag describe a scalar; Tag is a YAML short tag such as "!!str" or "!!int".
	Text string
	Tag  string
	// Keys and Items describe a map (Keys[i] → Items[i]) or a list (Items only).
	Keys  []string
	Items []*Value
	Pos   Position
}
