package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/imranbru99/auto-gpt-alternative-source-code/internal/flow"
	"github.com/imranbru99/auto-gpt-alternative-source-code/internal/platform"
)

func (s *service) caseRoutes() {
	a := s.a
	a.Member("GET /app/agents/{id}/tests", "viewer", s.casesPage)
	a.Member("POST /app/agents/{id}/tests", "editor", s.runCases)
	a.Member("GET /app/agents/{id}/tests/{case}", "editor", s.casePage)
	a.Member("POST /app/agents/{id}/tests/{case}", "editor", s.saveCase)
	a.Member("POST /app/agents/{id}/tests/{case}/delete", "editor", s.deleteCase)
	a.Member("GET /app/agents/{id}/versions", "viewer", s.versions)
	a.Member("POST /app/agents/{id}/release", "manager", s.publish)
}

// given is one value for a form field of a test.
type given struct {
	Text string `json:"text,omitempty"`
	File string `json:"file,omitempty"`
	Data []byte `json:"data,omitempty"`
}

// want is one expectation: what has to arrive at a result.
type want struct {
	Node  string `json:"node"`
	How   string `json:"how"` // is, contains, lacks, rows, nothing
	Value string `json:"value"`
}

// kase is a test. Blocks that reach outside answer with what is written down here, so a test costs nothing and sends nothing.
type kase struct {
	Name  string            `json:"name"`
	Day   string            `json:"day"`
	In    map[string]given  `json:"in"`
	Stubs map[string]string `json:"stubs"`
	Want  []want            `json:"want"`
}

// stage is the world of a test.
type stage struct {
	s     *service
	ws    int64
	k     kase
	free  map[string]bool
	day   time.Time
	mu    sync.Mutex
	files map[int64][]byte
	steps []*flow.Step
	end   time.Time
}

func (t *stage) Today() time.Time { return t.day }

func (t *stage) Input(node string) (flow.Value, bool) {
	g, ok := t.k.In[node]
	if !ok {
		return flow.Value{}, false
	}
	if g.File != "" {
		id := int64(len(t.files) + 1)
		t.files[id] = g.Data
		return flow.Value{Kind: flow.File, Blob: &flow.Blob{ID: id, Name: g.File, Size: int64(len(g.Data))}}, true
	}
	return flow.Value{Kind: "typed", Text: g.Text}, true
}

func (t *stage) Load(b *flow.Blob) ([]byte, error) { return t.files[b.ID], nil }

func (t *stage) Store(name, mime string, data []byte) (*flow.Blob, error) {
	id := int64(len(t.files) + 1)
	t.files[id] = data
	return &flow.Blob{ID: id, Name: name, Size: int64(len(data))}, nil
}

func (t *stage) Wording(title string) (string, error) { return wording(t.s, t.ws, title) }
func (t *stage) Free(d time.Time) bool                { return t.free[d.Format("2006-01-02")] }

const noAnswer = flow.Problem("In a test nothing leaves the workspace. Write down in the test what this block answers.")

func (t *stage) Think(context.Context, flow.Where, flow.Question) (string, error) {
	return "", noAnswer
}
func (t *stage) Page(context.Context, flow.Where, string, []string) (string, error) {
	return "", noAnswer
}
func (t *stage) Send(context.Context, flow.Where, flow.Parcel) (int, string, error) {
	return 0, "", noAnswer
}
func (t *stage) Person(context.Context, flow.Where, flow.Demand) (flow.Value, string, error) {
	return flow.Value{}, "", noAnswer
}
func (t *stage) Picked(flow.Where, flow.Pick) error        { return nil }
func (t *stage) Recall(flow.Where) (*flow.Pick, error)     { return nil, nil }
func (t *stage) Save(steps []*flow.Step) error             { t.steps = append(t.steps, steps...); return nil }
func (t *stage) Stopped() bool                             { return time.Now().After(t.end) }
func (t *stage) Stub(node string, iter int) (string, bool) { return stub(t.k.Stubs, node, iter) }

// stub finds the written answer of a block. Several answers, one for each row, are divided by a line of three dashes.
func stub(m map[string]string, node string, iter int) (string, bool) {
	s, ok := m[node]
	if !ok || strings.TrimSpace(s) == "" {
		return "", false
	}
	parts := strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n---\n")
	return strings.TrimSpace(parts[max(0, iter)%len(parts)]), true
}

// play runs a test in memory.
func (s *service) play(ws int64, g *flow.Graph, k kase) (*stage, flow.Outcome, error) {
	day, err := flow.ParseDate(k.Day)
	if err != nil {
		return nil, flow.Outcome{}, err
	}
	t := &stage{s: s, ws: ws, k: k, free: s.holidays(ws), day: day, files: map[int64][]byte{}, end: time.Now().Add(20 * time.Second)}
	typed := map[string]flow.Value{}
	for _, n := range g.Of("field") {
		v, ok := t.Input(n.ID)
		if ok && v.Kind == "typed" {
			if strings.TrimSpace(v.Text) == "" {
				continue
			}
			if v, err = n.Fill(v.Text); err != nil {
				return t, flow.Outcome{State: flow.Failed, Err: "“" + n.Get("label") + "”: " + err.Error()}, nil
			}
		}
		if ok {
			typed[n.ID] = v
		}
	}
	o, err := flow.Run(s.bg, g, &typedStage{t, typed}, nil)
	return t, o, err
}

type typedStage struct {
	*stage
	in map[string]flow.Value
}

func (t *typedStage) Input(node string) (flow.Value, bool) { v, ok := t.in[node]; return v, ok }

// judge plays a test and compares. The answer is empty when everything is as expected.
func (s *service) judge(ws int64, g *flow.Graph, k kase) string {
	t, o, err := s.play(ws, g, k)
	if err != nil {
		var p flow.Problem
		if errors.As(err, &p) {
			return p.Error()
		}
		return "The test broke off because of a problem in the server."
	}
	if o.State == "stopped" {
		return "The test took longer than 20 seconds."
	}
	if o.State != flow.Done {
		return "The run did not reach its end: " + o.Err
	}
	seen, wrong := flow.Look(g, t.steps), []string{}
	for _, w := range k.Want {
		n := g.Node(w.Node)
		if n == nil || flow.Specs[n.Block].Group != "Results" {
			wrong = append(wrong, "The test expects something of a result that is no longer there.")
			continue
		}
		title := n.Get("title")
		v, there := seen.In(n.ID, "value", -1)
		st := seen.Step(n.ID, -1)
		there = there && st != nil && st.State == flow.Done
		if w.How == "nothing" {
			if there {
				wrong = append(wrong, fmt.Sprintf("“%s” should not arrive, but it did.", title))
			}
			continue
		}
		if !there {
			wrong = append(wrong, fmt.Sprintf("“%s” did not arrive.", title))
			continue
		}
		got := norm(v.Plain())
		if n.Block == "outfile" {
			if text, _, err := flow.Decode(t.files[st.Out["file"].Blob.ID], "auto"); err == nil {
				got = norm(text)
			}
		}
		exp := norm(w.Value)
		ok := false
		switch w.How {
		case "contains":
			ok = strings.Contains(got, exp)
		case "lacks":
			ok = !strings.Contains(got, exp)
		case "rows":
			got = "0"
			if v.Grid != nil {
				got = fmt.Sprint(len(v.Grid.Rows))
			}
			ok = got == exp
		default:
			ok = got == exp
		}
		if !ok {
			wrong = append(wrong, fmt.Sprintf("“%s” should %s “%s”, but it is “%s”.", title, map[string]string{"contains": "contain", "lacks": "not contain", "rows": "have this many rows:"}[w.How]+map[bool]string{true: "be", false: ""}[w.How == "is"], platform.Trunc(300, exp), platform.Trunc(500, got)))
		}
	}
	return strings.Join(wrong, "\n")
}

func norm(s string) string { return strings.TrimSpace(strings.ReplaceAll(s, "\r\n", "\n")) }

// check plays every test against the draft and writes the verdicts down, together with the graph they are about.
func (s *service) check(a Row, g *flow.Graph) (good, all int, err error) {
	rs, err := s.a.DB.All("SELECT * FROM cases WHERE agent_id=? ORDER BY id", a.I("id"))
	if err != nil {
		return 0, 0, err
	}
	sum := g.Sum()
	for _, r := range rs {
		say := s.judge(a.I("workspace_id"), g, fromJSON[kase](r.S("doc")))
		if say == "" {
			good++
		}
		if _, err := s.a.DB.Run("INSERT OR REPLACE INTO verdicts(case_id,workspace_id,sum,ok,detail,created_at) SELECT id,workspace_id,?,?,?,? FROM cases WHERE id=? AND doc=?", sum, say == "", say, platform.Now(), r.I("id"), r.S("doc")); err != nil {
			return 0, 0, err
		}
	}
	return good, len(rs), nil
}

func (s *service) casesPage(c *ctx) error {
	a, err := s.agent(c)
	if err != nil {
		return err
	}
	g, err := flow.Parse(a.S("doc"))
	if err != nil {
		return err
	}
	rs, err := s.a.DB.All("SELECT k.id,k.name,k.doc,v.ok,v.detail,v.created_at AS tried FROM cases k LEFT JOIN verdicts v ON v.case_id=k.id AND v.sum=? WHERE k.agent_id=? ORDER BY k.id", g.Sum(), a.I("id"))
	if err != nil {
		return err
	}
	good := 0
	for _, r := range rs {
		k := fromJSON[kase](r.S("doc"))
		r["Wants"], r["Day"] = len(k.Want), k.Day
		delete(r, "doc")
		if r["tried"] != nil && r.B("ok") {
			good++
		}
	}
	return s.render(c, "cases", Row{"Title": a.S("name"), "A": a, "Tab": "tests", "Rows": rs, "Good": good, "Found": g.Check(), "Write": c.Can("editor")})
}

func (s *service) runCases(c *ctx) error {
	a, err := s.agent(c)
	if err != nil {
		return err
	}
	if !s.a.Allow(fmt.Sprintf("tests:%d", c.WSID()), 30, time.Minute) {
		return fail("Too many test runs in one minute. Wait a moment.")
	}
	g, err := flow.Parse(a.S("doc"))
	if err != nil {
		return err
	}
	good, all, err := s.check(a, g)
	if err != nil {
		return err
	}
	to := fmt.Sprintf("/app/agents/%d/tests", a.I("id"))
	if all == 0 {
		return c.Fail(to, "There are no tests yet.")
	}
	if good < all {
		return c.Fail(to, fmt.Sprintf("%d of %d tests do not pass.", all-good, all))
	}
	return c.Go(to, fmt.Sprintf("All %d tests pass.", all))
}

type stubField struct{ ID, Name, What, Value string }

func (s *service) casePage(c *ctx) error {
	a, err := s.agent(c)
	if err != nil {
		return err
	}
	g, err := flow.Parse(a.S("doc"))
	if err != nil {
		return err
	}
	k, id := kase{Day: s.today(c.UID())}, c.R.PathValue("case")
	if id != "add" {
		r, err := s.a.DB.One("SELECT * FROM cases WHERE id=? AND agent_id=?", c.ID("case"), a.I("id"))
		if err != nil {
			return err
		}
		if r == nil {
			return platform.ErrNotFound
		}
		k = fromJSON[kase](r.S("doc"))
	}
	fields := []Row{}
	for _, n := range g.Of("field") {
		fields = append(fields, Row{"N": n, "V": k.In[n.ID]})
	}
	stubs := []stubField{}
	for _, n := range g.Nodes {
		if w := asksOutside(n); w != "" {
			stubs = append(stubs, stubField{n.ID, n.Name, w, k.Stubs[n.ID]})
		}
	}
	wants := []Row{}
	for _, n := range g.Of("outtext", "outtable", "outvalue", "outfile") {
		x := want{Node: n.ID}
		for _, w := range k.Want {
			if w.Node == n.ID {
				x = w
			}
		}
		wants = append(wants, Row{"N": n, "W": x})
	}
	return s.render(c, "case", Row{"Title": a.S("name"), "A": a, "Tab": "tests", "K": k, "ID": id, "Fields": fields, "Stubs": stubs, "Wants": wants})
}

// asksOutside says what has to be written down for a block in a test, or nothing.
func asksOutside(n *flow.Node) string {
	switch n.Block {
	case "write", "decide":
		return "The text that the model answers."
	case "fields":
		return "One line for each field, such as Name: Mia Berg."
	case "choose":
		return "One of the answers: " + strings.Join(n.Choices(), ", ") + "."
	case "person":
		return "What the person answers, for example yes."
	case "page":
		return "The text of the page."
	case "send":
		return "What the other system answers."
	}
	return ""
}

func (s *service) saveCase(c *ctx) error {
	a, err := s.agent(c)
	if err != nil {
		return err
	}
	if err := parse(c); err != nil {
		return err
	}
	g, err := flow.Parse(a.S("doc"))
	if err != nil {
		return err
	}
	old := kase{}
	if c.R.PathValue("case") != "add" {
		r, err := s.a.DB.One("SELECT doc FROM cases WHERE id=? AND agent_id=?", c.ID("case"), a.I("id"))
		if err != nil {
			return err
		}
		if r == nil {
			return platform.ErrNotFound
		}
		old = fromJSON[kase](r.S("doc"))
	}
	k := kase{Name: c.F("name"), Day: c.F("day"), In: map[string]given{}, Stubs: map[string]string{}}
	for _, n := range g.Of("field") {
		if n.Get("kind") == "file" {
			u, err := formFile(c, "f_"+n.ID)
			if err != nil {
				return err
			}
			if u != nil && u.name != "" {
				k.In[n.ID] = given{File: flow.FileName(u.name), Data: u.data}
			} else if o, ok := old.In[n.ID]; ok && o.File != "" {
				k.In[n.ID] = o
			}
			continue
		}
		if v := c.R.FormValue("f_" + n.ID); strings.TrimSpace(v) != "" {
			k.In[n.ID] = given{Text: v}
		}
	}
	for _, n := range g.Nodes {
		if v := strings.TrimSpace(c.R.FormValue("s_" + n.ID)); v != "" && asksOutside(n) != "" {
			k.Stubs[n.ID] = v
		}
	}
	for _, n := range g.Of("outtext", "outtable", "outvalue", "outfile") {
		if h := c.F("how_" + n.ID); h != "" {
			k.Want = append(k.Want, want{n.ID, h, c.R.FormValue("v_" + n.ID)})
		}
	}
	id, err := s.storeCase(a, c.UID(), c.ID("case"), k)
	if err != nil {
		return err
	}
	c.Audit("test.save", k.Name)
	say := s.judge(c.WSID(), g, k)
	if _, err := s.a.DB.Run("INSERT OR REPLACE INTO verdicts(case_id,workspace_id,sum,ok,detail,created_at) VALUES(?,?,?,?,?,?)", id, c.WSID(), g.Sum(), say == "", say, platform.Now()); err != nil {
		return err
	}
	to := fmt.Sprintf("/app/agents/%d/tests", a.I("id"))
	if say != "" {
		return c.Fail(to, "The test is saved. It does not pass yet.")
	}
	return c.Go(to, "The test is saved, and it passes.")
}

// storeCase checks and keeps a test. A changed test loses its old verdicts.
func (s *service) storeCase(a Row, uid, id int64, k kase) (int64, error) {
	if k.Name = strings.Join(strings.Fields(k.Name), " "); k.Name == "" || utf8.RuneCountInString(k.Name) > 80 {
		return 0, fail("A test needs a name of up to 80 characters.")
	}
	if _, err := flow.ParseDate(k.Day); err != nil {
		return 0, told(err)
	}
	if len(k.Want) == 0 {
		return 0, fail("Say what at least one result should be. A test without an expectation proves nothing.")
	}
	for _, w := range k.Want {
		switch w.How {
		case "is", "nothing":
		case "contains", "lacks", "rows":
			if strings.TrimSpace(w.Value) == "" {
				return 0, fail("Write down what the result should contain.")
			}
		default:
			return 0, fail("This expectation is not known.")
		}
	}
	doc := toJSON(k)
	if len(doc) > 1<<20 {
		return 0, fail("A test can have up to 1 MB with its files. A few rows are enough to show that the agent works.")
	}
	err := s.do(func(q query) error {
		if id > 0 {
			if _, err := q.Exec("DELETE FROM verdicts WHERE case_id=? AND case_id IN (SELECT id FROM cases WHERE agent_id=?)", id, a.I("id")); err != nil {
				return err
			}
			_, err := q.Exec("UPDATE cases SET name=?,doc=? WHERE id=? AND agent_id=?", k.Name, doc, id, a.I("id"))
			return err
		}
		n, err := count(q, "SELECT COUNT(*) FROM cases WHERE agent_id=?", a.I("id"))
		if err != nil {
			return err
		}
		if n >= 30 {
			return fail("An agent can have up to 30 tests.")
		}
		id, err = insert(q, "cases", Row{"workspace_id": a.I("workspace_id"), "agent_id": a.I("id"), "name": k.Name, "doc": doc, "created_by": uid, "created_at": platform.Now()})
		return err
	})
	return id, err
}

func (s *service) deleteCase(c *ctx) error {
	a, err := s.agent(c)
	if err != nil {
		return err
	}
	n, err := s.a.DB.Changed("DELETE FROM cases WHERE id=? AND agent_id=?", c.ID("case"), a.I("id"))
	if err != nil {
		return err
	}
	if n == 0 {
		return platform.ErrNotFound
	}
	c.Audit("test.delete", a.S("name"))
	return c.Go(fmt.Sprintf("/app/agents/%d/tests", a.I("id")), "The test is deleted.")
}

// keepCase turns a finished run into a test: the same input, the same answers from outside, and its results as expectations.
func (s *service) keepCase(c *ctx) error {
	run, err := s.runOf(c)
	if err != nil {
		return err
	}
	back := fmt.Sprintf("/app/journal/%d", run.I("id"))
	if run.S("state") != flow.Done || run.B("emptied") {
		return c.Fail(back, "Only a finished run can become a test.")
	}
	g, seen, steps, err := s.seen(run)
	if err != nil {
		return err
	}
	k := kase{Name: c.F("name"), Day: run.S("day"), In: map[string]given{}, Stubs: map[string]string{}}
	if k.Name == "" {
		k.Name = fmt.Sprintf("Like run %d", run.I("id"))
	}
	for id, v := range fromJSON[map[string]flow.Value](run.S("inputs")) {
		if v.Blob != nil {
			f, err := s.a.DB.One("SELECT name,data FROM files WHERE id=? AND workspace_id=? AND (run_id=? OR batch_id=?)", v.Blob.ID, c.WSID(), run.I("id"), run["batch_id"])
			if err != nil {
				return err
			}
			if f != nil {
				k.In[id] = given{File: f.S("name"), Data: []byte(f.S("data"))}
			}
			continue
		}
		k.In[id] = given{Text: v.Text}
	}
	by := map[string]map[int]string{}
	for _, st := range steps {
		n := g.Node(st.Node)
		if n == nil || asksOutside(n) == "" || st.State != flow.Done {
			continue
		}
		port := map[string]string{"write": "text", "decide": "text", "choose": "choice", "person": "answer", "page": "text", "send": "answer"}[n.Block]
		text := st.Out[port].Text
		if n.Block == "fields" {
			r, m := st.Out["row"].Grid, map[string]string{}
			for i, col := range r.Cols {
				m[col] = r.Rows[0][i]
			}
			text = toJSON(m)
		}
		if by[n.ID] == nil {
			by[n.ID] = map[int]string{}
		}
		by[n.ID][max(0, st.Iter)] = text
	}
	for id, m := range by {
		parts := []string{}
		for i := range len(m) {
			parts = append(parts, m[i])
		}
		k.Stubs[id] = strings.Join(parts, "\n---\n")
	}
	for _, r := range results(g, seen) {
		v, there := seen.In(r.Node, "value", -1)
		switch {
		case !there:
			k.Want = append(k.Want, want{Node: r.Node, How: "nothing"})
		case r.Block == "outfile" && v.Kind == flow.Table:
			k.Want = append(k.Want, want{Node: r.Node, How: "rows", Value: fmt.Sprint(len(v.Grid.Rows))})
		default:
			k.Want = append(k.Want, want{Node: r.Node, How: "is", Value: v.Plain()})
		}
	}
	a := Row{"id": run.I("agent_id"), "workspace_id": c.WSID()}
	if _, err := s.storeCase(a, c.UID(), 0, k); err != nil {
		var ue platform.UserError
		if asUser(err, &ue) {
			return c.Fail(back, ue.Error())
		}
		return err
	}
	c.Audit("test.save", k.Name)
	return c.Go(fmt.Sprintf("/app/agents/%d/tests", run.I("agent_id")), "The run is now a test. It holds the data of this run, so change names if they are private.")
}

func (s *service) versions(c *ctx) error {
	a, err := s.agent(c)
	if err != nil {
		return err
	}
	g, err := flow.Parse(a.S("doc"))
	if err != nil {
		return err
	}
	rs, err := s.a.DB.All("SELECT r.*,f.doc,f.sum,u.name AS who,(SELECT COUNT(*) FROM runs x WHERE x.agent_id=r.agent_id AND x.version=r.n) AS used FROM releases r JOIN frozen f ON f.id=r.frozen_id LEFT JOIN users u ON u.id=r.created_by WHERE r.agent_id=? ORDER BY r.n DESC", a.I("id"))
	if err != nil {
		return err
	}
	var prev *flow.Graph
	for i := len(rs) - 1; i >= 0; i-- {
		h, err := flow.Parse(rs[i].S("doc"))
		if err != nil {
			return err
		}
		if prev != nil {
			rs[i]["Diff"] = flow.Diff(prev, h)
		}
		prev = h
		delete(rs[i], "doc")
	}
	draft := []string{}
	if prev != nil {
		draft = flow.Diff(prev, g)
	}
	cases := s.a.DB.Int("SELECT COUNT(*) FROM cases WHERE agent_id=?", a.I("id"))
	good := s.a.DB.Int("SELECT COUNT(*) FROM cases k JOIN verdicts v ON v.case_id=k.id AND v.sum=? AND v.ok=1 WHERE k.agent_id=?", g.Sum(), a.I("id"))
	same := len(rs) > 0 && rs[0].S("sum") == g.Sum()
	return s.render(c, "versions", Row{"Title": a.S("name"), "A": a, "Tab": "versions", "Rows": rs, "Draft": draft, "Cases": cases, "Good": good, "Same": same, "Found": g.Check(), "Manage": c.Can("manager"), "Write": c.Can("editor")})
}

// publish makes a version out of the draft. Every test has to pass, for exactly this graph.
func (s *service) publish(c *ctx) error {
	a, err := s.agent(c)
	if err != nil {
		return err
	}
	if utf8.RuneCountInString(c.F("note")) > 300 {
		return fail("The note can have 300 characters.")
	}
	n, err := s.publishDraft(a, c.UID(), c.F("note"))
	if err != nil {
		return err
	}
	c.Audit("agent.release", fmt.Sprintf("%s, version %d", a.S("name"), n))
	return c.Go(fmt.Sprintf("/app/agents/%d", a.I("id")), fmt.Sprintf("Version %d is released.", n))
}

func (s *service) publishDraft(a Row, uid int64, note string) (int64, error) {
	g, err := flow.Parse(a.S("doc"))
	if err != nil {
		return 0, err
	}
	if f := g.Check(); len(f) > 0 {
		return 0, fail("The agent is not complete. %s", f[0].Text)
	}
	good, all, err := s.check(a, g)
	if err != nil {
		return 0, err
	}
	if all == 0 {
		return 0, fail("Write at least one test first. A version is released only when its tests pass.")
	}
	if good < all {
		return 0, fail("%d of %d tests do not pass. Nothing was released.", all-good, all)
	}
	var n int64
	err = s.do(func(q query) error {
		now, err := one(q, "SELECT rev FROM agents WHERE id=?", a.I("id"))
		if err != nil {
			return err
		}
		if now.I("rev") != a.I("rev") {
			return fail("Somebody changed the agent while the tests were running. Try again.")
		}
		ok, err := count(q, "SELECT COUNT(*) FROM cases k WHERE k.agent_id=? AND NOT EXISTS(SELECT 1 FROM verdicts v WHERE v.case_id=k.id AND v.sum=? AND v.ok=1)", a.I("id"), g.Sum())
		if err != nil {
			return err
		}
		if ok > 0 {
			return fail("A test was changed in the meantime. Try again.")
		}
		last, err := s.release(q, a.I("id"), a.I("version"))
		if err != nil {
			return err
		}
		if last != nil && last.S("sum") == g.Sum() {
			return fail("The draft is the same as version %d.", last.I("n"))
		}
		f, err := freeze(q, a, g)
		if err != nil {
			return err
		}
		if n, err = count(q, "SELECT COALESCE(MAX(n),0)+1 FROM releases WHERE agent_id=?", a.I("id")); err != nil {
			return err
		}
		if _, err := insert(q, "releases", Row{"workspace_id": a.I("workspace_id"), "agent_id": a.I("id"), "n": n, "frozen_id": f, "note": note, "cases": all, "created_by": uid, "created_at": platform.Now()}); err != nil {
			return err
		}
		_, err = q.Exec("UPDATE agents SET version=?,updated_at=? WHERE id=?", n, platform.Now(), a.I("id"))
		return err
	})
	return n, err
}
