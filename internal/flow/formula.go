package flow

import (
	"math/big"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Formula is a checked calculation. It has numbers, texts and comparisons, but no way to reach anything else.
type Formula struct {
	root  expr
	names []string
}

type expr struct {
	op   string // num, str, name, neg, + - * / = <> < <= > >= and or not, or a function
	num  *big.Rat
	text string
	args []expr
}

type result struct {
	num  *big.Rat
	text string
	kind byte // n, t, b
	yes  bool
}

// fns lists the functions with the least and the greatest number of arguments.
var fns = map[string][2]int{"round": {1, 2}, "fixed": {2, 2}, "min": {1, 20}, "max": {1, 20}, "abs": {1, 1}, "if": {3, 3}, "and": {1, 20}, "or": {1, 20}, "not": {1, 1}, "number": {2, 2}, "length": {1, 1}, "days": {2, 2}, "part": {3, 3}, "join": {1, 20}}

type reader struct {
	s     string
	at    int
	depth int
	names []string
	size  int
}

// ParseFormula reads a formula such as round([Net amount] * 0.2, 2).
func ParseFormula(s string) (*Formula, error) {
	if len(s) > 2000 {
		return nil, bad("A formula can have up to 2,000 characters.")
	}
	if strings.TrimSpace(s) == "" {
		return nil, bad("Write a formula, for example net * 1.2.")
	}
	r := &reader{s: s}
	e, err := r.compare()
	if err != nil {
		return nil, err
	}
	if r.space(); r.at < len(r.s) {
		return nil, bad("The formula is not clear from “%s” on.", clip(r.s[r.at:], 20))
	}
	return &Formula{root: e, names: r.names}, nil
}

// Names lists the columns or inputs that a formula uses.
func (f *Formula) Names() []string { return f.names }

func (r *reader) space() {
	for r.at < len(r.s) {
		c, n := utf8.DecodeRuneInString(r.s[r.at:])
		if !unicode.IsSpace(c) {
			return
		}
		r.at += n
	}
}

func (r *reader) take(ops ...string) string {
	r.space()
	for _, o := range ops {
		if strings.HasPrefix(r.s[r.at:], o) {
			r.at += len(o)
			return o
		}
	}
	return ""
}

func (r *reader) compare() (expr, error) {
	if r.depth++; r.depth > 40 {
		return expr{}, bad("The formula has too many brackets inside of each other.")
	}
	defer func() { r.depth-- }()
	a, err := r.sum()
	if err != nil {
		return a, err
	}
	if o := r.take("<=", ">=", "<>", "!=", "==", "=", "<", ">"); o != "" {
		b, err := r.sum()
		if err != nil {
			return b, err
		}
		switch o {
		case "==":
			o = "="
		case "!=":
			o = "<>"
		}
		return expr{op: o, args: []expr{a, b}}, nil
	}
	return a, nil
}

func (r *reader) sum() (expr, error) { return r.chain(r.product, "+", "-") }

func (r *reader) product() (expr, error) { return r.chain(r.atom, "*", "/") }

func (r *reader) chain(next func() (expr, error), ops ...string) (expr, error) {
	a, err := next()
	for err == nil {
		o := r.take(ops...)
		if o == "" {
			break
		}
		if r.size++; r.size > 300 {
			return a, bad("The formula is too long.")
		}
		var b expr
		b, err = next()
		a = expr{op: o, args: []expr{a, b}}
	}
	return a, err
}

func (r *reader) atom() (expr, error) {
	if r.take("-") != "" {
		if r.depth++; r.depth > 40 {
			return expr{}, bad("The formula has too many signs in a row.")
		}
		e, err := r.atom()
		r.depth--
		return expr{op: "neg", args: []expr{e}}, err
	}
	if r.take("(") != "" {
		e, err := r.compare()
		if err == nil && r.take(")") == "" {
			err = bad("A closing bracket is missing in the formula.")
		}
		return e, err
	}
	r.space()
	if r.at >= len(r.s) {
		return expr{}, bad("The formula ends too early.")
	}
	rest := r.s[r.at:]
	switch c := rest[0]; {
	case c == '[':
		i := strings.IndexByte(rest, ']')
		if i < 0 {
			return expr{}, bad("A column name begins with [ but does not end with ].")
		}
		r.at += i + 1
		return r.name(strings.TrimSpace(rest[1:i]))
	case c == '"':
		i := strings.IndexByte(rest[1:], '"')
		if i < 0 {
			return expr{}, bad("A text in the formula has no closing quote.")
		}
		r.at += i + 2
		return expr{op: "str", text: rest[1 : i+1]}, nil
	case c >= '0' && c <= '9' || c == '.':
		i := 0
		for i < len(rest) && (rest[i] >= '0' && rest[i] <= '9' || rest[i] == '.') {
			i++
		}
		n, err := ParseNumber(rest[:i])
		r.at += i
		if err == nil && r.take("%") != "" {
			n.Quo(n, big.NewRat(100, 1))
		}
		return expr{op: "num", num: n}, err
	}
	i := 0
	for i < len(rest) {
		c, n := utf8.DecodeRuneInString(rest[i:])
		if !(c == '_' || unicode.IsLetter(c) || unicode.IsMark(c) || i > 0 && unicode.IsDigit(c)) {
			break
		}
		i += n
	}
	if i == 0 {
		return expr{}, bad("The formula is not clear from “%s” on.", clip(rest, 20))
	}
	word := rest[:i]
	r.at += i
	if r.take("(") == "" {
		return r.name(word)
	}
	f := strings.ToLower(word)
	n, ok := fns[f]
	if !ok {
		return expr{}, bad("There is no function “%s”. There are: round, min, max, abs, if, and, or, not, number, days, length, part, join.", clip(word, 30))
	}
	e := expr{op: f}
	for {
		a, err := r.compare()
		if err != nil {
			return e, err
		}
		if e.args = append(e.args, a); len(e.args) > n[1] {
			return e, bad("%s has too many values.", f)
		}
		if r.take(",") != "" {
			continue
		}
		if r.take(")") == "" {
			return e, bad("A closing bracket is missing after %s.", f)
		}
		break
	}
	if len(e.args) < n[0] {
		return e, bad("%s needs %d values.", f, n[0])
	}
	return e, nil
}

func (r *reader) name(s string) (expr, error) {
	if s == "" {
		return expr{}, bad("A column name in the formula is empty.")
	}
	found := false
	for _, n := range r.names {
		found = found || n == s
	}
	if !found {
		r.names = append(r.names, s)
	}
	return expr{op: "name", text: s}, nil
}

// Eval calculates with the values that get returns.
func (f *Formula) Eval(get func(string) (string, error)) (Value, error) {
	v, err := eval(f.root, get)
	if err != nil {
		return Value{}, err
	}
	switch v.kind {
	case 'b':
		return Yes(v.yes), nil
	case 't':
		return T(v.text), nil
	}
	return N(v.num), nil
}

func eval(e expr, get func(string) (string, error)) (result, error) {
	switch e.op {
	case "num":
		return result{kind: 'n', num: e.num}, nil
	case "str":
		return result{kind: 't', text: e.text}, nil
	case "name":
		s, err := get(e.text)
		return result{kind: 't', text: s}, err
	case "if":
		c, err := eval(e.args[0], get)
		if err != nil {
			return c, err
		}
		if c.kind != 'b' {
			return c, bad("The first value of if must be a comparison, such as total > 100.")
		}
		if c.yes {
			return eval(e.args[1], get)
		}
		return eval(e.args[2], get)
	}
	vs := make([]result, len(e.args))
	for i, a := range e.args {
		v, err := eval(a, get)
		if err != nil {
			return v, err
		}
		vs[i] = v
	}
	num := func(i int) (*big.Rat, error) {
		if vs[i].kind == 'b' {
			return nil, bad("The formula calculates with a yes or no.")
		}
		if vs[i].kind == 'n' {
			return vs[i].num, nil
		}
		return ParseNumber(vs[i].text)
	}
	is := func(b bool) (result, error) { return result{kind: 'b', yes: b}, nil }
	switch e.op {
	case "=", "<>", "<", "<=", ">", ">=":
		c, err := order(vs[0], vs[1], e.op == "=" || e.op == "<>")
		if err != nil {
			return result{}, err
		}
		switch e.op {
		case "=":
			return is(c == 0)
		case "<>":
			return is(c != 0)
		case "<":
			return is(c < 0)
		case "<=":
			return is(c <= 0)
		case ">":
			return is(c > 0)
		}
		return is(c >= 0)
	case "and", "or", "not":
		out := e.op == "and"
		for _, v := range vs {
			if v.kind != 'b' {
				return v, bad("%s needs comparisons, such as total > 100.", e.op)
			}
			switch e.op {
			case "and":
				out = out && v.yes
			case "or":
				out = out || v.yes
			default:
				out = !v.yes
			}
		}
		return is(out)
	case "length":
		return result{kind: 'n', num: big.NewRat(int64(utf8.RuneCountInString(vs[0].plain())), 1)}, nil
	case "join":
		s := ""
		for _, v := range vs {
			s += v.plain()
		}
		if len(s) > MaxText {
			return result{}, bad("The joined text is too long.")
		}
		return result{kind: 't', text: s}, nil
	case "number":
		if strings.TrimSpace(vs[0].plain()) == "" {
			return vs[1], nil
		}
		return vs[0], nil
	case "part":
		from, e1 := num(1)
		n, e2 := num(2)
		if e1 != nil || e2 != nil || !from.IsInt() || !n.IsInt() || from.Sign() < 1 || n.Sign() < 0 {
			return result{}, bad("part needs a text, the first letter as a number from 1, and how many letters.")
		}
		r := []rune(vs[0].plain())
		if !from.Num().IsInt64() || !n.Num().IsInt64() || from.Num().Int64() > int64(len(r)) {
			return result{kind: 't'}, nil
		}
		a := int(from.Num().Int64()) - 1
		return result{kind: 't', text: string(r[a : a+int(min(n.Num().Int64(), int64(len(r)-a)))])}, nil
	case "days":
		a, err := ParseDate(vs[0].plain())
		if err != nil {
			return result{}, err
		}
		b, err := ParseDate(vs[1].plain())
		if err != nil {
			return result{}, err
		}
		return result{kind: 'n', num: big.NewRat(int64(b.Sub(a).Hours()/24), 1)}, nil
	}
	ns := make([]*big.Rat, len(vs))
	for i := range vs {
		n, err := num(i)
		if err != nil {
			return result{}, err
		}
		ns[i] = n
	}
	if e.op == "fixed" { // for people to read: 96.40 and not 96.4
		if !ns[1].IsInt() || ns[1].Sign() < 0 || ns[1].Cmp(big.NewRat(10, 1)) > 0 {
			return result{}, bad("fixed writes between 0 and 10 places.")
		}
		p := int(ns[1].Num().Int64())
		return result{kind: 't', text: round(ns[0], p).FloatString(p)}, nil
	}
	out := new(big.Rat)
	switch e.op {
	case "+":
		out.Add(ns[0], ns[1])
	case "-":
		out.Sub(ns[0], ns[1])
	case "*":
		out.Mul(ns[0], ns[1])
	case "/":
		if ns[1].Sign() == 0 {
			return result{}, bad("The formula divides by zero.")
		}
		out.Quo(ns[0], ns[1])
	case "neg":
		out.Neg(ns[0])
	case "abs":
		out.Abs(ns[0])
	case "round":
		p := int64(0)
		if len(ns) == 2 {
			if !ns[1].IsInt() || ns[1].Sign() < 0 || ns[1].Cmp(big.NewRat(10, 1)) > 0 {
				return result{}, bad("round keeps between 0 and 10 places.")
			}
			p = ns[1].Num().Int64()
		}
		out = round(ns[0], int(p))
	case "min", "max":
		out = ns[0]
		for _, n := range ns[1:] {
			if c := n.Cmp(out); e.op == "min" && c < 0 || e.op == "max" && c > 0 {
				out = n
			}
		}
	}
	if out.Num().BitLen()+out.Denom().BitLen() > 6000 {
		return result{}, bad("The number is too large.")
	}
	return result{kind: 'n', num: out}, nil
}

func (r result) plain() string {
	switch r.kind {
	case 'n':
		return Decimal(r.num)
	case 'b':
		return Yes(r.yes).Text
	}
	return r.text
}

// order compares as numbers when both sides are numbers, as dates when both are dates, and as text otherwise.
func order(a, b result, equal bool) (int, error) {
	x, e1 := a.num, error(nil)
	if a.kind != 'n' {
		x, e1 = ParseNumber(a.plain())
	}
	y, e2 := b.num, error(nil)
	if b.kind != 'n' {
		y, e2 = ParseNumber(b.plain())
	}
	if e1 == nil && e2 == nil {
		return x.Cmp(y), nil
	}
	if !equal && (a.kind == 'n' || b.kind == 'n') {
		if e1 != nil {
			return 0, e1
		}
		return 0, e2
	}
	s, t := strings.TrimSpace(a.plain()), strings.TrimSpace(b.plain())
	if strings.EqualFold(s, t) {
		return 0, nil
	}
	return strings.Compare(strings.ToLower(s), strings.ToLower(t)), nil
}
