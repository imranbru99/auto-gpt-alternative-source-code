// Package flow holds the graph of an agent: typed blocks, the wires between them, and the engine that runs them.
// It knows nothing about people, databases or the network. Everything outside is asked for through a World.
package flow

import (
	"encoding/json"
	"fmt"
	"math/big"
	"strings"
	"time"
	"unicode/utf8"
)

// Kind is the type of a value and of a port.
type Kind string

// The kinds of values that can travel along a wire.
const (
	Text   Kind = "text"
	Number Kind = "number"
	YesNo  Kind = "yesno"
	Date   Kind = "date"
	RowK   Kind = "row"
	Table  Kind = "table"
	File   Kind = "file"
)

// Kinds lists all kinds in the order in which they are shown.
var Kinds = []Kind{Text, Number, YesNo, Date, RowK, Table, File}

// Name is the kind as people read it.
func (k Kind) Name() string {
	switch k {
	case YesNo:
		return "yes or no"
	case RowK:
		return "row"
	}
	return string(k)
}

// a gives the kind an article.
func (k Kind) a() string {
	if k == YesNo {
		return "a yes or no"
	}
	return "a " + k.Name()
}

// Problem is a mistake that a person can read and repair.
type Problem string

func (p Problem) Error() string { return string(p) }

func bad(f string, a ...any) error { return Problem(fmt.Sprintf(f, a...)) }

// Limits of single values. They keep one run from filling the memory of the server.
const (
	MaxText  = 1 << 20
	MaxRows  = 100_000
	MaxCols  = 200
	MaxCells = 1_000_000
	MaxFile  = 5 << 20
)

// Grid is a table: named columns and rows of text cells.
type Grid struct {
	Cols []string   `json:"cols"`
	Rows [][]string `json:"rows"`
}

// Blob names a stored file. The bytes stay outside of the graph.
type Blob struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
	Size int64  `json:"size"`
	Data []byte `json:"-"`
}

// Value is something that travels along a wire. Exactly one field besides Kind is used.
type Value struct {
	Kind Kind   `json:"k"`
	Text string `json:"t,omitempty"` // text, number (canonical), date (2006-01-02), yesno ("yes" or "no")
	Grid *Grid  `json:"g,omitempty"` // table, and row as a table with one row
	Blob *Blob  `json:"f,omitempty"`
}

// T makes a text.
func T(s string) Value { return Value{Kind: Text, Text: s} }

// Yes makes a yes or a no.
func Yes(b bool) Value {
	if b {
		return Value{Kind: YesNo, Text: "yes"}
	}
	return Value{Kind: YesNo, Text: "no"}
}

// N makes a number.
func N(r *big.Rat) Value { return Value{Kind: Number, Text: Decimal(r)} }

// D makes a date.
func D(t time.Time) Value { return Value{Kind: Date, Text: t.Format(day)} }

// G makes a table.
func G(g *Grid) Value { return Value{Kind: Table, Grid: g} }

// R makes a row.
func R(cols, cells []string) Value {
	return Value{Kind: RowK, Grid: &Grid{Cols: cols, Rows: [][]string{cells}}}
}

const day = "2006-01-02"

// Plain writes a value in one text.
func (v Value) Plain() string {
	switch v.Kind {
	case RowK:
		out := []string{}
		for i, c := range v.Grid.Cols {
			out = append(out, c+": "+v.Grid.Rows[0][i])
		}
		return strings.Join(out, "\n")
	case Table:
		return string(WriteCSV(v.Grid, ',', false))
	case File:
		return v.Blob.Name
	}
	return v.Text
}

// Bytes estimates how much memory a value takes.
func (v Value) Bytes() int {
	n := len(v.Text) + 32
	if v.Grid != nil {
		for _, r := range v.Grid.Rows {
			for _, c := range r {
				n += len(c) + 16
			}
		}
	}
	return n
}

// Cell reads one cell of a row value.
func (v Value) Cell(col string) (string, bool) {
	if v.Grid == nil || len(v.Grid.Rows) == 0 {
		return "", false
	}
	i := v.Grid.Col(col)
	if i < 0 {
		return "", false
	}
	return v.Grid.Rows[0][i], true
}

// Col finds a column. The exact name wins, then the same name in other letters or with other spaces around it.
func (g *Grid) Col(name string) int {
	for i, c := range g.Cols {
		if c == name {
			return i
		}
	}
	for i, c := range g.Cols {
		if strings.EqualFold(strings.TrimSpace(c), strings.TrimSpace(name)) {
			return i
		}
	}
	return -1
}

// need finds a column or says which ones there are.
func (g *Grid) need(name string) (int, error) {
	if i := g.Col(name); i >= 0 {
		return i, nil
	}
	return 0, bad("There is no column “%s”. The table has: %s.", clip(name, 60), clip(strings.Join(g.Cols, ", "), 300))
}

func clip(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// Check makes sure that a value which came from outside is what it claims to be.
func (v Value) Check() error {
	switch v.Kind {
	case Text:
		if len(v.Text) > MaxText {
			return bad("A text can have up to 1 MB.")
		}
		if !utf8.ValidString(v.Text) {
			return bad("The text is not valid UTF-8.")
		}
	case Number:
		_, err := ParseNumber(v.Text)
		return err
	case Date:
		_, err := ParseDate(v.Text)
		return err
	case YesNo:
		if v.Text != "yes" && v.Text != "no" {
			return bad("Write yes or no.")
		}
	case RowK, Table:
		if v.Grid == nil || v.Kind == RowK && len(v.Grid.Rows) != 1 {
			return bad("The table is empty.")
		}
		return v.Grid.check()
	case File:
		if v.Blob == nil {
			return bad("The file is missing.")
		}
	default:
		return bad("“%s” is not a kind of value.", clip(string(v.Kind), 20))
	}
	return nil
}

func (g *Grid) check() error {
	if len(g.Cols) > MaxCols {
		return bad("A table can have up to %d columns.", MaxCols)
	}
	if len(g.Rows) > MaxRows || len(g.Rows)*len(g.Cols) > MaxCells {
		return bad("A table can have up to 100,000 rows and a million cells.")
	}
	for i, r := range g.Rows {
		if len(r) != len(g.Cols) {
			return bad("Row %d has %d cells, but there are %d columns.", i+1, len(r), len(g.Cols))
		}
	}
	return nil
}

// Read turns what a person typed, or what another system sent, into a value of the wanted kind.
func Read(k Kind, s string) (Value, error) {
	switch k {
	case Text:
		v := T(strings.ReplaceAll(s, "\r\n", "\n"))
		return v, v.Check()
	case Number:
		r, err := ParseNumber(s)
		if err != nil {
			return Value{}, err
		}
		return N(r), nil
	case Date:
		t, err := ParseDate(s)
		if err != nil {
			return Value{}, err
		}
		return D(t), nil
	case YesNo:
		switch strings.ToLower(strings.TrimSpace(s)) {
		case "yes", "true", "1", "on", "y":
			return Yes(true), nil
		case "no", "false", "0", "off", "n":
			return Yes(false), nil
		}
		return Value{}, bad("“%s” is neither yes nor no.", clip(s, 40))
	}
	return Value{}, bad("%s cannot be typed in.", strings.ToUpper(k.a()[:1])+k.a()[1:])
}

// ParseDate accepts 2026-12-25 only. Other forms are ambiguous: 03/04 is April in one place and March in another.
func ParseDate(s string) (time.Time, error) {
	t, err := time.Parse(day, strings.TrimSpace(s))
	if err != nil || t.Year() < 1000 {
		return time.Time{}, bad("“%s” is not a date. Write the year, the month and the day: 2026-03-31.", clip(s, 40))
	}
	return t, nil
}

// Encode writes a value for storage.
func Encode(v any) string { b, _ := json.Marshal(v); return string(b) }
