package flow

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"
)

// Limits of a graph.
const (
	MaxNodes   = 80
	MaxWires   = 300
	MaxSetting = 12_000
)

// Node is one block on the bench.
type Node struct {
	ID    string            `json:"id"`
	Block string            `json:"block"`
	Name  string            `json:"name"`
	Set   map[string]string `json:"set"`
	X     int               `json:"x"`
	Y     int               `json:"y"`
}

// Wire joins an output of one block to an input of another.
type Wire struct {
	From string `json:"from"`
	Out  string `json:"out"`
	To   string `json:"to"`
	In   string `json:"in"`
}

// Graph is a whole agent.
type Graph struct {
	Nodes []*Node `json:"nodes"`
	Wires []Wire  `json:"wires"`
	Next  int     `json:"next"`
}

// Port is a place for a wire. An input may accept several kinds, an output has exactly one.
type Port struct {
	ID, Label string
	Kinds     []Kind
	Optional  bool
}

// Kind is the kind of an output, or the first kind of an input.
func (p Port) Kind() Kind { return p.Kinds[0] }

var goodID = regexp.MustCompile(`^b[0-9]{1,6}$`)

// Parse reads a stored or imported graph and refuses everything that could not have been made on the bench.
func Parse(s string) (*Graph, error) {
	g := &Graph{}
	d := json.NewDecoder(strings.NewReader(s))
	d.DisallowUnknownFields()
	if err := d.Decode(g); err != nil || d.More() {
		return nil, bad("The description of the agent cannot be read.")
	}
	if len(g.Nodes) > MaxNodes || len(g.Wires) > MaxWires {
		return nil, bad("An agent can have up to %d blocks and %d wires.", MaxNodes, MaxWires)
	}
	seen, names := map[string]bool{}, map[string]bool{}
	for _, n := range g.Nodes {
		if n == nil || !goodID.MatchString(n.ID) || seen[n.ID] {
			return nil, bad("The description has a block without a proper number.")
		}
		seen[n.ID] = true
		var k int
		_, _ = fmt.Sscanf(n.ID, "b%d", &k)
		g.Next = max(g.Next, k)
		sp := Specs[n.Block]
		if sp == nil {
			return nil, bad("There is no block of the kind “%s”.", clip(n.Block, 40))
		}
		set := n.Set
		n.Set = map[string]string{}
		for k, v := range set {
			if err := n.put(k, v); err != nil {
				return nil, err
			}
		}
		if n.Name = cleanName(n.Name); n.Name == "" {
			n.Name = sp.Name
		}
		for base, k := n.Name, 2; names[strings.ToLower(n.Name)]; k++ {
			n.Name = fmt.Sprintf("%s %d", clip(base, 50), k)
		}
		names[strings.ToLower(n.Name)] = true
		n.X, n.Y = min(max(n.X, 0), 8000), min(max(n.Y, 0), 8000)
	}
	wires := g.Wires
	g.Wires = nil
	for _, w := range wires {
		if err := g.Connect(w); err != nil {
			return nil, err
		}
	}
	for _, n := range g.Nodes {
		if n.Block == "decide" {
			if err := g.structure(); err != nil {
				return nil, err
			}
		}
	}
	return g, nil
}

// JSON writes the graph in a stable form.
func (g *Graph) JSON() string {
	c := g.Clone()
	sort.Slice(c.Wires, func(i, j int) bool {
		a, b := c.Wires[i], c.Wires[j]
		return a.To+"\x00"+a.In < b.To+"\x00"+b.In
	})
	if c.Nodes == nil {
		c.Nodes = []*Node{}
	}
	if c.Wires == nil {
		c.Wires = []Wire{}
	}
	return Encode(c)
}

// Sum identifies what a graph does. Moving a block about does not change it.
func (g *Graph) Sum() string {
	c := g.Clone()
	for _, n := range c.Nodes {
		n.X, n.Y = 0, 0
	}
	sort.Slice(c.Nodes, func(i, j int) bool { return c.Nodes[i].ID < c.Nodes[j].ID })
	c.Next = 0
	h := sha256.Sum256([]byte(c.JSON()))
	return hex.EncodeToString(h[:12])
}

// Clone copies a graph.
func (g *Graph) Clone() *Graph {
	c := &Graph{Next: g.Next, Wires: slices.Clone(g.Wires)}
	for _, n := range g.Nodes {
		m := *n
		m.Set = map[string]string{}
		for k, v := range n.Set {
			m.Set[k] = v
		}
		c.Nodes = append(c.Nodes, &m)
	}
	return c
}

// Node finds a block by its number.
func (g *Graph) Node(id string) *Node {
	for _, n := range g.Nodes {
		if n.ID == id {
			return n
		}
	}
	return nil
}

// Of lists the blocks of some sorts, from top to bottom.
func (g *Graph) Of(blocks ...string) []*Node {
	out := []*Node{}
	for _, n := range g.Nodes {
		if slices.Contains(blocks, n.Block) {
			out = append(out, n)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Y < out[j].Y || out[i].Y == out[j].Y && out[i].X < out[j].X })
	return out
}

// Get reads a setting, or its default.
func (n *Node) Get(k string) string {
	if v, ok := n.Set[k]; ok {
		return v
	}
	for _, s := range Specs[n.Block].Settings {
		if s.Key == k {
			return s.Default
		}
	}
	return ""
}

func (n *Node) put(k, v string) error {
	sp := Specs[n.Block]
	i := slices.IndexFunc(sp.Settings, func(s Setting) bool { return s.Key == k })
	if i < 0 {
		return bad("“%s” has no setting “%s”.", sp.Name, clip(k, 40))
	}
	s := sp.Settings[i]
	v = strings.TrimSpace(strings.ReplaceAll(v, "\r\n", "\n"))
	if len(v) > MaxSetting || !utf8.ValidString(v) {
		return bad("“%s” can have up to %d characters.", s.Label, MaxSetting)
	}
	if s.Type != "area" && strings.Contains(v, "\n") {
		return bad("“%s” must fit on one line.", s.Label)
	}
	if len(s.Options) > 0 && !slices.ContainsFunc(s.Options, func(o [2]string) bool { return o[0] == v }) {
		return bad("“%s” is not one of the choices for “%s”.", clip(v, 40), s.Label)
	}
	if s.Type == "number" && v != "" {
		r, err := ParseNumber(v)
		if err != nil {
			return bad("%s: %s", s.Label, err)
		}
		if f, _ := r.Float64(); f < s.Min || f > s.Max {
			return bad("%s must be between %g and %g.", s.Label, s.Min, s.Max)
		}
	}
	if n.Set == nil {
		n.Set = map[string]string{}
	}
	n.Set[k] = v
	return nil
}

func cleanName(s string) string {
	s = strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if r < 32 || r == 0x7f || r >= 0x202a && r <= 0x202e || r >= 0x2066 && r <= 0x2069 {
			return ' '
		}
		return r
	}, s)), " ")
	return clip(s, 60)
}

// Ports lists the inputs and the outputs that a block has with its present settings.
func (n *Node) Ports() (in, out []Port) { return Specs[n.Block].Ports(n) }

func find(ps []Port, id string) *Port {
	for i := range ps {
		if ps[i].ID == id {
			return &ps[i]
		}
	}
	return nil
}

// Into returns the wire that ends in an input.
func (g *Graph) Into(node, in string) *Wire {
	for i := range g.Wires {
		if g.Wires[i].To == node && g.Wires[i].In == in {
			return &g.Wires[i]
		}
	}
	return nil
}

// Add puts a new block on the bench.
func (g *Graph) Add(block string, x, y int) (*Node, error) {
	sp := Specs[block]
	if sp == nil {
		return nil, bad("There is no block of the kind “%s”.", clip(block, 40))
	}
	if len(g.Nodes) >= MaxNodes {
		return nil, bad("An agent can have up to %d blocks.", MaxNodes)
	}
	g.Next++
	n := &Node{ID: fmt.Sprintf("b%d", g.Next), Block: block, Name: sp.Name, Set: map[string]string{}, X: min(max(x, 0), 8000), Y: min(max(y, 0), 8000)}
	for k := 2; g.named(n.Name) != nil; k++ {
		n.Name = fmt.Sprintf("%s %d", sp.Name, k)
	}
	g.Nodes = append(g.Nodes, n)
	return n, nil
}

func (g *Graph) named(s string) *Node {
	for _, n := range g.Nodes {
		if strings.EqualFold(n.Name, s) {
			return n
		}
	}
	return nil
}

// Rename gives a block another name. Names are unique, so that every message can say which block it means.
func (g *Graph) Rename(id, name string) error {
	n := g.Node(id)
	if n == nil {
		return bad("This block is no longer on the bench.")
	}
	if name = cleanName(name); name == "" {
		return bad("A block needs a name.")
	}
	if o := g.named(name); o != nil && o != n {
		return bad("Another block is already called “%s”.", name)
	}
	n.Name = name
	return nil
}

// Remove takes a block and its wires away.
func (g *Graph) Remove(id string) error {
	i := slices.IndexFunc(g.Nodes, func(n *Node) bool { return n.ID == id })
	if i < 0 {
		return bad("This block is no longer on the bench.")
	}
	g.Nodes = slices.Delete(g.Nodes, i, i+1)
	g.Wires = slices.DeleteFunc(g.Wires, func(w Wire) bool { return w.From == id || w.To == id })
	for _, n := range g.Nodes {
		if n.Block == "decide" {
			n.Set["offers"] = strings.Join(slices.DeleteFunc(n.offers(), func(s string) bool { return s == id }), ",")
		}
	}
	return nil
}

// Change writes the settings of a block. Wires that no longer fit are taken away, and named.
func (g *Graph) Change(id string, set map[string]string) ([]string, error) {
	n := g.Node(id)
	if n == nil {
		return nil, bad("This block is no longer on the bench.")
	}
	old := map[string]string{}
	for k, v := range n.Set {
		old[k] = v
	}
	keys := []string{}
	for k := range set {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	wires := slices.Clone(g.Wires)
	undo := func(err error) ([]string, error) {
		n.Set, g.Wires = old, wires
		return nil, err
	}
	for _, k := range keys {
		if err := n.put(k, set[k]); err != nil {
			return undo(err)
		}
	}
	lost := []string{}
	in, out := n.Ports()
	if len(in)+len(out) > 60 {
		return undo(bad("A block can have up to 60 inputs and outputs."))
	}
	kept := []Wire{}
	for _, w := range g.Wires {
		if w.From == id || w.To == id {
			if err := g.fits(w); err != nil {
				lost = append(lost, err.Error())
				continue
			}
		}
		kept = append(kept, w)
	}
	g.Wires = kept
	if err := g.structure(); err != nil {
		return undo(err)
	}
	return lost, nil
}

// between suggests a block for the most common pairs that do not fit.
var between = map[[2]Kind]string{
	{File, Table}: "Put “Read a table” between them.", {File, Text}: "Put “Read a text” between them.", {Table, RowK}: "Put “For every row” or “Look up a row” between them.",
	{Table, Text}: "Put “Text from a table” between them.", {Table, Number}: "Put “Total” between them.", {RowK, Text}: "Put “Take from a row” or a template between them.", {RowK, Number}: "Put “Take from a row” between them.", {RowK, Date}: "Put “Take from a row” between them.",
	{RowK, Table}: "Put “Collect rows” between them.", {Text, Table}: "Put “Split a text” between them.", {Text, File}: "A text becomes a file only at the end, with “Make a file”.", {Table, File}: "A table becomes a file only at the end, with “Make a file”.",
	{Number, YesNo}: "Put “Compare” between them.", {Text, YesNo}: "Put “Compare” between them.", {Date, YesNo}: "Put “Compare” between them.", {Text, Number}: "Put “Calculate” between them.", {YesNo, Number}: "Put “Only if” before the number instead.",
	{Text, RowK}: "Put “Read fields” between them.", {YesNo, Table}: "Use the yes or no in “Only if” to let a table through.",
}

// fits checks the two ends of a wire.
func (g *Graph) fits(w Wire) error {
	a, b := g.Node(w.From), g.Node(w.To)
	if a == nil || b == nil {
		return bad("One of the two blocks is no longer on the bench.")
	}
	if a == b {
		return bad("A block cannot feed itself.")
	}
	_, outs := a.Ports()
	ins, _ := b.Ports()
	o, i := find(outs, w.Out), find(ins, w.In)
	if o == nil {
		return bad("“%s” has no output “%s” any more.", a.Name, clip(strings.TrimPrefix(w.Out, ":"), 60))
	}
	if i == nil {
		return bad("“%s” has no input “%s” any more.", b.Name, clip(strings.TrimPrefix(w.In, ":"), 60))
	}
	if !slices.Contains(i.Kinds, o.Kind()) {
		want := []string{}
		for _, k := range i.Kinds {
			want = append(want, k.a())
		}
		s := fmt.Sprintf("“%s” gives %s, but “%s” of “%s” takes %s.", o.Label, o.Kind().a(), i.Label, b.Name, strings.Join(want, " or "))
		for _, k := range i.Kinds {
			if h := between[[2]Kind{o.Kind(), k}]; h != "" {
				s += " " + h
				break
			}
		}
		return Problem(s)
	}
	return nil
}

// Try says why a wire cannot be made, or nil when it can.
func (g *Graph) Try(w Wire) error {
	c := &Graph{Nodes: g.Nodes, Wires: slices.Clone(g.Wires), Next: g.Next}
	return c.Connect(w)
}

// Connect makes a wire when it fits. An input holds one wire, so a new one takes the place of the old one.
func (g *Graph) Connect(w Wire) error {
	if err := g.fits(w); err != nil {
		return err
	}
	old := slices.Clone(g.Wires)
	g.Wires = slices.DeleteFunc(g.Wires, func(x Wire) bool { return x.To == w.To && x.In == w.In })
	if len(g.Wires) >= MaxWires {
		g.Wires = old
		return bad("An agent can have up to %d wires.", MaxWires)
	}
	g.Wires = append(g.Wires, w)
	if err := g.structure(); err != nil {
		g.Wires = old
		return err
	}
	return nil
}

// Disconnect takes the wire away that ends in an input.
func (g *Graph) Disconnect(node, in string) {
	g.Wires = slices.DeleteFunc(g.Wires, func(x Wire) bool { return x.To == node && x.In == in })
}

func (n *Node) offers() []string {
	if n.Block != "decide" {
		return nil
	}
	return names(n.Get("offers"))
}

// offered maps a block to the deciding block that may use it.
func (g *Graph) offered() map[string]string {
	m := map[string]string{}
	for _, n := range g.Nodes {
		for _, id := range n.offers() {
			m[id] = n.ID
		}
	}
	return m
}

// plan is the order of work and the loop to which each block belongs.
type plan struct {
	order []*Node
	loop  map[string]string // block → its “For every row”, or nothing
	body  map[string][]*Node
	owner map[string]string // block → the deciding block it is offered to
}

func (g *Graph) structure() error { _, err := g.plan(); return err }

func (g *Graph) plan() (*plan, error) {
	p := &plan{loop: map[string]string{}, body: map[string][]*Node{}, owner: g.offered()}
	name := func(id string) string { return g.Node(id).Name }
	for _, d := range g.Of("decide") {
		for _, id := range d.offers() {
			o := g.Node(id)
			switch {
			case o == nil:
				return nil, bad("“%s” offers a block that is no longer on the bench.", d.Name)
			case !Specs[o.Block].Offer:
				return nil, bad("“%s” cannot be offered to “%s”. Only calculations, dates, comparisons, look-ups, templates and web pages from named sites can.", o.Name, d.Name)
			case p.owner[id] != d.ID:
				return nil, bad("“%s” is offered to two blocks.", o.Name)
			}
		}
	}
	for _, w := range g.Wires {
		if d, ok := p.owner[w.From]; ok {
			return nil, bad("“%s” is offered to “%s”, which decides when to use it. Its outputs cannot be wired as well.", name(w.From), name(d))
		}
	}
	next, open := map[string][]string{}, map[string]int{}
	for _, w := range g.Wires {
		next[w.From] = append(next[w.From], w.To)
		open[w.To]++
	}
	for id, d := range p.owner {
		next[id] = append(next[id], d)
		open[d]++
	}
	ready := []*Node{}
	for _, n := range g.Nodes {
		if open[n.ID] == 0 {
			ready = append(ready, n)
		}
	}
	for len(ready) > 0 {
		sort.SliceStable(ready, func(i, j int) bool {
			a, b := ready[i], ready[j]
			return a.Y < b.Y || a.Y == b.Y && (a.X < b.X || a.X == b.X && a.ID < b.ID)
		})
		n := ready[0]
		ready = ready[1:]
		p.order = append(p.order, n)
		for _, to := range next[n.ID] {
			if open[to]--; open[to] == 0 {
				ready = append(ready, g.Node(to))
			}
		}
	}
	if len(p.order) < len(g.Nodes) {
		return nil, bad("This would make a circle: a block would wait for its own result. To repeat work, use “For every row”.")
	}
	inner := map[string]string{} // block → loop of its inputs
	for _, n := range p.order {
		from := func(id string, in string) error {
			l := p.loop[id]
			if o := g.Node(id); o.Block == "each" {
				l = id
			} else if o.Block == "collect" {
				l = ""
			}
			if l == "" {
				return nil
			}
			if have := inner[n.ID]; have != "" && have != l {
				return bad("“%s” would get rows from two loops at once, “%s” and “%s”. Collect the rows of one of them first.", n.Name, name(have), name(l))
			}
			inner[n.ID] = l
			return nil
		}
		for _, w := range g.Wires {
			if w.To == n.ID {
				if err := from(w.From, w.In); err != nil {
					return nil, err
				}
			}
		}
		for _, id := range n.offers() {
			if err := from(id, ""); err != nil {
				return nil, err
			}
		}
		l := inner[n.ID]
		if l != "" && n.Block == "each" {
			return nil, bad("A loop cannot run inside of another loop. Collect the rows of “%s” first.", name(l))
		}
		if l != "" && Specs[n.Block].Group == "Results" {
			return nil, bad("“%s” stands behind the loop “%s” and would be written once for every row. Collect the rows first.", n.Name, name(l))
		}
		p.loop[n.ID] = l
		if l != "" {
			p.body[l] = append(p.body[l], n)
		}
	}
	return p, nil
}

// Loops tells which blocks run once for every row, by the block that starts the loop.
func (g *Graph) Loops() map[string][]string {
	out := map[string][]string{}
	p, err := g.plan()
	if err != nil {
		return out
	}
	for l, ns := range p.body {
		for _, n := range ns {
			if n.Block != "collect" {
				out[l] = append(out[l], n.ID)
			}
		}
	}
	return out
}

// Finding is something that has to be repaired before an agent can run.
type Finding struct {
	Node string
	Text string
}

// Check lists everything that keeps the graph from running.
func (g *Graph) Check() []Finding {
	out := []Finding{}
	p, err := g.plan()
	if err != nil {
		return []Finding{{"", err.Error()}}
	}
	results := false
	for _, n := range p.order {
		sp := Specs[n.Block]
		results = results || sp.Group == "Results"
		in, _ := n.Ports()
		for _, i := range in {
			if !i.Optional && g.Into(n.ID, i.ID) == nil && p.owner[n.ID] == "" {
				out = append(out, Finding{n.ID, fmt.Sprintf("“%s” needs %s at “%s”.", n.Name, i.Kind().a(), i.Label)})
			}
		}
		if p.owner[n.ID] != "" {
			for _, i := range in {
				if g.Into(n.ID, i.ID) == nil && !i.Optional && !slices.ContainsFunc(i.Kinds, func(k Kind) bool { return k == Text || k == Number || k == Date || k == YesNo }) {
					out = append(out, Finding{n.ID, fmt.Sprintf("“%s” is offered to a deciding block, but %s at “%s” has to come from a wire.", n.Name, i.Kind().a(), i.Label)})
				}
			}
			if n.Block == "page" && len(names(n.Get("hosts"))) == 0 {
				out = append(out, Finding{n.ID, fmt.Sprintf("“%s” is offered to a deciding block. Name the sites it may open.", n.Name)})
			}
		}
		if n.Block == "collect" && p.loop[n.ID] == "" {
			out = append(out, Finding{n.ID, fmt.Sprintf("“%s” collects rows, but none of its inputs comes out of a loop.", n.Name)})
		}
		if n.Block == "each" && !slices.ContainsFunc(p.body[n.ID], func(m *Node) bool { return m.Block == "collect" }) {
			out = append(out, Finding{n.ID, fmt.Sprintf("“%s” begins a loop that nothing collects. Add “Collect rows” at its end.", n.Name)})
		}
		if sp.Check != nil {
			if err := sp.Check(n); err != nil {
				out = append(out, Finding{n.ID, "“" + n.Name + "”: " + err.Error()})
			}
		}
	}
	if len(g.Nodes) == 0 {
		return []Finding{{"", "The bench is empty."}}
	}
	if !results {
		out = append(out, Finding{"", "There is no result. Add a block from the group “Results”."})
	}
	return out
}

// Reach is what an agent can touch outside of itself.
type Reach struct {
	Model   []string // names of the blocks that ask a model
	Sites   []string // sites it may read
	AnySite bool     // it may read any public page
	Sends   []string // names of connections it sends to
	People  bool
	Words   []string // standard texts it uses
}

// Reach lists what a graph can touch, from its blocks alone.
func (g *Graph) Reach() Reach {
	r := Reach{}
	add := func(l *[]string, s string) {
		if s != "" && !slices.Contains(*l, s) {
			*l = append(*l, s)
		}
	}
	for _, n := range g.Nodes {
		switch Specs[n.Block].Out {
		case "model":
			add(&r.Model, n.Name)
		case "web":
			hs := names(strings.ToLower(n.Get("hosts")))
			r.AnySite = r.AnySite || len(hs) == 0
			for _, h := range hs {
				add(&r.Sites, h)
			}
		case "send":
			add(&r.Sends, n.Get("connection"))
		case "person":
			r.People = true
		case "words":
			add(&r.Words, n.Get("title"))
		}
	}
	return r
}

// Tidy places the blocks in columns by their order of work.
func (g *Graph) Tidy() {
	p, err := g.plan()
	if err != nil {
		return
	}
	col := map[string]int{}
	for _, n := range p.order {
		c := col[n.ID]
		for _, w := range g.Wires {
			if w.To == n.ID {
				c = max(c, col[w.From]+1)
			}
		}
		for _, id := range n.offers() {
			c = max(c, col[id])
		}
		col[n.ID] = c
	}
	for i := len(p.order) - 1; i >= 0; i-- { // a source stands next to what needs it first
		n, least := p.order[i], -1
		for _, w := range g.Wires {
			if w.From == n.ID && (least < 0 || col[w.To] < least) {
				least = col[w.To]
			}
		}
		if least > 0 && !slices.ContainsFunc(g.Wires, func(w Wire) bool { return w.To == n.ID }) {
			col[n.ID] = least - 1
		}
	}
	cols := map[int][]*Node{}
	last := 0
	for _, n := range p.order {
		c := col[n.ID]
		if d := p.owner[n.ID]; d != "" {
			c = col[d]
		}
		cols[c] = append(cols[c], n)
		last = max(last, c)
	}
	rank := map[string]float64{}
	for c := 0; c <= last; c++ {
		ns := cols[c]
		for i, n := range ns {
			sum, k := 0.0, 0.0
			for _, w := range g.Wires {
				if w.To == n.ID {
					sum, k = sum+rank[w.From], k+1
				}
			}
			if rank[n.ID] = float64(i * 160); k > 0 {
				rank[n.ID] = sum / k
			}
			if d := p.owner[n.ID]; d != "" {
				rank[n.ID] = 1e6 + float64(i)
			}
		}
		sort.SliceStable(ns, func(i, j int) bool { return rank[ns[i].ID] < rank[ns[j].ID] })
		y := 40
		for _, n := range ns {
			n.X, n.Y = 40+c*260, y
			rank[n.ID] = float64(y)
			y += n.Height() + 40
		}
	}
}

// Sizes of a drawn block, shared by the bench, the run view and the picture on paper.
const (
	Wide   = 200
	Head   = 44
	PortH  = 24
	Bottom = 10
)

// Height is the height of a drawn block.
func (n *Node) Height() int {
	in, out := n.Ports()
	return Head + PortH*max(1, len(in), len(out)) + Bottom
}
