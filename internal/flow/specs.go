package flow

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// Setting is one line in the panel of a block.
type Setting struct {
	Key, Label, Type string // text, area, select, number, bool, connection, wording, blocks
	Options          [][2]string
	Default, Help    string
	Min, Max         float64
	When             string // key=a|b: shown only when another setting has one of these values
}

// Spec describes a sort of block.
type Spec struct {
	Key, Name, Group, Does string
	Out                    string // what it reaches outside: model, web, send, person, words
	Offer                  bool   // may be offered to a deciding block
	Settings               []Setting
	Ports                  func(*Node) (in, out []Port)
	Check                  func(*Node) error
	run                    func(*job) error
}

// Groups lists the groups in the order of the palette.
var Groups = []string{"Start", "Tables", "Values", "Decisions", "Loops", "Model", "People", "Outside", "Results"}

// Specs holds every sort of block by its key.
var Specs = map[string]*Spec{}

// Order lists the keys as the palette shows them.
var Order []string

func in(id, label string, ks ...Kind) Port { return Port{ID: id, Label: label, Kinds: ks} }
func maybe(id, label string, ks ...Kind) Port {
	return Port{ID: id, Label: label, Kinds: ks, Optional: true}
}

func fixed(in, out []Port) func(*Node) ([]Port, []Port) {
	return func(*Node) ([]Port, []Port) { return in, out }
}

func sel(s ...string) [][2]string {
	out := [][2]string{}
	for _, x := range s {
		k, l, ok := strings.Cut(x, "=")
		if !ok {
			l = strings.ToUpper(k[:1]) + k[1:]
		}
		out = append(out, [2]string{k, l})
	}
	return out
}

// Line lists the kinds that fit on one line. They can be written into any text.
var Line = []Kind{Text, Number, YesNo, Date}

var (
	kindsOne = sel("text", "number", "yesno=Yes or no", "date")
	kindsAll = sel("text", "number", "yesno=Yes or no", "date", "row", "table", "file")
	compares = sel("is=is", "not=is not", "more=is more than", "least=is at least", "less=is less than", "most=is at most", "contains=contains", "lacks=does not contain", "begins=begins with", "empty=is empty", "filled=is not empty")
	oneValue = "op=is|not|more|least|less|most|contains|lacks|begins"
)

var hole = regexp.MustCompile(`\{\{\s*([^{}\n]{1,120}?)\s*\}\}`)

// holes lists the names between double curly brackets.
func holes(s string) []string {
	out := []string{}
	for _, m := range hole.FindAllStringSubmatch(s, -1) {
		if !slices.Contains(out, m[1]) {
			out = append(out, m[1])
		}
	}
	return out
}

// field is one fixed field that a model has to fill.
type field struct {
	Name, Hint string
	Kind       Kind
	Optional   bool
}

func fieldsOf(s string) ([]field, error) {
	out := []field{}
	for _, l := range strings.Split(s, "\n") {
		if strings.TrimSpace(l) == "" {
			continue
		}
		p := strings.SplitN(l, "|", 3)
		f := field{Name: strings.Join(strings.Fields(p[0]), " "), Kind: Text}
		if len(p) > 1 {
			k := strings.ToLower(strings.TrimSpace(p[1]))
			if strings.HasSuffix(k, "?") {
				f.Optional, k = true, strings.TrimSpace(strings.TrimSuffix(k, "?"))
			}
			switch k {
			case "", "text":
			case "number":
				f.Kind = Number
			case "date":
				f.Kind = Date
			case "yes or no", "yesno":
				f.Kind = YesNo
			default:
				return nil, bad("The field “%s” has the kind “%s”. Use text, number, date or yes or no.", clip(f.Name, 40), clip(k, 20))
			}
		}
		if len(p) > 2 {
			f.Hint = strings.TrimSpace(p[2])
		}
		if f.Name == "" || len(f.Name) > 60 {
			return nil, bad("Every field needs a name of up to 60 characters.")
		}
		if slices.ContainsFunc(out, func(o field) bool { return strings.EqualFold(o.Name, f.Name) }) {
			return nil, bad("The field “%s” is there twice.", f.Name)
		}
		out = append(out, f)
	}
	if len(out) == 0 || len(out) > 20 {
		return nil, bad("Name between 1 and 20 fields, one on each line.")
	}
	return out, nil
}

func options(s string) []string {
	out := []string{}
	for _, l := range strings.Split(s, "\n") {
		if l = strings.Join(strings.Fields(l), " "); l != "" && !slices.Contains(out, l) {
			out = append(out, l)
		}
	}
	return out
}

func needed(keys ...string) func(*Node) error {
	return func(n *Node) error {
		for _, k := range keys {
			if n.Get(k) == "" {
				for _, s := range Specs[n.Block].Settings {
					if s.Key == k {
						return bad("“%s” is empty.", s.Label)
					}
				}
			}
		}
		return nil
	}
}

const readMost = "Read at most this many characters"

func init() {
	tab := []Port{in("table", "Table", Table)}
	most := Setting{Key: "most", Label: readMost, Type: "number", Default: "8000", Min: 100, Max: 60000, Help: "Longer material stops the block, so that nothing is left out in silence."}
	words := Setting{Key: "tokens", Label: "Longest answer, in tokens", Type: "number", Default: "600", Min: 20, Max: 4000, Help: "About four characters are one token."}
	add := func(s *Spec) { Specs[s.Key] = s; Order = append(Order, s.Key) }

	add(&Spec{Key: "field", Name: "Form field", Group: "Start", Does: "Asks for one thing when a run starts.", run: runField, Settings: []Setting{
		{Key: "label", Label: "Question", Type: "text", Default: "Your text"}, {Key: "kind", Label: "Kind", Type: "select", Default: "text", Options: sel("text", "long=Long text", "number", "date", "yesno=Yes or no", "choice", "file")},
		{Key: "options", Label: "Choices, one on each line", Type: "area", When: "kind=choice"}, {Key: "help", Label: "Help under the field", Type: "text"}, {Key: "optional", Label: "May stay empty", Type: "bool", Help: "Blocks behind an empty field are skipped, except for text."}},
		Ports: func(n *Node) ([]Port, []Port) {
			k := Kind(n.Get("kind"))
			if k == "long" || k == "choice" {
				k = Text
			}
			return nil, []Port{in("value", "Value", k)}
		}, Check: func(n *Node) error {
			if n.Get("label") == "" {
				return bad("The question is empty.")
			}
			if n.Get("kind") == "choice" && len(options(n.Get("options"))) < 2 {
				return bad("Name at least two choices.")
			}
			return nil
		}})
	add(&Spec{Key: "value", Name: "Fixed value", Group: "Start", Does: "Always gives the same value.", run: runValue, Settings: []Setting{{Key: "kind", Label: "Kind", Type: "select", Default: "text", Options: kindsOne}, {Key: "value", Label: "Value", Type: "area"}},
		Ports: func(n *Node) ([]Port, []Port) { return nil, []Port{in("value", "Value", Kind(n.Get("kind")))} }, Check: func(n *Node) error { _, err := Read(Kind(n.Get("kind")), n.Get("value")); return err }})
	add(&Spec{Key: "today", Name: "Date of the run", Group: "Start", Does: "Gives the day on which the run was started.", run: runToday, Ports: fixed(nil, []Port{in("date", "Date", Date)})})
	add(&Spec{Key: "wording", Name: "Standard text", Group: "Start", Out: "words", Does: "Gives one of the standard texts of the workspace.", run: runWording, Settings: []Setting{{Key: "title", Label: "Standard text", Type: "wording"}}, Ports: fixed(nil, []Port{in("text", "Text", Text)}), Check: needed("title")})

	sets := sel("auto=Find out", "utf-8=UTF-8", "windows-1252=Windows (Western Europe)", "utf-16le=UTF-16 LE", "utf-16be=UTF-16 BE")
	add(&Spec{Key: "readtable", Name: "Read a table", Group: "Tables", Does: "Reads a CSV file. Finds the separator and the character set.", run: runReadTable, Settings: []Setting{
		{Key: "separator", Label: "Cells are separated by", Type: "select", Default: "auto", Options: sel("auto=Find out", "comma", "semicolon", "tab", "bar=Vertical bar")}, {Key: "charset", Label: "Character set", Type: "select", Default: "auto", Options: sets}, {Key: "noheader", Label: "The first line is data, not names", Type: "bool"},
		{Key: "uneven", Label: "A line with too many or too few cells", Type: "select", Default: "stop", Options: sel("stop=stops the run", "aside=is put aside", "fill=is filled up with empty cells")},
		{Key: "numbers", Label: "Columns with numbers to clean", Type: "text", Help: "Names with commas between them. Leave empty when numbers are written like 1234.50."}, {Key: "form", Label: "Numbers are written like", Type: "select", Default: "point", Options: sel("point=1,234.50", "comma=1.234,50")}},
		Ports: fixed([]Port{in("file", "File", File)}, []Port{in("table", "Table", Table), in("aside", "Put aside", Table)})})
	add(&Spec{Key: "readtext", Name: "Read a text", Group: "Tables", Does: "Reads a text file.", run: runReadText, Settings: []Setting{{Key: "charset", Label: "Character set", Type: "select", Default: "auto", Options: sets}}, Ports: fixed([]Port{in("file", "File", File)}, []Port{in("text", "Text", Text)})})
	add(&Spec{Key: "split", Name: "Split a text", Group: "Tables", Does: "Cuts a text into rows.", run: runSplit, Settings: []Setting{{Key: "at", Label: "Cut at", Type: "select", Default: "line", Options: sel("line=every line", "para=every empty line", "own=this sign")}, {Key: "sign", Label: "Sign", Type: "text", Default: ";", When: "at=own"}, {Key: "column", Label: "Name of the column", Type: "text", Default: "Part"}},
		Ports: fixed([]Port{in("text", "Text", Line...)}, []Port{in("table", "Table", Table)}), Check: needed("column")})
	add(&Spec{Key: "columns", Name: "Choose columns", Group: "Tables", Does: "Keeps some columns, in your order and with your names.", run: runColumns, Settings: []Setting{{Key: "keep", Label: "Columns, one on each line", Type: "area", Help: "Write Old name = New name to rename."}}, Ports: fixed(tab, tab), Check: needed("keep")})
	add(&Spec{Key: "filter", Name: "Filter rows", Group: "Tables", Does: "Parts a table into rows that match and rows that do not.", run: runFilter, Settings: []Setting{{Key: "column", Label: "Column", Type: "text"}, {Key: "op", Label: "Condition", Type: "select", Default: "is", Options: compares}, {Key: "value", Label: "Value", Type: "text", When: oneValue, Help: "Not used when a wire brings the value."}},
		Ports: fixed([]Port{in("table", "Table", Table), maybe("value", "Value", Line...)}, []Port{in("match", "Match", Table), in("rest", "Rest", Table)}), Check: needed("column")})
	add(&Spec{Key: "join", Name: "Join two tables", Group: "Tables", Does: "Adds the columns of the second table where a key is the same.", run: runJoin, Settings: []Setting{{Key: "left", Label: "Key in the first table", Type: "text"}, {Key: "right", Label: "Key in the second table", Type: "text"}, {Key: "keep", Label: "Rows without a partner", Type: "select", Default: "aside", Options: sel("aside=only go to “No partner”", "both=stay, with empty cells")}},
		Ports: fixed([]Port{in("left", "First", Table), in("right", "Second", Table)}, []Port{in("table", "Joined", Table), in("alone", "No partner", Table)}), Check: needed("left", "right")})
	add(&Spec{Key: "stack", Name: "Stack two tables", Group: "Tables", Does: "Puts the rows of one table under the rows of another.", run: runStack, Ports: fixed([]Port{in("top", "Top", Table), in("under", "Under", Table)}, tab)})
	add(&Spec{Key: "column", Name: "Calculate a column", Group: "Tables", Does: "Adds a column that is calculated for every row, with exact decimals.", run: runColumn, Settings: []Setting{{Key: "name", Label: "Name of the column", Type: "text", Default: "Result"}, {Key: "formula", Label: "Formula", Type: "text", Help: "Example: round([Net amount] * 19%, 2). Names with spaces stand in square brackets."}, {Key: "wrong", Label: "When a row cannot be calculated", Type: "select", Default: "stop", Options: sel("stop=stop the run", "empty=leave the cell empty")}},
		Ports: fixed(tab, tab), Check: func(n *Node) error {
			if n.Get("name") == "" {
				return bad("The new column needs a name.")
			}
			_, err := ParseFormula(n.Get("formula"))
			return err
		}})
	add(&Spec{Key: "group", Name: "Group and add up", Group: "Tables", Does: "Makes one row for every different value and adds up numbers.", run: runGroup, Settings: []Setting{{Key: "by", Label: "Group by these columns", Type: "text"}, {Key: "sum", Label: "Add up these columns", Type: "text"}}, Ports: fixed(tab, tab), Check: needed("by")})
	add(&Spec{Key: "total", Name: "Total", Group: "Tables", Offer: true, Does: "Adds up one column and counts the rows.", run: runTotal, Settings: []Setting{{Key: "column", Label: "Column", Type: "text", Help: "Leave empty to count only."}}, Ports: fixed(tab, []Port{in("total", "Total", Number), in("rows", "Rows", Number)})})
	add(&Spec{Key: "sort", Name: "Sort", Group: "Tables", Does: "Sorts by one column and keeps the first rows if you like.", run: runSort, Settings: []Setting{{Key: "column", Label: "Column", Type: "text"}, {Key: "down", Label: "Largest first", Type: "bool"}, {Key: "first", Label: "Keep only the first", Type: "number", Min: 0, Max: MaxRows, Help: "Leave empty to keep all."}}, Ports: fixed(tab, tab), Check: needed("column")})
	add(&Spec{Key: "unique", Name: "Remove repeats", Group: "Tables", Does: "Keeps the first row for every key.", run: runUnique, Settings: []Setting{{Key: "by", Label: "Columns that make up the key", Type: "text"}}, Ports: fixed(tab, []Port{in("table", "Table", Table), in("again", "Repeats", Table)}), Check: needed("by")})
	add(&Spec{Key: "lookup", Name: "Look up a row", Group: "Tables", Offer: true, Does: "Finds the first row with a certain value.", run: runLookup, Settings: []Setting{{Key: "column", Label: "Look in the column", Type: "text"}}, Ports: fixed([]Port{in("table", "Table", Table), in("key", "Value", Line...)}, []Port{in("row", "Row", RowK), in("found", "Found", YesNo)}), Check: needed("column")})
	add(&Spec{Key: "fromtable", Name: "Text from a table", Group: "Tables", Does: "Writes every row with a pattern and joins the lines.", run: runFromTable, Settings: []Setting{{Key: "text", Label: "Pattern for one row", Type: "area", Default: "- {{Name}}", Help: "{{Column}} is replaced by the cell."}, {Key: "none", Label: "Text for an empty table", Type: "text"}}, Ports: fixed(tab, []Port{in("text", "Text", Text)}), Check: needed("text")})

	add(&Spec{Key: "template", Name: "Template", Group: "Values", Offer: true, Does: "Fills a text. Every {{name}} becomes an input.", run: runTemplate, Settings: []Setting{{Key: "text", Label: "Text", Type: "area", Default: "Dear {{name}},", Help: "{{name}} becomes an input. {{row.Column}} takes a cell from a row at the input “Row”."}},
		Ports: func(n *Node) ([]Port, []Port) {
			ps, row := []Port{}, false
			for _, h := range holes(n.Get("text")) {
				if strings.HasPrefix(h, "row.") {
					row = true
				} else {
					ps = append(ps, in(":"+h, h, Line...))
				}
			}
			if row {
				ps = append([]Port{in("row", "Row", RowK)}, ps...)
			}
			return ps, []Port{in("text", "Text", Text)}
		}, Check: needed("text")})
	add(&Spec{Key: "calculate", Name: "Calculate", Group: "Values", Offer: true, Does: "Calculates with exact decimals. Every name in the formula becomes an input.", run: runCalculate, Settings: []Setting{{Key: "formula", Label: "Formula", Type: "text", Default: "net * 1.2", Help: "There are round, fixed (writes 5 as 5.00), min, max, abs, if, and, or, not, number, days, length, part and join."}, {Key: "gives", Label: "The result is", Type: "select", Default: "number", Options: kindsOne}},
		Ports: func(n *Node) ([]Port, []Port) {
			ps := []Port{}
			if f, err := ParseFormula(n.Get("formula")); err == nil {
				for _, s := range f.Names() {
					ps = append(ps, in(":"+s, s, Line...))
				}
			}
			return ps, []Port{in("result", "Result", Kind(n.Get("gives")))}
		}, Check: func(n *Node) error { _, err := ParseFormula(n.Get("formula")); return err }})
	add(&Spec{Key: "cell", Name: "Take from a row", Group: "Values", Does: "Takes one cell out of a row.", run: runCell, Settings: []Setting{{Key: "column", Label: "Column", Type: "text"}, {Key: "kind", Label: "Kind", Type: "select", Default: "text", Options: kindsOne}}, Ports: func(n *Node) ([]Port, []Port) {
		return []Port{in("row", "Row", RowK)}, []Port{in("value", "Value", Kind(n.Get("kind")))}
	}, Check: needed("column")})
	add(&Spec{Key: "move", Name: "Move a date", Group: "Values", Offer: true, Does: "Goes some days, working days, weeks or months on or back.", run: runMove, Settings: []Setting{{Key: "amount", Label: "How many", Type: "number", Default: "14", Min: -4000, Max: 4000, Help: "Not used when a wire brings the number."}, {Key: "unit", Label: "Unit", Type: "select", Default: "days", Options: sel("days", "work=Working days", "weeks", "months")}, {Key: "end", Label: "Then go to the end of the month", Type: "bool"}},
		Ports: fixed([]Port{in("date", "Date", Date, Text), maybe("amount", "How many", Number)}, []Port{in("date", "Date", Date)})})
	add(&Spec{Key: "between", Name: "Days between", Group: "Values", Offer: true, Does: "Counts the days from one date to another.", run: runBetween, Settings: []Setting{{Key: "unit", Label: "Count", Type: "select", Default: "days", Options: sel("days=all days", "work=working days")}}, Ports: fixed([]Port{in("from", "From", Date, Text), in("to", "To", Date, Text)}, []Port{in("days", "Days", Number)})})
	add(&Spec{Key: "saydate", Name: "Write a date", Group: "Values", Does: "Writes a date the way a letter needs it.", run: runSayDate, Settings: []Setting{{Key: "form", Label: "Form", Type: "select", Default: "2 January 2006", Options: sel("2 January 2006=31 March 2026", "January 2, 2006=March 31, 2026", "02.01.2006=31.03.2026", "02/01/2006=31/03/2026", "January 2006=March 2026", "Monday=Tuesday", "2006=2026")}}, Ports: fixed([]Port{in("date", "Date", Date)}, []Port{in("text", "Text", Text)})})

	add(&Spec{Key: "compare", Name: "Compare", Group: "Decisions", Offer: true, Does: "Answers yes or no.", run: runCompare, Settings: []Setting{{Key: "op", Label: "The first value", Type: "select", Default: "is", Options: compares}, {Key: "value", Label: "Second value", Type: "text", When: oneValue, Help: "Not used when a wire brings the value."}}, Ports: fixed([]Port{in("a", "First", Line...), maybe("b", "Second", Line...)}, []Port{in("yes", "Yes or no", YesNo)})})
	add(&Spec{Key: "logic", Name: "And, or, not", Group: "Decisions", Does: "Puts several answers together.", run: runLogic, Settings: []Setting{{Key: "op", Label: "The result is yes when", Type: "select", Default: "and", Options: sel("and=all are yes", "or=at least one is yes", "none=none is yes")}}, Ports: fixed([]Port{in("a", "First", YesNo), maybe("b", "Second", YesNo), maybe("c", "Third", YesNo)}, []Port{in("yes", "Yes or no", YesNo)})})
	add(&Spec{Key: "gate", Name: "Only if", Group: "Decisions", Does: "Lets a value go one way or the other. The other way is skipped.", run: runGate, Settings: []Setting{{Key: "kind", Label: "Kind of value", Type: "select", Default: "text", Options: kindsAll}}, Ports: func(n *Node) ([]Port, []Port) {
		k := Kind(n.Get("kind"))
		return []Port{in("if", "If", YesNo), in("value", "Value", k)}, []Port{in("then", "When yes", k), in("else", "When no", k)}
	}})
	add(&Spec{Key: "first", Name: "Whichever comes", Group: "Decisions", Does: "Brings two ways together again: gives the first value that is there.", run: runFirst, Settings: []Setting{{Key: "kind", Label: "Kind of value", Type: "select", Default: "text", Options: kindsAll}}, Ports: func(n *Node) ([]Port, []Port) {
		k := Kind(n.Get("kind"))
		return []Port{maybe("a", "First", k), maybe("b", "Second", k), maybe("c", "Third", k)}, []Port{in("value", "Value", k)}
	}})

	add(&Spec{Key: "each", Name: "For every row", Group: "Loops", Does: "Runs the blocks behind it once for every row, up to a limit.", Settings: []Setting{{Key: "limit", Label: "At most this many rows", Type: "number", Default: "200", Min: 1, Max: 2000}, {Key: "over", Label: "When there are more", Type: "select", Default: "stop", Options: sel("stop=stop the run", "cut=take the first ones")}, {Key: "wrong", Label: "When one row fails", Type: "select", Default: "stop", Options: sel("stop=stop the run", "skip=go on with the others")}},
		Ports: fixed(tab, []Port{in("row", "Row", RowK), in("nr", "Number of the row", Number)})})
	add(&Spec{Key: "collect", Name: "Collect rows", Group: "Loops", Does: "Ends a loop and makes a table of its results.", Settings: []Setting{{Key: "columns", Label: "New columns", Type: "text", Default: "Result", Help: "Names with commas between them. Each becomes an input."}},
		Ports: func(n *Node) ([]Port, []Port) {
			ps := []Port{maybe("row", "Row", RowK)}
			for _, c := range names(n.Get("columns")) {
				ps = append(ps, maybe(":"+c, c, Line...))
			}
			return ps, []Port{in("table", "Table", Table), in("failed", "Failed rows", Table)}
		}})

	add(&Spec{Key: "write", Name: "Write with a model", Group: "Model", Out: "model", Does: "Asks a language model for a text.", run: runWrite, Settings: []Setting{{Key: "task", Label: "What to write", Type: "area", Default: "Write a short, friendly answer."}, most, words}, Ports: fixed([]Port{in("text", "Material", append(slices.Clone(Line), RowK)...), maybe("more", "More material", append(slices.Clone(Line), RowK)...)}, []Port{in("text", "Text", Text)}), Check: needed("task")})
	add(&Spec{Key: "fields", Name: "Read fields", Group: "Model", Out: "model", Does: "Asks a language model to find fixed fields in a text, and checks their kinds.", run: runFields, Settings: []Setting{{Key: "fields", Label: "Fields, one on each line", Type: "area", Default: "Name | text\nAmount | number", Help: "Name | kind | hint. Kinds are text, number, date, yes or no. A question mark after the kind means that it may be missing."}, {Key: "task", Label: "Advice", Type: "area"}, most, words},
		Ports: func(n *Node) ([]Port, []Port) {
			out := []Port{in("row", "Row", RowK)}
			fs, _ := fieldsOf(n.Get("fields"))
			for _, f := range fs {
				out = append(out, in(":"+f.Name, f.Name, f.Kind))
			}
			return []Port{in("text", "Text", Line...)}, out
		}, Check: func(n *Node) error { _, err := fieldsOf(n.Get("fields")); return err }})
	add(&Spec{Key: "choose", Name: "Choose one", Group: "Model", Out: "model", Does: "Asks a language model to pick one of your answers.", run: runChoose, Settings: []Setting{{Key: "task", Label: "Question", Type: "area", Default: "What is this about?"}, {Key: "options", Label: "Answers, one on each line", Type: "area", Default: "Yes\nNo"}, {Key: "none", Label: "It may also say that none fits", Type: "bool", Default: "yes", Help: "The answer is then None."}, most, {Key: "tokens", Label: "Longest answer, in tokens", Type: "number", Default: "200", Min: 20, Max: 2000}},
		Ports: fixed([]Port{in("text", "Text", append(slices.Clone(Line), RowK)...)}, []Port{in("choice", "Choice", Text)}), Check: func(n *Node) error {
			if k := len(options(n.Get("options"))); k < 2 || k > 40 {
				return bad("Name between 2 and 40 answers.")
			}
			return needed("task")(n)
		}})
	add(&Spec{Key: "decide", Name: "Decide yourself", Group: "Model", Out: "model", Does: "A language model works towards a goal and chooses among blocks that you name. Every choice is written down.", run: runDecide, Settings: []Setting{{Key: "task", Label: "Goal", Type: "area", Default: "Find out whether the delivery is late, and by how many days."}, {Key: "offers", Label: "Blocks it may use", Type: "blocks"}, {Key: "steps", Label: "At most this many steps", Type: "number", Default: "6", Min: 1, Max: 15}, {Key: "cents", Label: "At most this many cents", Type: "number", Default: "5", Min: 0.01, Max: 1000}, most, words},
		Ports: fixed([]Port{in("text", "Material", append(slices.Clone(Line), RowK)...)}, []Port{in("text", "Answer", Text), in("steps", "Steps taken", Number)}), Check: func(n *Node) error {
			if len(n.offers()) == 0 {
				return bad("Name at least one block that it may use. Without one, take “Write with a model”.")
			}
			return needed("task")(n)
		}})

	add(&Spec{Key: "person", Name: "Ask a person", Group: "People", Out: "person", Does: "Pauses until somebody has answered.", run: runPerson, Settings: []Setting{{Key: "task", Label: "Question", Type: "text", Default: "May this go out?"}, {Key: "kind", Label: "Answer", Type: "select", Default: "yesno", Options: sel("yesno=Yes or no", "text", "number", "date", "choice")}, {Key: "options", Label: "Choices, one on each line", Type: "area", When: "kind=choice"}, {Key: "who", Label: "Who may answer", Type: "select", Default: "editor", Options: sel("starter=The person who started the run", "editor=Editors, managers and owners", "manager=Managers and owners")}, {Key: "days", Label: "Give up after this many days", Type: "number", Default: "14", Min: 1, Max: 365}},
		Ports: func(n *Node) ([]Port, []Port) {
			k := Kind(n.Get("kind"))
			if k == "choice" {
				k = Text
			}
			return []Port{maybe("about", "To look at", append(slices.Clone(Line), RowK, Table)...)}, []Port{in("answer", "Answer", k), in("by", "Answered by", Text)}
		}, Check: func(n *Node) error {
			if n.Get("kind") == "choice" && len(options(n.Get("options"))) < 2 {
				return bad("Name at least two choices.")
			}
			return needed("task")(n)
		}})

	add(&Spec{Key: "page", Name: "Read a web page", Group: "Outside", Out: "web", Offer: true, Does: "Reads the text of a public page.", run: runPage, Settings: []Setting{{Key: "hosts", Label: "Only these sites", Type: "text", Help: "Names with commas between them, for example example.com. Leave empty for every public page."}, {Key: "keep", Label: "Keep at most this many characters", Type: "number", Default: "20000", Min: 100, Max: 200000}}, Ports: fixed([]Port{in("address", "Address", Text)}, []Port{in("text", "Text", Text)}), Check: func(n *Node) error {
		for _, h := range names(n.Get("hosts")) {
			if !goodHost.MatchString(h) {
				return bad("“%s” is not the name of a site. Write it like example.com.", clip(h, 60))
			}
		}
		return nil
	}})
	add(&Spec{Key: "send", Name: "Send to a system", Group: "Outside", Out: "send", Does: "Sends a signed web request to a connection of the workspace, once.", run: runSend, Settings: []Setting{{Key: "connection", Label: "Connection", Type: "connection"}, {Key: "path", Label: "Path", Type: "text", Default: "/", Help: "The part behind the address of the connection."}, {Key: "method", Label: "Method", Type: "select", Default: "POST", Options: sel("POST=POST", "PUT=PUT")}}, Ports: fixed([]Port{in("body", "Content", Text, RowK, Table)}, []Port{in("answer", "Answer", Text), in("status", "Status", Number)}), Check: func(n *Node) error {
		if p := n.Get("path"); !strings.HasPrefix(p, "/") || strings.HasPrefix(p, "//") || strings.ContainsAny(p, "\\#@ ") || strings.Contains(p, "..") {
			return bad("The path begins with / and has no spaces, dots in a row or @.")
		}
		return needed("connection")(n)
	}})

	title := Setting{Key: "title", Label: "Title", Type: "text", Default: "Result"}
	add(&Spec{Key: "outtext", Name: "Document", Group: "Results", Does: "Shows a text as a result.", run: runOut, Settings: []Setting{title}, Ports: fixed([]Port{in("value", "Text", Line...)}, nil), Check: needed("title")})
	add(&Spec{Key: "outtable", Name: "Table", Group: "Results", Does: "Shows a table as a result, and offers it as CSV.", run: runOut, Settings: []Setting{title}, Ports: fixed([]Port{in("value", "Table", Table)}, nil), Check: needed("title")})
	add(&Spec{Key: "outvalue", Name: "Single value", Group: "Results", Does: "Shows one number, date, word or yes.", run: runOut, Settings: []Setting{title}, Ports: fixed([]Port{in("value", "Value", Line...)}, nil), Check: needed("title")})
	add(&Spec{Key: "outfile", Name: "Make a file", Group: "Results", Does: "Writes a text or a table into a file.", run: runOutFile, Settings: []Setting{title, {Key: "name", Label: "Name of the file", Type: "text", Default: "result-{{today}}", Help: "{{today}} is the date of the run. The ending is added."}, {Key: "separator", Label: "Cells are separated by", Type: "select", Default: "comma", Options: sel("comma", "semicolon", "tab")}, {Key: "charset", Label: "Character set", Type: "select", Default: "utf-8-bom", Options: sel("utf-8-bom=UTF-8, marked for Excel", "utf-8=UTF-8", "windows-1252=Windows (Western Europe)")}, {Key: "raw", Label: "Leave cells that begin with = as they are", Type: "bool", Help: "Only for files that no spreadsheet opens."}}, Ports: fixed([]Port{in("value", "Text or table", append(slices.Clone(Line), Table)...)}, nil), Check: needed("title", "name")})

	for _, s := range Specs {
		for i := range s.Settings {
			if s.Settings[i].Type == "bool" {
				s.Settings[i].Options = sel("yes=Yes", "=No")
			}
		}
		if s.Settings == nil {
			s.Settings = []Setting{}
		}
		if !slices.Contains(Groups, s.Group) {
			panic(fmt.Sprintf("block %s has no group", s.Key))
		}
	}
}

var goodHost = regexp.MustCompile(`^(?i)[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)+$`)
