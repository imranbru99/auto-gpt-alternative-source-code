package flow

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
)

// Where names one use of a block: the block, the row of its loop (or -1), and the number of the question.
type Where struct {
	Node string
	Iter int
	K    int
}

// Question goes to a language model.
type Question struct {
	System, User string
	Tokens       int   // longest answer
	Limit        int64 // most that all questions of this use may cost, in millionths of a dollar; 0 means no own limit
}

// Demand goes to a person.
type Demand struct {
	Text, Who string
	Kind      Kind
	Options   []string
	Days      int
	About     Value
}

// Parcel goes to another system.
type Parcel struct {
	Connection, Method, Path, Type string
	Body                           []byte
}

// Pick is one choice of a deciding block.
type Pick struct {
	Block  string            `json:"block"` // name of the block, or empty for the answer
	Why    string            `json:"why"`
	With   map[string]string `json:"with"`
	Result string            `json:"result"`
	No     bool              `json:"no,omitempty"` // it named something that it was not offered, so nothing was done
}

// World is everything outside of the graph.
type World interface {
	Today() time.Time
	Input(node string) (Value, bool)
	Load(b *Blob) ([]byte, error)
	Store(name, mime string, data []byte) (*Blob, error)
	Wording(title string) (string, error)
	Free(t time.Time) bool // a public holiday of the workspace
	Think(ctx context.Context, w Where, q Question) (string, error)
	Page(ctx context.Context, w Where, address string, hosts []string) (string, error)
	Send(ctx context.Context, w Where, p Parcel) (int, string, error)
	Person(ctx context.Context, w Where, d Demand) (Value, string, error)
	Picked(w Where, p Pick) error
	Recall(w Where) (*Pick, error)
	Stub(node string, iter int) (string, bool) // a written answer, used in tests instead of the outside
	Save(steps []*Step) error
	Stopped() bool
}

// Reasons why a run ends without being finished or broken.
var (
	ErrWait    = errors.New("waits for a person")
	ErrStopped = errors.New("stopped")
	ErrUnsure  = errors.New("the outcome of a request is unknown")
)

// Unusable marks a failure of a paid answer. Trying again needs a new answer.
type Unusable struct{ Problem }

// States of a step.
const (
	Done    = "done"
	Skipped = "skipped"
	Failed  = "failed"
	Waiting = "waiting"
	Unsure  = "unsure"
)

// Step is what one block did, once.
type Step struct {
	Node   string
	Iter   int
	State  string
	Out    map[string]Value
	Err    string
	Note   string
	Retire bool // the paid answer cannot be used
	Took   time.Duration
}

type key struct {
	node string
	iter int
}

// Outcome is the end of a run, or of a part of it.
type Outcome struct {
	State string // done, failed, waiting, unsure, stopped
	Node  string
	Err   string
}

// Limits of a run.
const maxHeld = 400 << 20

type engine struct {
	g     *Graph
	w     World
	p     *plan
	steps map[key]*Step
	fresh []*Step
	held  int
	lost  map[key]bool // rows of a loop that failed
}

// job is one use of a block while it runs.
type job struct {
	ctx  context.Context
	e    *engine
	n    *Node
	at   Where
	in   map[string]Value
	out  map[string]Value
	note string
	took time.Duration
}

func (j *job) text(k string) string { return j.in[k].Text }

func (j *job) give(k string, v Value) error {
	if j.out == nil {
		j.out = map[string]Value{}
	}
	if v.Kind == Table || v.Kind == RowK {
		if err := v.Check(); err != nil {
			return err
		}
	}
	if len(v.Text) > MaxText {
		return bad("The text is longer than 1 MB.")
	}
	j.out[k] = v
	return nil
}

// Run works through the graph. Steps that are already done are taken from old and not repeated.
func Run(ctx context.Context, g *Graph, w World, old []*Step) (Outcome, error) {
	if fs := g.Check(); len(fs) > 0 {
		return Outcome{State: Failed, Node: fs[0].Node, Err: fs[0].Text}, nil
	}
	p, err := g.plan()
	if err != nil {
		return Outcome{}, err
	}
	e := &engine{g: g, w: w, p: p, steps: map[key]*Step{}, lost: map[key]bool{}}
	for _, s := range old {
		if s.State == Done || s.State == Skipped || s.State == Failed {
			e.steps[key{s.Node, s.Iter}] = s
		}
	}
	end := Outcome{State: Done}
	worse := func(o Outcome) {
		order := []string{Done, Waiting, Unsure, "stopped", Failed}
		if slices.Index(order, o.State) > slices.Index(order, end.State) {
			end = o
		}
	}
	for _, n := range p.order {
		if p.owner[n.ID] != "" {
			continue
		}
		var o Outcome
		switch l := p.loop[n.ID]; {
		case n.Block == "collect":
			o, err = e.collect(n)
		case l != "":
			o, err = e.body(ctx, n, g.Node(l))
		default:
			var j *job
			if j, o, err = e.ready(ctx, n, -1); j != nil && err == nil {
				o, err = e.finish(j)
			}
			if err == nil && n.Block == "each" {
				e.open(n)
			}
		}
		if err != nil {
			_ = e.flush()
			return Outcome{}, err
		}
		if worse(o); o.State == Failed || o.State == "stopped" {
			break
		}
	}
	return end, e.flush()
}

func (e *engine) flush() error {
	if len(e.fresh) == 0 {
		return nil
	}
	err := e.w.Save(e.fresh)
	e.fresh = nil
	return err
}

func (e *engine) keep(s *Step) error {
	e.steps[key{s.Node, s.Iter}] = s
	for _, v := range s.Out {
		e.held += v.Bytes()
	}
	e.fresh = append(e.fresh, s)
	if len(e.fresh) >= 400 {
		return e.flush()
	}
	return nil
}

// input finds the value at one input. The second answer is false when the value is not there (yet).
func (e *engine) input(n *Node, port string, iter int) (v Value, wired, there bool, state string) {
	w := e.g.Into(n.ID, port)
	if w == nil {
		return v, false, false, ""
	}
	it := -1
	if e.p.loop[w.From] != "" && e.g.Node(w.From).Block != "collect" || e.g.Node(w.From).Block == "each" {
		it = iter
	}
	s := e.steps[key{w.From, it}]
	if s == nil {
		return v, true, false, Waiting
	}
	if s.State != Done {
		return v, true, false, s.State
	}
	v, there = s.Out[w.Out]
	return v, true, there, Skipped
}

// ready prepares one use of a block. Without a job there is nothing to do, and the outcome says why.
func (e *engine) ready(ctx context.Context, n *Node, iter int) (*job, Outcome, error) {
	if s := e.steps[key{n.ID, iter}]; s != nil {
		if s.State == Failed {
			return nil, Outcome{State: Failed, Node: n.ID, Err: s.Err}, nil
		}
		return nil, Outcome{State: Done}, nil
	}
	if e.w.Stopped() || ctx.Err() != nil {
		return nil, Outcome{State: "stopped", Node: n.ID}, nil
	}
	j := &job{ctx: ctx, e: e, n: n, at: Where{n.ID, iter, 0}, in: map[string]Value{}}
	ins, _ := n.Ports()
	skip := func(note string) (*job, Outcome, error) {
		return nil, Outcome{State: Done}, e.keep(&Step{Node: n.ID, Iter: iter, State: Skipped, Note: note})
	}
	for _, p := range ins {
		v, wired, there, state := e.input(n, p.ID, iter)
		switch {
		case there:
			j.in[p.ID] = v
		case wired && (state == Waiting || state == Unsure):
			return nil, Outcome{State: state, Node: n.ID}, nil
		case !p.Optional:
			return skip("Nothing arrived at “" + p.Label + "”.")
		}
	}
	if n.Block == "first" && len(j.in) == 0 {
		return skip("Nothing arrived.")
	}
	return j, Outcome{}, nil
}

// run does what the block is there for. Several uses may work at the same time.
func (j *job) run() (err error) {
	start := time.Now()
	defer func() { j.took = time.Since(start) }()
	if j.n.Block == "each" {
		return j.each()
	}
	return Specs[j.n.Block].run(j)
}

// finish works and writes down what came of it.
func (e *engine) finish(j *job) (Outcome, error) {
	if Specs[j.n.Block].Out != "" { // what happened before must be stored before anything leaves
		if err := e.flush(); err != nil {
			return Outcome{}, err
		}
	}
	return e.note(j, j.run())
}

func (e *engine) note(j *job, err error) (Outcome, error) {
	n, s := j.n, &Step{Node: j.n.ID, Iter: j.at.Iter, Took: j.took}
	_, outs := n.Ports()
	if err == nil {
		for k, v := range j.out {
			if Specs[n.Block].Group == "Results" {
				continue
			}
			if p := find(outs, k); p == nil || p.Kind() != v.Kind {
				return Outcome{}, fmt.Errorf("block %s gives %s as %s", n.Block, k, v.Kind)
			}
		}
		if e.held > maxHeld {
			err = bad("The run holds too much data at once. Choose fewer columns or rows early on.")
		}
	}
	var un Unusable
	var p Problem
	switch {
	case err == nil:
		s.State, s.Out, s.Note = Done, j.out, j.note
		return Outcome{State: Done}, e.keep(s)
	case errors.Is(err, ErrWait), errors.Is(err, ErrUnsure):
		s.State, s.Note = Waiting, j.note
		if errors.Is(err, ErrUnsure) {
			s.State = Unsure
		}
		return Outcome{State: s.State, Node: n.ID}, e.keep(s)
	case errors.Is(err, ErrStopped):
		return Outcome{State: "stopped", Node: n.ID}, nil
	case errors.As(err, &un):
		s.State, s.Err, s.Retire, s.Note = Failed, un.Error(), true, j.note
	case errors.As(err, &p):
		s.State, s.Err, s.Note = Failed, p.Error(), j.note
	default:
		return Outcome{}, err
	}
	return Outcome{State: Failed, Node: n.ID, Err: s.Err}, e.keep(s)
}

func (j *job) each() error {
	t := j.in["table"].Grid
	limit := j.number("limit", 200)
	if len(t.Rows) > limit {
		if j.n.Get("over") != "cut" {
			return bad("The table has %d rows, but this loop takes at most %d.", len(t.Rows), limit)
		}
		j.note = fmt.Sprintf("Took the first %d of %d rows.", limit, len(t.Rows))
	}
	return nil
}

// rows returns the rows that a loop goes through.
func (e *engine) rows(n *Node) *Grid {
	v, _, _, _ := e.input(n, "table", -1)
	limit := (&job{n: n}).number("limit", 200)
	g := &Grid{Cols: v.Grid.Cols, Rows: v.Grid.Rows}
	if len(g.Rows) > limit {
		g.Rows = g.Rows[:limit]
	}
	return g
}

// open puts the rows of a loop where the blocks behind it look for them.
func (e *engine) open(n *Node) {
	if s := e.steps[key{n.ID, -1}]; s == nil || s.State != Done {
		return
	}
	t := e.rows(n)
	for i, r := range t.Rows {
		e.steps[key{n.ID, i}] = &Step{Node: n.ID, Iter: i, State: Done, Out: map[string]Value{"row": R(t.Cols, r), "nr": {Kind: Number, Text: fmt.Sprint(i + 1)}}}
	}
}

// Together is how many rows of a loop may ask a model or read a page at the same time.
const Together = 4

// body runs one block of a loop for every row. Rows do not depend on each other, so one that waits does not hold up the rest.
func (e *engine) body(ctx context.Context, n, loop *Node) (Outcome, error) {
	head := e.steps[key{loop.ID, -1}]
	if head == nil {
		return Outcome{State: Waiting, Node: n.ID}, nil
	}
	if head.State != Done {
		return Outcome{State: Done}, nil
	}
	rows, end := len(e.rows(loop).Rows), Outcome{State: Done}
	take := func(i int, o Outcome) bool { // false ends the block
		switch o.State {
		case "stopped":
			end = o
			return false
		case Failed:
			if loop.Get("wrong") != "skip" {
				o.Err = fmt.Sprintf("Row %d: %s", i+1, o.Err)
				end = o
				return false
			}
			e.lost[key{loop.ID, i}] = true
		case Waiting, Unsure:
			if end.State != Unsure {
				end = o
			}
		}
		return true
	}
	size := 1
	if o := Specs[n.Block].Out; o == "model" || o == "web" {
		size = Together
	}
	for i := 0; i < rows; {
		jobs := []*job{}
		for ; i < rows && len(jobs) < size; i++ {
			if e.lost[key{loop.ID, i}] {
				continue
			}
			j, o, err := e.ready(ctx, n, i)
			if err != nil {
				return o, err
			}
			if j != nil {
				jobs = append(jobs, j)
			} else if !take(i, o) {
				return end, nil
			}
		}
		if len(jobs) > 0 && Specs[n.Block].Out != "" {
			if err := e.flush(); err != nil {
				return end, err
			}
		}
		errs := make([]error, len(jobs))
		if len(jobs) == 1 {
			errs[0] = jobs[0].run()
		} else {
			var wg sync.WaitGroup
			for k := range jobs {
				wg.Add(1)
				go func() {
					defer wg.Done()
					defer func() {
						if v := recover(); v != nil {
							errs[k] = fmt.Errorf("block %s: %v", n.Block, v)
						}
					}()
					errs[k] = jobs[k].run()
				}()
			}
			wg.Wait()
		}
		on := true
		var broken error
		for k, j := range jobs {
			o, err := e.note(j, errs[k])
			if err != nil {
				broken = err
			} else if on {
				on = take(j.at.Iter, o)
			}
		}
		if broken != nil || !on {
			return end, broken
		}
	}
	return end, nil
}

func (e *engine) collect(n *Node) (Outcome, error) {
	if s := e.steps[key{n.ID, -1}]; s != nil {
		if s.State == Failed {
			return Outcome{State: Failed, Node: n.ID, Err: s.Err}, nil
		}
		return Outcome{State: Done}, nil
	}
	loop := e.g.Node(e.p.loop[n.ID])
	s := &Step{Node: n.ID, Iter: -1, State: Done}
	head := e.steps[key{loop.ID, -1}]
	if head == nil {
		return Outcome{State: Waiting, Node: n.ID}, nil
	}
	if head.State != Done {
		s.State, s.Note = Skipped, "The loop did not run."
		return Outcome{State: Done}, e.keep(s)
	}
	src := e.rows(loop)
	ins, _ := n.Ports()
	cols := names(n.Get("columns"))
	out := &Grid{Rows: [][]string{}}
	failed := &Grid{Cols: []string{"Row", "Block", "Reason"}, Rows: [][]string{}}
	var rowCols []string
	if v, _, there, _ := e.input(n, "row", 0); there {
		rowCols = v.Grid.Cols
	}
	left := 0
	for i := range src.Rows {
		wrong := false
		for _, b := range e.p.body[loop.ID] {
			if st := e.steps[key{b.ID, i}]; st != nil && st.State == Failed {
				failed.Rows = append(failed.Rows, []string{fmt.Sprint(i + 1), b.Name, st.Err})
				wrong = true
				break
			}
		}
		if wrong {
			continue
		}
		cells, any, wiredAny := []string{}, false, false
		var rowCells []string
		for _, p := range ins {
			v, wired, there, state := e.input(n, p.ID, i)
			if wired && !there && (state == Waiting || state == Unsure) {
				return Outcome{State: state, Node: n.ID}, nil
			}
			wiredAny, any = wiredAny || wired, any || there
			if p.ID == "row" {
				if there {
					if rowCols == nil {
						rowCols = v.Grid.Cols
					}
					rowCells = make([]string, len(rowCols))
					for c, name := range rowCols {
						rowCells[c], _ = v.Cell(name)
					}
				}
				continue
			}
			cells = append(cells, v.Text)
		}
		if wiredAny && !any {
			left++
			continue
		}
		if rowCells == nil {
			rowCells = make([]string, len(rowCols))
		}
		out.Rows = append(out.Rows, append(rowCells, cells...))
	}
	out.Cols = heads(append(slices.Clone(rowCols), cols...))
	for i, r := range out.Rows { // rows from before the first one with cells
		for len(r) < len(out.Cols) {
			r = append(make([]string, len(out.Cols)-len(r)), r...)
		}
		out.Rows[i] = r
	}
	if left > 0 {
		s.Note = fmt.Sprintf("%d rows were skipped, because nothing arrived from them.", left)
	}
	g := G(out)
	if err := g.Check(); err != nil {
		s.State, s.Err = Failed, err.Error()
		return Outcome{State: Failed, Node: n.ID, Err: s.Err}, e.keep(s)
	}
	s.Out = map[string]Value{"table": g, "failed": G(failed)}
	return Outcome{State: Done}, e.keep(s)
}

// Estimate is what a run may cost, counted in tokens.
type Estimate struct {
	Calls, Tokens int64 // likely
	MostCalls     int64
	MostTokens    int64
	Cents         float64 // own limits of deciding blocks lower the most
	Loops         bool    // the count depends on the number of rows
}

// Tokens guesses the tokens of a text. Real counts differ from model to model.
func Tokens(s string) int64 { return int64(len(s)/3 + 8) }

// Guess estimates the questions to a model. rows is the likely number of rows in a loop, or 0 when it is not known.
func (g *Graph) Guess(rows int) Estimate {
	est := Estimate{}
	p, err := g.plan()
	if err != nil {
		return est
	}
	for _, n := range p.order {
		if Specs[n.Block].Out != "model" {
			continue
		}
		times, most := int64(1), int64(1)
		if l := p.loop[n.ID]; l != "" {
			most = int64((&job{n: g.Node(l)}).number("limit", 200))
			times = min(most, 10)
			if rows > 0 {
				times = min(int64(rows), most)
			}
			est.Loops = true
		}
		j := &job{n: n}
		fix := Tokens(n.Get("task") + n.Get("fields") + n.Get("options") + strings.Repeat("x", 900))
		answer, read := int64(j.number("tokens", 600)), int64(j.number("most", 8000))/3
		calls, mostCalls := int64(1), int64(2)
		switch n.Block {
		case "write":
			mostCalls = 1
		case "decide":
			mostCalls = int64(j.number("steps", 6)) + 2
			calls = min(3, mostCalls)
		}
		est.Calls += times * calls
		est.MostCalls += most * mostCalls
		est.Tokens += times * calls * (fix + min(read, 400) + min(answer, 200))
		est.MostTokens += most * mostCalls * (fix + read + answer)
	}
	return est
}

// Seen lets a page look into a run afterwards.
type Seen struct{ e *engine }

// Look prepares the steps of a run for reading.
func Look(g *Graph, steps []*Step) *Seen {
	p, err := g.plan()
	if err != nil {
		p = &plan{loop: map[string]string{}, body: map[string][]*Node{}, owner: map[string]string{}}
	}
	e := &engine{g: g, p: p, steps: map[key]*Step{}, lost: map[key]bool{}}
	for _, s := range steps {
		e.steps[key{s.Node, s.Iter}] = s
	}
	for _, n := range g.Of("each") {
		if v, _, there, _ := e.input(n, "table", -1); there && v.Grid != nil {
			e.open(n)
		}
	}
	return &Seen{e}
}

// Step returns what a block did, or nil.
func (s *Seen) Step(node string, iter int) *Step { return s.e.steps[key{node, iter}] }

// Loop returns the loop to which a block belongs, and the number of its rows.
func (s *Seen) Loop(node string) (string, int) {
	l, n := s.e.p.loop[node], s.e.g.Node(node)
	if l == "" || n == nil || n.Block == "collect" {
		return "", 0
	}
	if h := s.e.steps[key{l, -1}]; h == nil || h.State != Done {
		return l, 0
	}
	if v, _, there, _ := s.e.input(s.e.g.Node(l), "table", -1); !there || v.Grid == nil {
		return l, 0
	}
	return l, len(s.e.rows(s.e.g.Node(l)).Rows)
}

// In returns the value that arrived at an input.
func (s *Seen) In(node, port string, iter int) (Value, bool) {
	n := s.e.g.Node(node)
	if n == nil {
		return Value{}, false
	}
	v, _, there, _ := s.e.input(n, port, iter)
	return v, there
}

// After lists the blocks that depend on others, directly or not, and the others themselves.
func (g *Graph) After(nodes ...string) map[string]bool {
	out := map[string]bool{}
	for len(nodes) > 0 {
		id := nodes[0]
		nodes = nodes[1:]
		if out[id] {
			continue
		}
		out[id] = true
		for _, w := range g.Wires {
			if w.From == id {
				nodes = append(nodes, w.To)
			}
		}
		if d := g.offered()[id]; d != "" {
			nodes = append(nodes, d)
		}
	}
	return out
}

// Diff says in words how b differs from a.
func Diff(a, b *Graph) []string {
	out := []string{}
	for _, n := range b.Nodes {
		o := a.Node(n.ID)
		if o == nil || o.Block != n.Block {
			out = append(out, fmt.Sprintf("New block “%s” (%s).", n.Name, Specs[n.Block].Name))
			continue
		}
		if o.Name != n.Name {
			out = append(out, fmt.Sprintf("“%s” is now called “%s”.", o.Name, n.Name))
		}
		for _, s := range Specs[n.Block].Settings {
			if x, y := o.Get(s.Key), n.Get(s.Key); x != y {
				out = append(out, fmt.Sprintf("“%s”, %s: from “%s” to “%s”.", n.Name, s.Label, clip(x, 120), clip(y, 120)))
			}
		}
	}
	for _, n := range a.Nodes {
		if o := b.Node(n.ID); o == nil || o.Block != n.Block {
			out = append(out, fmt.Sprintf("“%s” is gone.", n.Name))
		}
	}
	port := func(g *Graph, id, p string, in bool) string {
		n := g.Node(id)
		i, o := n.Ports()
		if !in {
			i = o
		}
		if x := find(i, p); x != nil {
			return "“" + n.Name + ": " + x.Label + "”"
		}
		return "“" + n.Name + "”"
	}
	for _, x := range []struct {
		g, other *Graph
		say      string
	}{{b, a, "New wire from %s to %s."}, {a, b, "The wire from %s to %s is gone."}} {
		for _, w := range x.g.Wires {
			if !slices.Contains(x.other.Wires, w) && (x.other.Node(w.From) != nil && x.other.Node(w.To) != nil || x.g == b) {
				out = append(out, fmt.Sprintf(x.say, port(x.g, w.From, w.Out, false), port(x.g, w.To, w.In, true)))
			}
		}
	}
	return out
}
