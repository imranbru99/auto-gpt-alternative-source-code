package flow

import (
	"fmt"
	"math/big"
	"sort"
	"strings"
	"time"
)

func (j *job) number(k string, def int) int {
	r, err := ParseNumber(j.n.Get(k))
	if err != nil {
		return def
	}
	f, _ := r.Float64()
	return int(f)
}

func (j *job) table(k string) *Grid { return j.in[k].Grid }

func (j *job) grid(k string, cols []string, rows [][]string) error {
	if rows == nil {
		rows = [][]string{}
	}
	return j.give(k, G(&Grid{Cols: cols, Rows: rows}))
}

func runField(j *job) error {
	v, ok := j.e.w.Input(j.n.ID)
	if !ok || v.Kind != File && strings.TrimSpace(v.Text) == "" {
		if j.n.Get("optional") != "yes" {
			return bad("“%s” is empty.", j.n.Get("label"))
		}
		if _, out := j.n.Ports(); out[0].Kind() == Text {
			return j.give("value", T(""))
		}
		j.note = "The field was left empty."
		return nil
	}
	return j.give("value", v)
}

// Fill checks what somebody entered into a form field.
func (n *Node) Fill(s string) (Value, error) {
	_, out := n.Ports()
	v, err := Read(out[0].Kind(), s)
	if err == nil && n.Get("kind") == "choice" {
		for _, o := range options(n.Get("options")) {
			if o == strings.TrimSpace(s) {
				return T(o), nil
			}
		}
		return v, bad("“%s” is not one of the choices.", clip(s, 40))
	}
	return v, err
}

// Choices lists the options of a field, a person's question or a model's choice.
func (n *Node) Choices() []string { return options(n.Get("options")) }

func runValue(j *job) error {
	v, err := Read(Kind(j.n.Get("kind")), j.n.Get("value"))
	if err != nil {
		return err
	}
	return j.give("value", v)
}

func runToday(j *job) error { return j.give("date", D(j.e.w.Today())) }

func runWording(j *job) error {
	s, err := j.e.w.Wording(j.n.Get("title"))
	if err != nil {
		return err
	}
	return j.give("text", T(s))
}

func (j *job) load() (string, error) {
	b, err := j.e.w.Load(j.in["file"].Blob)
	if err != nil {
		return "", err
	}
	s, set, err := Decode(b, j.n.Get("charset"))
	if err != nil {
		return "", bad("%s: %s", clip(j.in["file"].Blob.Name, 80), err)
	}
	j.note = "Character set: " + set
	return s, nil
}

func runReadTable(j *job) error {
	s, err := j.load()
	if err != nil {
		return err
	}
	g, broken, err := ReadCSV(s, CSVOptions{Separator: j.n.Get("separator"), NoHeader: j.n.Get("noheader") == "yes", Uneven: j.n.Get("uneven")})
	if err != nil {
		return err
	}
	for _, c := range names(j.n.Get("numbers")) {
		i, err := g.need(c)
		if err != nil {
			return err
		}
		for k, r := range g.Rows {
			if r[i], err = tidyNumber(r[i], j.n.Get("form")); err != nil {
				return bad("Row %d, column “%s”: %s", k+1, c, err)
			}
		}
	}
	aside := [][]string{}
	for _, b := range broken {
		aside = append(aside, []string{fmt.Sprint(b.Line), b.Reason, b.Raw})
	}
	j.note += fmt.Sprintf(". %d rows, %d columns", len(g.Rows), len(g.Cols))
	if len(aside) > 0 {
		j.note += fmt.Sprintf(", %d lines put aside", len(aside))
	}
	if g.Rows == nil {
		g.Rows = [][]string{}
	}
	if err := j.give("table", G(g)); err != nil {
		return err
	}
	return j.grid("aside", []string{"Line", "Reason", "Text"}, aside)
}

func runReadText(j *job) error {
	s, err := j.load()
	if err != nil {
		return err
	}
	return j.give("text", T(strings.ReplaceAll(s, "\r\n", "\n")))
}

func runSplit(j *job) error {
	s, sep := j.text("text"), "\n"
	switch j.n.Get("at") {
	case "para":
		sep = "\n\n"
	case "own":
		if sep = j.n.Get("sign"); sep == "" {
			return bad("The sign to cut at is empty.")
		}
	}
	rows := [][]string{}
	for _, p := range strings.Split(s, sep) {
		if p = strings.TrimSpace(p); p != "" {
			rows = append(rows, []string{p})
		}
		if len(rows) > MaxRows {
			return bad("The text has more than %d parts.", MaxRows)
		}
	}
	return j.grid("table", []string{j.n.Get("column")}, rows)
}

func runColumns(j *job) error {
	t := j.table("table")
	idx, cols := []int{}, []string{}
	for _, l := range strings.Split(j.n.Get("keep"), "\n") {
		if l = strings.TrimSpace(l); l == "" {
			continue
		}
		old, to := l, l
		if t.Col(l) < 0 {
			if a, b, ok := strings.Cut(l, "="); ok {
				old, to = strings.TrimSpace(a), strings.TrimSpace(b)
			}
		}
		i, err := t.need(old)
		if err != nil {
			return err
		}
		idx, cols = append(idx, i), append(cols, to)
	}
	rows := make([][]string, len(t.Rows))
	for k, r := range t.Rows {
		n := make([]string, len(idx))
		for x, i := range idx {
			n[x] = r[i]
		}
		rows[k] = n
	}
	return j.grid("table", heads(cols), rows)
}

// holds answers one comparison. b is not looked at by “is empty” and “is not empty”.
func holds(op, a, b string) (bool, error) {
	la, lb := strings.ToLower(strings.TrimSpace(a)), strings.ToLower(strings.TrimSpace(b))
	switch op {
	case "empty":
		return la == "", nil
	case "filled":
		return la != "", nil
	case "contains":
		return strings.Contains(la, lb), nil
	case "lacks":
		return !strings.Contains(la, lb), nil
	case "begins":
		return strings.HasPrefix(la, lb), nil
	}
	c, err := order(result{kind: 't', text: a}, result{kind: 't', text: b}, op == "is" || op == "not")
	if err != nil {
		return false, err
	}
	if op != "is" && op != "not" { // an amount and a word have no order
		_, e1 := ParseNumber(a)
		_, e2 := ParseNumber(b)
		if (e1 == nil) != (e2 == nil) {
			if e1 != nil {
				return false, e1
			}
			return false, e2
		}
	}
	switch op {
	case "is":
		return c == 0, nil
	case "not":
		return c != 0, nil
	case "more":
		return c > 0, nil
	case "least":
		return c >= 0, nil
	case "less":
		return c < 0, nil
	}
	return c <= 0, nil
}

func runFilter(j *job) error {
	t := j.table("table")
	i, err := t.need(j.n.Get("column"))
	if err != nil {
		return err
	}
	want := j.n.Get("value")
	if v, ok := j.in["value"]; ok {
		want = v.Text
	}
	yes, no := [][]string{}, [][]string{}
	for k, r := range t.Rows {
		ok, err := holds(j.n.Get("op"), r[i], want)
		if err != nil {
			return bad("Row %d, column “%s”: %s", k+1, t.Cols[i], err)
		}
		if ok {
			yes = append(yes, r)
		} else {
			no = append(no, r)
		}
	}
	j.note = fmt.Sprintf("%d of %d rows match.", len(yes), len(t.Rows))
	if err := j.grid("match", t.Cols, yes); err != nil {
		return err
	}
	return j.grid("rest", t.Cols, no)
}

func fold(s string) string { return strings.ToLower(strings.Join(strings.Fields(s), " ")) }

func runJoin(j *job) error {
	a, b := j.table("left"), j.table("right")
	x, err := a.need(j.n.Get("left"))
	if err != nil {
		return bad("First table: %s", err)
	}
	y, err := b.need(j.n.Get("right"))
	if err != nil {
		return bad("Second table: %s", err)
	}
	at := map[string][]int{}
	for i, r := range b.Rows {
		if k := fold(r[y]); k != "" {
			at[k] = append(at[k], i)
		}
	}
	cols := append([]string{}, a.Cols...)
	for i, c := range b.Cols {
		if i != y {
			cols = append(cols, c)
		}
	}
	both, alone := [][]string{}, [][]string{}
	for _, r := range a.Rows {
		hit := at[fold(r[x])]
		if len(hit) == 0 {
			alone = append(alone, r)
			if j.n.Get("keep") == "both" {
				both = append(both, append(append([]string{}, r...), make([]string, len(b.Cols)-1)...))
			}
		}
		for _, h := range hit {
			n := append(make([]string, 0, len(cols)), r...)
			for i, c := range b.Rows[h] {
				if i != y {
					n = append(n, c)
				}
			}
			if both = append(both, n); len(both) > MaxRows || len(both)*len(cols) > MaxCells {
				return bad("The joined table would be too large. The same key is probably there many times in both tables.")
			}
		}
	}
	j.note = fmt.Sprintf("%d joined rows, %d without a partner.", len(both), len(alone))
	if err := j.grid("table", heads(cols), both); err != nil {
		return err
	}
	return j.grid("alone", a.Cols, alone)
}

func runStack(j *job) error {
	a, b := j.table("top"), j.table("under")
	idx := make([]int, len(a.Cols))
	for i, c := range a.Cols {
		k := b.Col(c)
		if k < 0 {
			return bad("The second table has no column “%s”.", c)
		}
		idx[i] = k
	}
	rows := append(make([][]string, 0, len(a.Rows)+len(b.Rows)), a.Rows...)
	for _, r := range b.Rows {
		n := make([]string, len(idx))
		for i, k := range idx {
			n[i] = r[k]
		}
		rows = append(rows, n)
	}
	return j.grid("table", a.Cols, rows)
}

func runColumn(j *job) error {
	t := j.table("table")
	f, err := ParseFormula(j.n.Get("formula"))
	if err != nil {
		return err
	}
	at := map[string]int{}
	for _, n := range f.Names() {
		i, err := t.need(n)
		if err != nil {
			return err
		}
		at[n] = i
	}
	rows, empty := make([][]string, len(t.Rows)), 0
	for k, r := range t.Rows {
		v, err := f.Eval(func(n string) (string, error) { return r[at[n]], nil })
		if err != nil {
			if j.n.Get("wrong") != "empty" {
				return bad("Row %d: %s", k+1, err)
			}
			empty++
		}
		rows[k] = append(append(make([]string, 0, len(r)+1), r...), v.Text)
	}
	if empty > 0 {
		j.note = fmt.Sprintf("%d rows could not be calculated.", empty)
	}
	return j.grid("table", heads(append(append([]string{}, t.Cols...), j.n.Get("name"))), rows)
}

func (g *Grid) many(list string) ([]int, error) {
	out := []int{}
	for _, c := range names(list) {
		i, err := g.need(c)
		if err != nil {
			return nil, err
		}
		out = append(out, i)
	}
	return out, nil
}

func runGroup(j *job) error {
	t := j.table("table")
	by, err := t.many(j.n.Get("by"))
	if err != nil {
		return err
	}
	sum, err := t.many(j.n.Get("sum"))
	if err != nil {
		return err
	}
	type group struct {
		cells []string
		n     int
		sums  []*big.Rat
	}
	m, order := map[string]*group{}, []*group{}
	for k, r := range t.Rows {
		id := ""
		cells := []string{}
		for _, i := range by {
			id += fold(r[i]) + "\x00"
			cells = append(cells, r[i])
		}
		g := m[id]
		if g == nil {
			g = &group{cells: cells}
			for range sum {
				g.sums = append(g.sums, new(big.Rat))
			}
			m[id] = g
			order = append(order, g)
		}
		g.n++
		for x, i := range sum {
			if strings.TrimSpace(r[i]) == "" {
				continue
			}
			v, err := ParseNumber(r[i])
			if err != nil {
				return bad("Row %d, column “%s”: %s", k+1, t.Cols[i], err)
			}
			g.sums[x].Add(g.sums[x], v)
		}
	}
	cols := []string{}
	for _, i := range by {
		cols = append(cols, t.Cols[i])
	}
	cols = append(cols, "Rows")
	for _, i := range sum {
		cols = append(cols, t.Cols[i])
	}
	rows := [][]string{}
	for _, g := range order {
		r := append(g.cells, fmt.Sprint(g.n))
		for _, s := range g.sums {
			r = append(r, Decimal(s))
		}
		rows = append(rows, r)
	}
	return j.grid("table", heads(cols), rows)
}

func runTotal(j *job) error {
	t, sum := j.table("table"), new(big.Rat)
	if c := j.n.Get("column"); c != "" {
		i, err := t.need(c)
		if err != nil {
			return err
		}
		for k, r := range t.Rows {
			if strings.TrimSpace(r[i]) == "" {
				continue
			}
			v, err := ParseNumber(r[i])
			if err != nil {
				return bad("Row %d, column “%s”: %s", k+1, t.Cols[i], err)
			}
			sum.Add(sum, v)
		}
	}
	if err := j.give("total", N(sum)); err != nil {
		return err
	}
	return j.give("rows", Value{Kind: Number, Text: fmt.Sprint(len(t.Rows))})
}

func runSort(j *job) error {
	t := j.table("table")
	i, err := t.need(j.n.Get("column"))
	if err != nil {
		return err
	}
	// numbers come first in their own order, then texts, then empty cells; so every pair has one clear order
	type item struct {
		row  []string
		rank int
		num  *big.Rat
		text string
	}
	items := make([]item, len(t.Rows))
	for k, r := range t.Rows {
		x := item{row: r, text: fold(r[i]), rank: 1}
		if x.text == "" {
			x.rank = 2
		} else if n, err := ParseNumber(r[i]); err == nil {
			x.rank, x.num = 0, n
		}
		items[k] = x
	}
	down := j.n.Get("down") == "yes"
	sort.SliceStable(items, func(a, b int) bool {
		x, y := items[a], items[b]
		if x.rank != y.rank {
			return x.rank < y.rank
		}
		c := strings.Compare(x.text, y.text)
		if x.rank == 0 {
			c = x.num.Cmp(y.num)
		}
		if down {
			return c > 0
		}
		return c < 0
	})
	if n := j.number("first", 0); n > 0 && n < len(items) {
		items = items[:n]
	}
	rows := make([][]string, len(items))
	for k, x := range items {
		rows[k] = x.row
	}
	return j.grid("table", t.Cols, rows)
}

func runUnique(j *job) error {
	t := j.table("table")
	by, err := t.many(j.n.Get("by"))
	if err != nil {
		return err
	}
	seen, first, again := map[string]bool{}, [][]string{}, [][]string{}
	for _, r := range t.Rows {
		k := ""
		for _, i := range by {
			k += fold(r[i]) + "\x00"
		}
		if seen[k] {
			again = append(again, r)
		} else {
			first = append(first, r)
		}
		seen[k] = true
	}
	j.note = fmt.Sprintf("%d repeats.", len(again))
	if err := j.grid("table", t.Cols, first); err != nil {
		return err
	}
	return j.grid("again", t.Cols, again)
}

func runLookup(j *job) error {
	t := j.table("table")
	i, err := t.need(j.n.Get("column"))
	if err != nil {
		return err
	}
	for _, r := range t.Rows {
		if fold(r[i]) == fold(j.text("key")) {
			if err := j.give("row", R(t.Cols, r)); err != nil {
				return err
			}
			return j.give("found", Yes(true))
		}
	}
	j.note = "No row has this value."
	return j.give("found", Yes(false))
}

func runFromTable(j *job) error {
	t, p := j.table("table"), j.n.Get("text")
	at := map[string]int{}
	for _, h := range holes(p) {
		i, err := t.need(h)
		if err != nil {
			return err
		}
		at[h] = i
	}
	if len(t.Rows) == 0 {
		return j.give("text", T(j.n.Get("none")))
	}
	var b strings.Builder
	for k, r := range t.Rows {
		if k > 0 {
			b.WriteString("\n")
		}
		b.WriteString(fill(p, func(h string) string { return r[at[h]] }))
		if b.Len() > MaxText {
			return bad("The text is longer than 1 MB.")
		}
	}
	return j.give("text", T(b.String()))
}

// fill replaces the names in curly brackets once. What it puts in is not looked at again.
func fill(s string, get func(string) string) string {
	return hole.ReplaceAllStringFunc(s, func(m string) string { return get(hole.FindStringSubmatch(m)[1]) })
}

func runTemplate(j *job) error {
	for _, h := range holes(j.n.Get("text")) {
		if c, ok := strings.CutPrefix(h, "row."); ok {
			if _, err := j.in["row"].Grid.need(c); err != nil {
				return err
			}
		}
	}
	return j.give("text", T(fill(j.n.Get("text"), func(h string) string {
		if c, ok := strings.CutPrefix(h, "row."); ok {
			s, _ := j.in["row"].Cell(c)
			return s
		}
		return j.text(":" + h)
	})))
}

func runCalculate(j *job) error {
	f, err := ParseFormula(j.n.Get("formula"))
	if err != nil {
		return err
	}
	v, err := f.Eval(func(n string) (string, error) { return j.text(":" + n), nil })
	if err != nil {
		return err
	}
	k := Kind(j.n.Get("gives"))
	if v.Kind != k {
		if v, err = Read(k, v.Text); err != nil {
			return err
		}
	}
	return j.give("result", v)
}

func runCell(j *job) error {
	c := j.n.Get("column")
	i, err := j.in["row"].Grid.need(c)
	if err != nil {
		return err
	}
	s, k := j.in["row"].Grid.Rows[0][i], Kind(j.n.Get("kind"))
	if k != Text && strings.TrimSpace(s) == "" {
		j.note = "The cell is empty."
		return nil
	}
	v, err := Read(k, s)
	if err != nil {
		return bad("Column “%s”: %s", c, err)
	}
	return j.give("value", v)
}

func (j *job) work(t time.Time) bool {
	return t.Weekday() != time.Saturday && t.Weekday() != time.Sunday && !j.e.w.Free(t)
}

func runMove(j *job) error {
	t, err := ParseDate(j.text("date"))
	if err != nil {
		return err
	}
	n := j.number("amount", 0)
	if v, ok := j.in["amount"]; ok {
		r, err := ParseNumber(v.Text)
		if err != nil {
			return err
		}
		if !r.IsInt() || r.Num().CmpAbs(big.NewInt(40000)) > 0 {
			return bad("A date can be moved by whole numbers up to 40,000.")
		}
		n = int(r.Num().Int64())
	}
	switch j.n.Get("unit") {
	case "weeks":
		t = t.AddDate(0, 0, 7*n)
	case "months": // 31 January and one month is the last day of February
		first := time.Date(t.Year(), t.Month()+time.Month(n), 1, 0, 0, 0, 0, time.UTC)
		t = first.AddDate(0, 0, min(t.Day(), first.AddDate(0, 1, -1).Day())-1)
	case "work":
		step := 1
		if n < 0 {
			step = -1
		}
		for left := max(n, -n); left > 0; {
			if t = t.AddDate(0, 0, step); j.work(t) {
				left--
			}
			if t.Year() < 1000 || t.Year() > 9998 {
				break
			}
		}
	default:
		t = t.AddDate(0, 0, n)
	}
	if j.n.Get("end") == "yes" {
		t = time.Date(t.Year(), t.Month()+1, 0, 0, 0, 0, 0, time.UTC)
	}
	if t.Year() < 1000 || t.Year() > 9999 {
		return bad("The date would lie outside of the years 1000 to 9999.")
	}
	return j.give("date", D(t))
}

func runBetween(j *job) error {
	a, err := ParseDate(j.text("from"))
	if err != nil {
		return err
	}
	b, err := ParseDate(j.text("to"))
	if err != nil {
		return err
	}
	days := int(b.Sub(a).Hours() / 24)
	if j.n.Get("unit") == "work" {
		if days > 40000 || days < -40000 {
			return bad("Working days can be counted over about a hundred years.")
		}
		step, n := 1, 0
		if days < 0 {
			step = -1
		}
		for t := a; !t.Equal(b); {
			if t = t.AddDate(0, 0, step); j.work(t) {
				n += step
			}
		}
		days = n
	}
	return j.give("days", Value{Kind: Number, Text: fmt.Sprint(days)})
}

func runSayDate(j *job) error {
	t, err := ParseDate(j.text("date"))
	if err != nil {
		return err
	}
	return j.give("text", T(t.Format(j.n.Get("form"))))
}

func runCompare(j *job) error {
	b := j.n.Get("value")
	if v, ok := j.in["b"]; ok {
		b = v.Text
	}
	yes, err := holds(j.n.Get("op"), j.text("a"), b)
	if err != nil {
		return err
	}
	return j.give("yes", Yes(yes))
}

func runLogic(j *job) error {
	all, one := true, false
	for _, k := range []string{"a", "b", "c"} {
		if v, ok := j.in[k]; ok {
			all, one = all && v.Text == "yes", one || v.Text == "yes"
		}
	}
	switch j.n.Get("op") {
	case "or":
		return j.give("yes", Yes(one))
	case "none":
		return j.give("yes", Yes(!one))
	}
	return j.give("yes", Yes(all))
}

func runGate(j *job) error {
	if j.text("if") == "yes" {
		return j.give("then", j.in["value"])
	}
	return j.give("else", j.in["value"])
}

func runFirst(j *job) error {
	for _, k := range []string{"a", "b", "c"} {
		if v, ok := j.in[k]; ok {
			return j.give("value", v)
		}
	}
	return nil
}

func runOut(j *job) error {
	j.note = "" // the run shows the value that arrived
	return nil
}

func runOutFile(j *job) error {
	v := j.in["value"]
	name := fill(j.n.Get("name"), func(h string) string {
		if h == "today" {
			return j.e.w.Today().Format(day)
		}
		return ""
	})
	ending, mime, data := ".txt", "text/plain", []byte(v.Text)
	if v.Kind == Table {
		ending, mime = ".csv", "text/csv"
		data = WriteCSV(v.Grid, separators[j.n.Get("separator")], j.n.Get("raw") != "yes")
	}
	switch j.n.Get("charset") {
	case "utf-8-bom":
		data = append([]byte("\xef\xbb\xbf"), data...)
	case "windows-1252":
		out, lost := make([]byte, 0, len(data)), 0
		for _, r := range string(data) {
			b, ok := toWin(r)
			if !ok {
				lost++
			}
			out = append(out, b)
		}
		if data = out; lost > 0 {
			j.note = fmt.Sprintf("%d letters do not exist in this character set and became question marks.", lost)
		}
	}
	if len(data) > MaxFile {
		return bad("The file would be larger than 5 MB.")
	}
	b, err := j.e.w.Store(FileName(name)+ending, mime, data)
	if err != nil {
		return err
	}
	j.note = strings.TrimSpace(b.Name + ". " + j.note)
	return j.give("file", Value{Kind: File, Blob: b})
}

func toWin(r rune) (byte, bool) {
	if r < 0x80 || r >= 0xa0 && r <= 0xff {
		return byte(r), true
	}
	for i, w := range win1252 {
		if w == r {
			return byte(0x80 + i), true
		}
	}
	return '?', false
}

// FileName keeps a name that every system can store.
func FileName(s string) string {
	s = strings.Map(func(r rune) rune {
		if r < 32 || strings.ContainsRune(`/\:*?"<>|`, r) || r >= 0x202a && r <= 0x202e || r >= 0x2066 && r <= 0x2069 {
			return '-'
		}
		return r
	}, s)
	if s = clip(strings.Trim(s, " .-"), 80); s == "" {
		return "file"
	}
	return s
}
