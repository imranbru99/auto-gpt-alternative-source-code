package app

import (
	"errors"
	"fmt"
	"mime"
	"slices"
	"strconv"
	"strings"

	"github.com/imranbru99/auto-gpt-alternative-source-code/internal/flow"
	"github.com/imranbru99/auto-gpt-alternative-source-code/internal/platform"
)

func (s *service) runRoutes() {
	a := s.a
	a.Member("GET /app/agents/{id}/start", "editor", s.startPage)
	a.Member("POST /app/agents/{id}/start", "editor", s.startRun)
	a.Member("GET /app/journal", "viewer", s.journal)
	a.Member("GET /app/journal/{id}", "viewer", s.runPage)
	a.Member("POST /app/journal/{id}/stop", "editor", s.stopRun)
	a.Member("POST /app/journal/{id}/go", "editor", s.goOn)
	a.Member("POST /app/journal/{id}/settle", "editor", s.settle)
	a.Member("POST /app/journal/{id}/keep", "editor", s.keepCase)
	a.Member("GET /app/journal/{id}/files/{file}", "viewer", s.download)
	a.Member("GET /app/journal/{id}/table/{node}", "viewer", s.tableCSV)
	a.Member("GET /app/asks", "editor", s.asks)
	a.Member("POST /app/asks/{id}", "editor", s.answer)
}

var runStates = []string{"queued", "running", "waiting", "unsure", "failed", "stopped", "done"}

func (s *service) startPage(c *ctx) error {
	a, err := s.agent(c)
	if err != nil {
		return err
	}
	try := c.F("try") != "" || a.I("version") == 0 || a.S("state") != "on"
	doc := a.S("doc")
	if !try {
		r, err := s.release(s.a.DB, a.I("id"), a.I("version"))
		if err != nil || r == nil {
			return errors.Join(err, platform.ErrNotFound)
		}
		doc = r.S("doc")
	}
	g, err := flow.Parse(doc)
	if err != nil {
		return err
	}
	est, err := s.guess(a, g, 1)
	if err != nil {
		return err
	}
	return s.render(c, "start", Row{"Title": a.S("name"), "A": a, "Tab": "start", "Try": try, "Fields": g.Of("field"), "Found": g.Check(), "Est": est, "Reach": s.reach(c.WSID(), g), "Released": a.I("version") > 0 && a.S("state") == "on", "Once": platform.Token(8)})
}

func (s *service) startRun(c *ctx) error {
	a, err := s.agent(c)
	if err != nil {
		return err
	}
	if err := parse(c); err != nil {
		return err
	}
	try, origin, once := c.F("try") == "yes", "form", ""
	if try {
		origin = "try"
	}
	if x := c.F("once"); x != "" {
		once = fmt.Sprintf("form:%d:%d|%s", a.I("id"), c.UID(), platform.Trunc(60, x))
	}
	id, _, err := s.launch(a, c.UID(), origin, try, once, fromForm(c))
	if err != nil {
		return err
	}
	c.Audit("run.start", a.S("name"))
	return c.Go(fmt.Sprintf("/app/journal/%d", id), "")
}

// runOf loads a run that the person may see.
func (s *service) runOf(c *ctx) (Row, error) {
	see, args := seesRuns(c)
	r, err := s.a.DB.One("SELECT r.*,a.name AS agent,a.private,f.doc,u.name AS who FROM runs r JOIN agents a ON a.id=r.agent_id JOIN frozen f ON f.id=r.frozen_id LEFT JOIN users u ON u.id=r.created_by WHERE r.id=? AND r.workspace_id=? AND "+see, append([]any{c.ID("id"), c.WSID()}, args...)...)
	if err == nil && r == nil {
		err = platform.ErrNotFound
	}
	return r, err
}

func (s *service) journal(c *ctx) error {
	see, more := seesRuns(c)
	where, args, state := "r.workspace_id=? AND r.batch_id IS NULL AND "+see, append([]any{c.WSID()}, more...), c.F("state")
	if slices.Contains(runStates, state) {
		where, args = where+" AND r.state=?", append(args, state)
	} else {
		state = ""
	}
	agent, _ := strconv.ParseInt(c.F("agent"), 10, 64)
	if agent > 0 {
		where, args = where+" AND r.agent_id=?", append(args, agent)
	}
	pg, _ := strconv.ParseInt(c.F("page"), 10, 64)
	pg = min(max(1, pg), 1_000_000)
	rs, err := s.a.DB.All("SELECT r.id,r.state,r.origin,r.version,r.created_at,r.err,a.name AS agent,u.name AS who,(SELECT COALESCE(SUM(cost),0) FROM questions q WHERE q.run_id=r.id) AS cost FROM runs r JOIN agents a ON a.id=r.agent_id LEFT JOIN users u ON u.id=r.created_by WHERE "+where+" ORDER BY r.created_at DESC,r.id DESC LIMIT 31 OFFSET ?", append(args, (pg-1)*30)...)
	if err != nil {
		return err
	}
	next := len(rs) > 30
	if next {
		rs = rs[:30]
	}
	ls, err := s.a.DB.All("SELECT r.id,r.name,r.state,r.created_at,a.name AS agent,(SELECT COUNT(*) FROM runs x WHERE x.batch_id=r.id) AS total,(SELECT COUNT(*) FROM runs x WHERE x.batch_id=r.id AND x.state='done') AS done,(SELECT COUNT(*) FROM runs x WHERE x.batch_id=r.id AND x.state='failed') AS failed FROM batches r JOIN agents a ON a.id=r.agent_id WHERE r.workspace_id=? AND "+see+" ORDER BY r.id DESC LIMIT 8", append([]any{c.WSID()}, more...)...)
	if err != nil {
		return err
	}
	return s.render(c, "journal", Row{"Title": "Runs", "Rows": rs, "Lists": ls, "State": state, "Agent": agent, "Page": pg, "Prev": pg - 1, "Next": pg + 1, "More": next, "States": runStates})
}

// shown is a value cut down to what a page can carry.
type shown struct {
	Label string
	K     flow.Kind
	Text  string
	Cols  []string
	Rows  [][]string
	Total int
	Cut   bool
	There bool
	File  *flow.Blob
}

func show(label string, k flow.Kind, v flow.Value, there bool, rows int) shown {
	x := shown{Label: label, K: k, There: there}
	if !there {
		return x
	}
	x.K = v.Kind
	switch {
	case v.Blob != nil:
		x.File = v.Blob
	case v.Grid != nil:
		x.Cols, x.Rows, x.Total = v.Grid.Cols, v.Grid.Rows, len(v.Grid.Rows)
		if len(x.Rows) > rows {
			x.Rows, x.Cut = x.Rows[:rows], true
		}
	default:
		x.Text = v.Text
		if r := []rune(x.Text); len(r) > 20000 {
			x.Text, x.Cut = string(r[:20000]), true
		}
	}
	return x
}

type blockView struct {
	*drawNode
	In, Out   []shown
	Step      *flow.Step
	Iter, Of  int
	Nr        int
	Prev, Fol int
	Picks     []flow.Pick
	Questions []Row
	Sent, Ask Row
}

func (s *service) seen(run Row) (*flow.Graph, *flow.Seen, []*flow.Step, error) {
	g, err := flow.Parse(run.S("doc"))
	if err != nil {
		return nil, nil, nil, err
	}
	rs, err := s.a.DB.All("SELECT * FROM steps WHERE run_id=?", run.I("id"))
	if err != nil {
		return nil, nil, nil, err
	}
	steps, err := loadSteps(rs)
	if err != nil {
		return nil, nil, nil, err
	}
	return g, flow.Look(g, steps), steps, nil
}

// colour writes on every block of the drawing what became of it.
func colour(d *drawing, g *flow.Graph, seen *flow.Seen, steps []*flow.Step, running bool) {
	tally := map[string]map[string]int{}
	for _, st := range steps {
		if tally[st.Node] == nil {
			tally[st.Node] = map[string]int{}
		}
		tally[st.Node][st.State]++
	}
	for _, n := range d.Nodes {
		t := tally[n.N.ID]
		_, rows := seen.Loop(n.N.ID)
		n.State = "idle"
		for _, x := range []string{flow.Failed, flow.Unsure, flow.Waiting, flow.Done, flow.Skipped} {
			if t[x] > 0 {
				n.State = x
				break
			}
		}
		if n.State == flow.Done && running && t[flow.Done]+t[flow.Skipped] < rows {
			n.State = "running"
		}
		if n.Offered != "" {
			n.Count = "on offer"
		} else if rows > 0 {
			n.Count = fmt.Sprintf("%d of %d", t[flow.Done], rows)
			if t[flow.Failed] > 0 {
				n.Count += fmt.Sprintf(", %d failed", t[flow.Failed])
			}
		}
	}
	for i, w := range d.Wires {
		if w.Offer {
			continue
		}
		out := strings.TrimPrefix(strings.SplitN(w.ID, ">", 2)[0], w.From+".")
		if st := seen.Step(w.From, -1); st != nil && st.State == flow.Done {
			if _, ok := st.Out[out]; !ok && g.Node(w.From).Block != "each" {
				d.Wires[i].Dead = true
			}
		} else if l, _ := seen.Loop(w.From); l == "" {
			d.Wires[i].Dead = true
		}
	}
}

func (s *service) runPage(c *ctx) error {
	run, err := s.runOf(c)
	if err != nil {
		return err
	}
	g, seen, steps, err := s.seen(run)
	if err != nil {
		return err
	}
	id := run.I("id")
	d := draw(g)
	colour(d, g, seen, steps, run.S("state") == "running")
	var bv *blockView
	if node := c.F("n"); g.Node(node) != nil {
		if bv, err = s.blockView(run, g, seen, d, node, c.F("row")); err != nil {
			return err
		}
		bv.Selected = true
	}
	ins := []shown{}
	vals := fromJSON[map[string]flow.Value](run.S("inputs"))
	for _, n := range g.Of("field") {
		v, ok := vals[n.ID]
		ins = append(ins, show(n.Get("label"), flow.Text, v, ok, 5))
	}
	asks, err := s.openAsks(c, id)
	if err != nil {
		return err
	}
	unsure, bad := []Row{}, 0
	for _, st := range steps {
		if st.State == flow.Failed {
			bad++
		}
		if st.State == flow.Unsure && run.S("state") == flow.Unsure && len(unsure) < 20 {
			unsure = append(unsure, Row{"Node": st.Node, "Iter": st.Iter, "Nr": st.Iter + 1, "Name": g.Node(st.Node).Name, "Sent": g.Node(st.Node).Block == "send"})
		}
	}
	broken := g.Node(run.S("node"))
	return s.render(c, "run", Row{"Title": run.S("agent"), "R": run, "D": d, "V": bv, "Results": results(g, seen), "Inputs": ins, "Cost": s.a.DB.Int("SELECT COALESCE(SUM(cost),0) FROM questions WHERE run_id=?", id), "Held": s.a.DB.Int("SELECT COALESCE(SUM(reserved),0) FROM questions WHERE run_id=?", id), "Asks": asks, "OpenAsks": s.a.DB.Int("SELECT COUNT(*) FROM asks WHERE run_id=? AND state='open'", id), "Unsure": unsure, "Broken": broken, "RowErrs": bad, "Write": c.Can("editor") && !run.B("emptied")})
}

// result is what arrived at one block of the group “Results”.
type result struct {
	Node, Block, Title, Note string
	V                        shown
	File                     *flow.Blob
	Skipped                  bool
}

func results(g *flow.Graph, seen *flow.Seen) []result {
	out := []result{}
	for _, n := range g.Of("outtext", "outtable", "outvalue", "outfile") {
		v, there := seen.In(n.ID, "value", -1)
		st := seen.Step(n.ID, -1)
		r := result{Node: n.ID, Block: n.Block, Title: n.Get("title"), V: show("", flow.Text, v, there && st != nil && st.State == flow.Done, 50), Skipped: st != nil && st.State == flow.Skipped}
		if st != nil && n.Block == "outfile" {
			if f, ok := st.Out["file"]; ok {
				r.File, r.Note = f.Blob, st.Note
			}
		}
		out = append(out, r)
	}
	return out
}

func (s *service) blockView(run Row, g *flow.Graph, seen *flow.Seen, d *drawing, node, row string) (*blockView, error) {
	i := slices.IndexFunc(d.Nodes, func(n *drawNode) bool { return n.N.ID == node })
	v := &blockView{drawNode: d.Nodes[i], Iter: -1}
	if _, rows := seen.Loop(node); rows > 0 {
		k, _ := strconv.Atoi(row)
		v.Of, v.Iter = rows, min(max(k, 1), rows)-1
		if row == "" { // the first row with trouble is the most useful one
			for x := range rows {
				if st := seen.Step(node, x); st != nil && st.State != flow.Done && st.State != flow.Skipped {
					v.Iter = x
					break
				}
			}
		}
		if v.Nr = v.Iter + 1; v.Nr > 1 {
			v.Prev = v.Nr - 1
		}
		if v.Nr < rows {
			v.Fol = v.Nr + 1
		}
	}
	v.Step = seen.Step(node, v.Iter)
	in, out := g.Node(node).Ports()
	for _, p := range in {
		if g.Into(node, p.ID) != nil {
			x, ok := seen.In(node, p.ID, v.Iter)
			v.In = append(v.In, show(p.Label, p.Kind(), x, ok, 20))
		}
	}
	for _, p := range out {
		if g.Node(node).Block == "each" {
			break
		}
		var x flow.Value
		ok := false
		if v.Step != nil {
			x, ok = v.Step.Out[p.ID]
		}
		v.Out = append(v.Out, show(p.Label, p.Kind(), x, ok, 20))
	}
	id := run.I("id")
	ps, err := s.a.DB.All("SELECT doc FROM picks WHERE run_id=? AND node=? AND iter=? ORDER BY k", id, node, v.Iter)
	if err != nil {
		return nil, err
	}
	for _, p := range ps {
		v.Picks = append(v.Picks, fromJSON[flow.Pick](p.S("doc")))
	}
	if v.Questions, err = s.a.DB.All("SELECT state,tokens,cost,reserved,created_at FROM questions WHERE run_id=? AND node=? AND iter=? ORDER BY id", id, node, v.Iter); err != nil {
		return nil, err
	}
	if v.Sent, err = s.a.DB.One("SELECT target,state,status,once FROM sendings WHERE run_id=? AND node=? AND iter=? ORDER BY id DESC LIMIT 1", id, node, v.Iter); err != nil {
		return nil, err
	}
	v.Ask, err = s.a.DB.One("SELECT k.state,k.answered_at,u.name AS who FROM asks k LEFT JOIN users u ON u.id=k.answered_by WHERE k.run_id=? AND k.node=? AND k.iter=? ORDER BY k.id DESC LIMIT 1", id, node, v.Iter)
	return v, err
}

func (s *service) stopRun(c *ctx) error {
	run, err := s.runOf(c)
	if err != nil {
		return err
	}
	id := run.I("id")
	err = s.do(func(q query) error {
		if _, err := q.Exec("UPDATE runs SET stop=1 WHERE id=? AND state='running'", id); err != nil {
			return err
		}
		n, err := changed(q, "UPDATE runs SET state='stopped',ended_at=? WHERE id=? AND state IN ('queued','waiting','unsure')", platform.Now(), id)
		if err != nil || n == 0 {
			return err
		}
		_, err = q.Exec("UPDATE asks SET state='closed' WHERE run_id=? AND state='open'", id)
		return err
	})
	if err != nil {
		return err
	}
	c.Audit("run.stop", fmt.Sprint(id))
	return c.Go(fmt.Sprintf("/app/journal/%d", id), "Stopping. A question that is already with the model is still answered, and its answer is kept.")
}

func (s *service) goOn(c *ctx) error {
	run, err := s.runOf(c)
	if err != nil {
		return err
	}
	id := run.I("id")
	if run.B("emptied") {
		return fail("The contents of this run were deleted. Start a new one.")
	}
	g, err := flow.Parse(run.S("doc"))
	if err != nil {
		return err
	}
	err = s.do(func(q query) error {
		now, err := one(q, "SELECT state FROM runs WHERE id=?", id)
		if err != nil {
			return err
		}
		switch now.S("state") {
		case "failed", "stopped":
			return again(q, id)
		case "done":
			return rowsAgain(q, g, id)
		}
		return fail("This run cannot go on, because it is %s.", now.S("state"))
	})
	if err != nil {
		return err
	}
	c.Audit("run.go", fmt.Sprint(id))
	s.reopen(run.I("batch_id"))
	s.poke()
	return c.Go(fmt.Sprintf("/app/journal/%d", id), "Going on. What is done already is not done again.")
}

// rowsAgain repeats the rows of a loop that failed and were left out of a finished run.
func rowsAgain(q query, g *flow.Graph, id int64) error {
	bad := []string{}
	for _, n := range g.Nodes {
		k, err := count(q, "SELECT COUNT(*) FROM steps WHERE run_id=? AND node=? AND state='failed'", id, n.ID)
		if err != nil {
			return err
		}
		if k > 0 {
			bad = append(bad, n.ID)
		}
	}
	if len(bad) == 0 {
		return fail("Everything in this run worked.")
	}
	after := g.After(bad...)
	for n := range after {
		if b := g.Node(n); b.Block == "send" || b.Block == "person" {
			k, err := count(q, "SELECT COUNT(*) FROM steps WHERE run_id=? AND node=? AND iter=-1 AND state='done'", id, n)
			if err != nil {
				return err
			}
			if k > 0 {
				return fail("“%s” has already acted on the result without these rows. Start a new run for them.", b.Name)
			}
		}
	}
	if err := again(q, id); err != nil {
		return err
	}
	for n := range after { // what was built from the incomplete table is built again
		for _, x := range []string{"DELETE FROM steps WHERE run_id=? AND node=? AND iter=-1", "UPDATE questions SET state='old' WHERE run_id=? AND node=? AND iter=-1 AND state='back'", "DELETE FROM picks WHERE run_id=? AND node=? AND iter=-1"} {
			if _, err := q.Exec(x, id, n); err != nil {
				return err
			}
		}
	}
	return nil
}

// settle is the word of a person about a request whose outcome is unknown.
func (s *service) settle(c *ctx) error {
	run, err := s.runOf(c)
	if err != nil {
		return err
	}
	id, node := run.I("id"), c.F("node")
	iter, err := strconv.Atoi(c.F("iter"))
	if err != nil {
		return platform.ErrNotFound
	}
	g, err := flow.Parse(run.S("doc"))
	if err != nil {
		return err
	}
	n := g.Node(node)
	if n == nil {
		return platform.ErrNotFound
	}
	do, send := c.F("do"), n.Block == "send"
	err = s.do(func(q query) error {
		k, err := count(q, "SELECT COUNT(*) FROM steps t JOIN runs r ON r.id=t.run_id WHERE t.run_id=? AND t.node=? AND t.iter=? AND t.state='unsure' AND r.state='unsure'", id, node, iter)
		if err != nil {
			return err
		}
		if k == 0 {
			return fail("This has been settled already.")
		}
		switch {
		case send && do == "arrived":
			_, err = q.Exec("UPDATE sendings SET state='back',status=200,answer=? WHERE run_id=? AND node=? AND iter=? AND state='unsure'", platform.Trunc(4000, c.F("answer")), id, node, iter)
		case send && do == "again":
			_, err = q.Exec("UPDATE sendings SET state='again' WHERE run_id=? AND node=? AND iter=? AND state='unsure'", id, node, iter)
		case !send && do == "again": // what was set aside counts as spent, because it may well have been
			_, err = q.Exec("UPDATE questions SET state='old',cost=cost+reserved,reserved=0 WHERE run_id=? AND node=? AND iter=? AND state='unsure'", id, node, iter)
		default:
			err = fail("Choose what happened.")
		}
		if err != nil {
			return err
		}
		if _, err := q.Exec("DELETE FROM steps WHERE run_id=? AND node=? AND iter=?", id, node, iter); err != nil {
			return err
		}
		k, err = count(q, "SELECT COUNT(*) FROM steps WHERE run_id=? AND state='unsure'", id)
		if err != nil || k > 0 {
			return err
		}
		_, err = q.Exec("UPDATE runs SET state='queued',node='',err='' WHERE id=?", id)
		return err
	})
	if err != nil {
		return err
	}
	c.Audit("run.settle", fmt.Sprintf("%d %s %s", id, n.Name, do))
	s.reopen(run.I("batch_id"))
	s.poke()
	return c.Go(fmt.Sprintf("/app/journal/%d", id), "Noted.")
}

func attach(c *ctx, name, kind string, data []byte) error {
	h := c.W.Header()
	h.Set("Content-Type", kind)
	h.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	h.Set("Content-Security-Policy", "sandbox")
	h.Set("Cache-Control", "private, no-store")
	_, err := c.W.Write(data)
	return err
}

func (s *service) download(c *ctx) error {
	run, err := s.runOf(c)
	if err != nil {
		return err
	}
	f, err := s.a.DB.One("SELECT * FROM files WHERE id=? AND workspace_id=? AND (run_id=? OR batch_id=?)", c.ID("file"), c.WSID(), run.I("id"), run["batch_id"])
	if err != nil {
		return err
	}
	if f == nil {
		return platform.ErrNotFound
	}
	kind := "application/octet-stream"
	if f.S("mime") == "text/csv" || f.S("mime") == "text/plain" {
		kind = f.S("mime")
	}
	return attach(c, f.S("name"), kind, []byte(f.S("data")))
}

// tableCSV gives a table that arrived at a block. Cells that a spreadsheet would calculate are made harmless.
func (s *service) tableCSV(c *ctx) error {
	run, err := s.runOf(c)
	if err != nil {
		return err
	}
	g, seen, _, err := s.seen(run)
	if err != nil {
		return err
	}
	n := g.Node(c.R.PathValue("node"))
	if n == nil {
		return platform.ErrNotFound
	}
	in, _ := n.Ports()
	for _, p := range in {
		if v, ok := seen.In(n.ID, p.ID, -1); ok && v.Kind == flow.Table {
			return attach(c, flow.FileName(n.Get("title"))+".csv", "text/csv; charset=utf-8", append([]byte("\xef\xbb\xbf"), flow.WriteCSV(v.Grid, ',', true)...))
		}
	}
	return platform.ErrNotFound
}

// mayAnswer is the rule for who may see and answer a question.
const mayAnswer = "(k.who='starter' AND k.starter=? OR k.who='editor' OR k.who='manager' AND ?)"

func (s *service) openAsks(c *ctx, run int64) ([]Row, error) {
	if !c.Can("editor") {
		return nil, nil
	}
	see, more := seesRuns(c)
	where, args := "", []any{c.WSID(), c.UID(), c.Can("manager")}
	if run > 0 {
		where, args = " AND k.run_id=?", append(args, run)
	}
	rs, err := s.a.DB.All("SELECT k.*,a.name AS agent,r.batch_id,r.row_n,u.name AS starter_name FROM asks k JOIN runs r ON r.id=k.run_id JOIN agents a ON a.id=r.agent_id LEFT JOIN users u ON u.id=k.starter WHERE k.workspace_id=? AND k.state='open' AND "+mayAnswer+where+" AND "+see+" ORDER BY k.id LIMIT 60", append(args, more...)...)
	if err != nil {
		return nil, err
	}
	for _, r := range rs {
		var about flow.Value
		if err := unpack(r.S("about"), &about); err != nil {
			return nil, err
		}
		delete(r, "about")
		r["D"], r["About"], r["Nr"] = fromJSON[flow.Demand](r.S("doc")), show("", flow.Text, about, about.Kind != "", 30), r.I("iter")+1
	}
	return rs, nil
}

func (s *service) asks(c *ctx) error {
	rs, err := s.openAsks(c, 0)
	if err != nil {
		return err
	}
	old, err := s.a.DB.All("SELECT k.id,k.run_id,k.doc,k.answer,k.answered_at,a.name AS agent FROM asks k JOIN runs r ON r.id=k.run_id JOIN agents a ON a.id=r.agent_id WHERE k.workspace_id=? AND k.state='answered' AND k.answered_by=? ORDER BY k.answered_at DESC LIMIT 12", c.WSID(), c.UID())
	if err != nil {
		return err
	}
	for _, r := range old {
		r["D"], r["Said"] = fromJSON[flow.Demand](r.S("doc")), fromJSON[flow.Value](r.S("answer")).Text
	}
	return s.render(c, "asks", Row{"Title": "Questions for you", "Rows": rs, "Old": old, "Full": len(rs) == 60})
}

func (s *service) answer(c *ctx) error {
	see, more := seesRuns(c)
	k, err := s.a.DB.One("SELECT k.* FROM asks k JOIN runs r ON r.id=k.run_id JOIN agents a ON a.id=r.agent_id WHERE k.id=? AND k.workspace_id=? AND "+mayAnswer+" AND "+see, append([]any{c.ID("id"), c.WSID(), c.UID(), c.Can("manager")}, more...)...)
	if err != nil {
		return err
	}
	if k == nil {
		return platform.ErrNotFound
	}
	back := "/app/asks"
	if c.F("back") == "run" {
		back = fmt.Sprintf("/app/journal/%d", k.I("run_id"))
	}
	v, err := fromJSON[flow.Demand](k.S("doc")).Read(c.F("answer"))
	if err != nil {
		return c.Fail(back, told(err).Error())
	}
	err = s.do(func(q query) error {
		n, err := changed(q, "UPDATE asks SET state='answered',answer=?,answered_by=?,answered_at=? WHERE id=? AND state='open' AND due>?", toJSON(v), c.UID(), platform.Now(), k.I("id"), platform.Now())
		if err != nil {
			return err
		}
		if n == 0 {
			return fail("This question is no longer open. Somebody else answered it, or its time ran out.")
		}
		_, err = q.Exec("UPDATE runs SET state='queued' WHERE id=? AND state='waiting'", k.I("run_id"))
		return err
	})
	if err != nil {
		var ue platform.UserError
		if asUser(err, &ue) {
			return c.Fail(back, ue.Error())
		}
		return err
	}
	c.Audit("ask.answer", fmt.Sprintf("run %d", k.I("run_id")))
	s.reopen(s.a.DB.Int("SELECT batch_id FROM runs WHERE id=?", k.I("run_id")))
	s.poke()
	return c.Go(back, "Thank you. The run goes on.")
}

func asUser(err error, ue *platform.UserError) bool { return errors.As(err, ue) }
