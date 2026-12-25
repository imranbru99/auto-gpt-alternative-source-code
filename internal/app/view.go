package app

import (
	"fmt"
	"slices"
	"strings"

	"github.com/imranbru99/auto-gpt-alternative-source-code/internal/flow"
)

// The drawing: blocks with their ports, wires with their paths, frames around loops. The server works it out,
// so the bench, the run view and the page without scripts show the same picture.

type drawPort struct {
	flow.Port
	K     flow.Kind
	Takes string
	X, Y  int // from the corner of the block
	Wired bool
	From  string // for inputs: where the wire comes from, in words
}

type drawNode struct {
	N        *flow.Node
	Spec     *flow.Spec
	H        int
	In, Out  []drawPort
	Line     string // the most telling setting
	State    string
	Count    string
	Wrong    string
	Offered  string
	Loop     string
	Selected bool
}

type drawWire struct {
	ID, Path, From, To string
	K                  flow.Kind
	Offer, Dead        bool
}

type drawFrame struct {
	X, Y, W, H int
	Label      string
}

type drawing struct {
	Nodes  []*drawNode
	Wires  []drawWire
	Frames []drawFrame
	W, H   int
}

func (n *drawNode) port(ps []drawPort, id string) *drawPort {
	for i := range ps {
		if ps[i].ID == id {
			return &ps[i]
		}
	}
	return nil
}

func line(n *flow.Node) string {
	for _, k := range []string{"label", "connection", "formula", "column", "title", "hosts", "task", "keep", "value", "columns", "text", "by", "name", "numbers"} {
		if v := strings.TrimSpace(n.Get(k)); v != "" && !(k == "title" && n.Block == "outfile") {
			if n.Block == "filter" || n.Block == "compare" {
				op := map[string]string{"is": "=", "not": "≠", "more": ">", "least": "≥", "less": "<", "most": "≤"}[n.Get("op")]
				if op == "" {
					op = n.Get("op")
				}
				v := n.Get("value")
				if v == "" {
					v = "…"
				}
				return strings.TrimSpace(n.Get("column") + " " + op + " " + v)
			}
			return strings.ReplaceAll(v, "\n", " · ")
		}
	}
	return ""
}

func draw(g *flow.Graph) *drawing {
	d, at := &drawing{W: 900, H: 420}, map[string]*drawNode{}
	for _, n := range g.Nodes {
		in, out := n.Ports()
		x := &drawNode{N: n, Spec: flow.Specs[n.Block], H: n.Height(), Line: line(n)}
		for i, p := range in {
			ks := []string{}
			for _, k := range p.Kinds {
				ks = append(ks, string(k))
			}
			dp := drawPort{Port: p, K: p.Kind(), Takes: strings.Join(ks, " "), Y: flow.Head + i*flow.PortH + flow.PortH/2}
			if w := g.Into(n.ID, p.ID); w != nil {
				dp.Wired, dp.From = true, says(g, w)
				if _, o := g.Node(w.From).Ports(); len(p.Kinds) > 1 {
					for _, q := range o {
						if q.ID == w.Out {
							dp.K = q.Kind()
						}
					}
				}
			}
			x.In = append(x.In, dp)
		}
		for i, p := range out {
			x.Out = append(x.Out, drawPort{Port: p, K: p.Kind(), X: flow.Wide, Y: flow.Head + i*flow.PortH + flow.PortH/2, Wired: slices.ContainsFunc(g.Wires, func(w flow.Wire) bool { return w.From == n.ID && w.Out == p.ID })})
		}
		at[n.ID] = x
		d.Nodes = append(d.Nodes, x)
		d.W, d.H = max(d.W, n.X+flow.Wide+60), max(d.H, n.Y+x.H+60)
	}
	curve := func(x1, y1, x2, y2 int) string {
		b := max(36, min(120, (x2-x1)/2))
		if x2 < x1 {
			b = 90
		}
		return fmt.Sprintf("M%d %dC%d %d %d %d %d %d", x1, y1, x1+b, y1, x2-b, y2, x2, y2)
	}
	for _, w := range g.Wires {
		a, b := at[w.From], at[w.To]
		o, i := a.port(a.Out, w.Out), b.port(b.In, w.In)
		if o == nil || i == nil {
			continue
		}
		d.Wires = append(d.Wires, drawWire{ID: w.From + "." + w.Out + ">" + w.To + "." + w.In, K: o.K, From: a.N.ID, To: b.N.ID, Path: curve(a.N.X+o.X, a.N.Y+o.Y, b.N.X, b.N.Y+i.Y)})
	}
	for _, n := range g.Of("decide") {
		for _, id := range strings.Split(n.Get("offers"), ",") {
			if o := at[strings.TrimSpace(id)]; o != nil {
				o.Offered = n.Name
				x1, y1, x2, y2 := n.X+flow.Wide/2, n.Y+at[n.ID].H, o.N.X+flow.Wide/2, o.N.Y
				if y2 < y1 {
					y1, y2 = n.Y, o.N.Y+o.H
				}
				d.Wires = append(d.Wires, drawWire{ID: "offer" + id, Offer: true, From: n.ID, To: o.N.ID, Path: fmt.Sprintf("M%d %dC%d %d %d %d %d %d", x1, y1, x1, (y1+y2)/2, x2, (y1+y2)/2, x2, y2)})
			}
		}
	}
	for l, ids := range g.Loops() {
		f := drawFrame{X: 1 << 30, Y: 1 << 30, Label: fmt.Sprintf("Once for every row of “%s”, at most %s", g.Node(l).Name, g.Node(l).Get("limit"))}
		r, b := 0, 0
		for _, id := range ids {
			n := at[id]
			n.Loop = l
			f.X, f.Y, r, b = min(f.X, n.N.X), min(f.Y, n.N.Y), max(r, n.N.X+flow.Wide), max(b, n.N.Y+n.H)
		}
		if len(ids) > 0 {
			f.X, f.Y, f.W, f.H = f.X-14, f.Y-30, r-f.X+28, b-f.Y+44
			d.Frames = append(d.Frames, f)
			d.H = max(d.H, f.Y+f.H+20)
		}
	}
	return d
}

func says(g *flow.Graph, w *flow.Wire) string {
	a := g.Node(w.From)
	_, outs := a.Ports()
	for _, o := range outs {
		if o.ID == w.Out {
			return a.Name + ": " + o.Label
		}
	}
	return a.Name
}

// source is one output that could feed an input, or the reason why it cannot.
type source struct {
	Value, Label, Why string
	On                bool
}

type panelIn struct {
	drawPort
	Sources []source
	Refused []source
}

type panelSet struct {
	flow.Setting
	Value  string
	Hidden bool
	Picks  []source
}

// panel is everything about one block, for the side of the bench and for the list.
type panel struct {
	*drawNode
	Inputs   []panelIn
	Settings []panelSet
	Up, Down bool
}

// panelOf describes a block. Every output of the graph is tried at every input, so the page can say why something does not fit.
func (s *service) panelOf(g *flow.Graph, d *drawing, id string, ws int64) *panel {
	i := slices.IndexFunc(d.Nodes, func(n *drawNode) bool { return n.N.ID == id })
	if i < 0 {
		return nil
	}
	p := &panel{drawNode: d.Nodes[i]}
	for _, in := range p.In {
		x := panelIn{drawPort: in}
		w := g.Into(id, in.ID)
		for _, n := range g.Of(flow.Order...) {
			_, outs := n.Ports()
			for _, o := range outs {
				if n.ID == id {
					continue
				}
				src := source{Value: n.ID + "." + o.ID, Label: n.Name + ": " + o.Label}
				if w != nil && w.From == n.ID && w.Out == o.ID {
					src.On = true
				} else if err := g.Try(flow.Wire{From: n.ID, Out: o.ID, To: id, In: in.ID}); err != nil {
					src.Why = err.Error()
					x.Refused = append(x.Refused, src)
					continue
				}
				x.Sources = append(x.Sources, src)
			}
		}
		p.Inputs = append(p.Inputs, x)
	}
	for _, t := range p.Spec.Settings {
		x := panelSet{Setting: t, Value: p.N.Get(t.Key)}
		if k, vs, ok := strings.Cut(t.When, "="); ok {
			x.Hidden = !slices.Contains(strings.Split(vs, "|"), p.N.Get(k))
		}
		table := map[string]string{"connection": "SELECT name AS v FROM connections WHERE workspace_id=? ORDER BY name", "wording": "SELECT title AS v FROM wordings WHERE workspace_id=? ORDER BY title"}[t.Type]
		if table != "" {
			rs, _ := s.a.DB.All(table, ws)
			known := x.Value == ""
			for _, r := range rs {
				on := strings.EqualFold(r.S("v"), x.Value)
				known = known || on
				x.Picks = append(x.Picks, source{Value: r.S("v"), Label: r.S("v"), On: on})
			}
			if !known {
				x.Picks = append(x.Picks, source{Value: x.Value, Label: x.Value + " (does not exist here)", On: true})
			}
		}
		if t.Type == "blocks" {
			have := strings.Split(x.Value, ",")
			for _, n := range g.Nodes {
				if flow.Specs[n.Block].Offer {
					x.Picks = append(x.Picks, source{Value: n.ID, Label: n.Name, On: slices.Contains(have, n.ID)})
				}
			}
		}
		p.Settings = append(p.Settings, x)
	}
	return p
}
