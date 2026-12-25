package app

import (
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/imranbru99/auto-gpt-alternative-source-code/internal/flow"
	"github.com/imranbru99/auto-gpt-alternative-source-code/internal/platform"
)

func (s *service) benchRoutes() {
	a := s.a
	a.Member("GET /app/agents", "viewer", s.agents)
	a.Member("POST /app/agents", "editor", s.newAgent)
	a.Member("GET /app/agents/{id}", "viewer", s.overview)
	a.Member("POST /app/agents/{id}", "manager", s.saveAgent)
	a.Member("POST /app/agents/{id}/state", "manager", s.setState)
	a.Member("POST /app/agents/{id}/review", "manager", s.review)
	a.Member("POST /app/agents/{id}/delete", "manager", s.deleteAgent)
	a.Member("GET /app/agents/{id}/bench", "viewer", func(c *ctx) error { return s.bench(c, "bench") })
	a.Member("GET /app/agents/{id}/list", "viewer", func(c *ctx) error { return s.bench(c, "list") })
	a.Member("POST /app/agents/{id}/op", "editor", s.op)
}

func (s *service) agents(c *ctx) error {
	rs, err := s.a.DB.All("SELECT a.id,a.name,a.purpose,a.state,a.review,a.version,a.updated_at,(SELECT COUNT(*) FROM runs r WHERE r.agent_id=a.id AND r.batch_id IS NULL) AS runs,(SELECT COUNT(*) FROM batches b WHERE b.agent_id=a.id) AS lists FROM agents a WHERE a.workspace_id=? ORDER BY a.name", c.WSID())
	if err != nil {
		return err
	}
	return s.render(c, "agents", Row{"Title": "Agents", "Rows": rs, "Starters": starters, "Write": c.Can("editor")})
}

// create stores a new agent. The caller has checked the graph.
func (s *service) create(q query, ws, uid int64, name, purpose string, g *flow.Graph, review string) (int64, error) {
	now := platform.Now()
	name = strings.Join(strings.Fields(name), " ")
	if name == "" || utf8.RuneCountInString(name) > 80 {
		return 0, fail("An agent needs a name of up to 80 characters.")
	}
	if utf8.RuneCountInString(purpose) > 500 {
		return 0, fail("The purpose can have up to 500 characters.")
	}
	return insert(q, "agents", Row{"workspace_id": ws, "name": name, "purpose": purpose, "doc": g.JSON(), "review": review, "created_by": uid, "created_at": now, "updated_at": now})
}

// room checks the plan limit for agents. It runs in the transaction that adds one.
func (s *service) room(q query, ws Row) error {
	lim, ok := s.a.PlanOf(ws).Limits["agents"]
	n, err := count(q, "SELECT COUNT(*) FROM agents WHERE workspace_id=?", ws.I("id"))
	if err == nil && ok && lim >= 0 && n >= lim {
		return fail("Your plan includes %d agents. Delete one or upgrade.", lim)
	}
	return err
}

func (s *service) newAgent(c *ctx) error {
	name, purpose, g := c.F("name"), c.F("purpose"), &flow.Graph{}
	if k := c.F("starter"); k != "" {
		x := starterBy(k)
		if x == nil {
			return fail("This example does not exist.")
		}
		g = x.graph()
		if name == "" {
			name = x.Name
		}
		if purpose == "" {
			purpose = x.Purpose
		}
	}
	var id int64
	err := s.do(func(q query) (err error) {
		if err = s.room(q, c.WS); err != nil {
			return err
		}
		if id, err = s.create(q, c.WSID(), c.UID(), name, purpose, g, ""); err != nil {
			return err
		}
		if x := starterBy(c.F("starter")); x != nil {
			for _, k := range x.cases() {
				if _, err = insert(q, "cases", Row{"workspace_id": c.WSID(), "agent_id": id, "name": k.Name, "doc": toJSON(k), "created_by": c.UID(), "created_at": platform.Now()}); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	c.Audit("agent.create", name)
	return c.Go(fmt.Sprintf("/app/agents/%d/bench", id), "The agent is on the bench.")
}

// runsSQL limits a list of runs to those that a person may see: runs of private agents belong to who started them, and to managers.
func seesRuns(c *ctx) (string, []any) {
	if c.Can("manager") {
		return "1=1", nil
	}
	return "(a.private=0 OR r.created_by=?)", []any{c.UID()}
}

func (s *service) overview(c *ctx) error {
	a, err := s.agent(c)
	if err != nil {
		return err
	}
	g, err := flow.Parse(a.S("doc"))
	if err != nil {
		return err
	}
	see, args := seesRuns(c)
	rs, err := s.a.DB.All("SELECT r.id,r.state,r.origin,r.version,r.created_at,r.err,u.name AS who,(SELECT COALESCE(SUM(cost),0) FROM questions q WHERE q.run_id=r.id) AS cost FROM runs r JOIN agents a ON a.id=r.agent_id LEFT JOIN users u ON u.id=r.created_by WHERE r.agent_id=? AND r.batch_id IS NULL AND "+see+" ORDER BY r.id DESC LIMIT 12", append([]any{a.I("id")}, args...)...)
	if err != nil {
		return err
	}
	bs, err := s.a.DB.All("SELECT r.id,r.name,r.state,r.created_at,(SELECT COUNT(*) FROM runs x WHERE x.batch_id=r.id) AS total,(SELECT COUNT(*) FROM runs x WHERE x.batch_id=r.id AND x.state='done') AS done,(SELECT COUNT(*) FROM runs x WHERE x.batch_id=r.id AND x.state='failed') AS failed FROM batches r JOIN agents a ON a.id=r.agent_id WHERE r.agent_id=? AND "+see+" ORDER BY r.id DESC LIMIT 6", append([]any{a.I("id")}, args...)...)
	if err != nil {
		return err
	}
	h, err := s.house(s.a.DB, c.WSID())
	if err != nil {
		return err
	}
	live, _ := s.release(s.a.DB, a.I("id"), a.I("version"))
	changedDraft := false
	if live != nil {
		changedDraft = live.S("sum") != g.Sum()
	}
	cap := a.I("ceiling")
	if cap == 0 {
		cap = h.I("run_cap")
	}
	return s.render(c, "agent", Row{"Title": a.S("name"), "A": a, "Tab": "over", "Reach": s.reach(c.WSID(), g), "Found": g.Check(), "Runs": rs, "Lists": bs, "Live": live, "Changed": changedDraft, "Cap": money(cap), "CapIn": fmt.Sprintf("%g", float64(a.I("ceiling"))/1e6), "Model": s.hasModel(c.WSID())})
}

func (s *service) saveAgent(c *ctx) error {
	a, err := s.agent(c)
	if err != nil {
		return err
	}
	name := strings.Join(strings.Fields(c.F("name")), " ")
	if name == "" || utf8.RuneCountInString(name) > 80 || utf8.RuneCountInString(c.F("purpose")) > 500 {
		return fail("An agent needs a name of up to 80 characters. The purpose can have 500.")
	}
	cap := int64(0)
	if x := c.F("ceiling"); x != "" {
		if cap, err = dollars(x); err != nil {
			return err
		}
	}
	if _, err := s.a.DB.Run("UPDATE agents SET name=?,purpose=?,private=?,ceiling=?,updated_at=? WHERE id=?", name, c.F("purpose"), c.F("private") == "yes", cap, platform.Now(), a.I("id")); err != nil {
		return err
	}
	c.Audit("agent.save", name)
	return c.Go(fmt.Sprintf("/app/agents/%d", a.I("id")), "Saved.")
}

func (s *service) setState(c *ctx) error {
	a, err := s.agent(c)
	if err != nil {
		return err
	}
	to := "off"
	if c.F("state") == "on" {
		to = "on"
		if a.S("review") != "" {
			return fail("This agent was imported. Look at what it may reach and agree to it first.")
		}
		if a.I("version") == 0 {
			return fail("Release a version first. Only released versions can be switched on.")
		}
	}
	if _, err := s.a.DB.Run("UPDATE agents SET state=? WHERE id=? AND (?='off' OR review='' AND version>0)", to, a.I("id"), to); err != nil {
		return err
	}
	c.Audit("agent."+to, a.S("name"))
	return c.Go(fmt.Sprintf("/app/agents/%d", a.I("id")), "The agent is switched "+to+".")
}

func (s *service) deleteAgent(c *ctx) error {
	a, err := s.agent(c)
	if err != nil {
		return err
	}
	err = s.do(func(q query) error {
		n, err := count(q, "SELECT COUNT(*) FROM runs WHERE agent_id=? AND state='running'", a.I("id"))
		if err != nil {
			return err
		}
		if n > 0 {
			return fail("The agent is working. Stop its runs first.")
		}
		for _, t := range []string{"runs", "batches", "releases"} { // releases and runs point at frozen graphs
			if _, err := q.Exec("DELETE FROM "+t+" WHERE agent_id=?", a.I("id")); err != nil {
				return err
			}
		}
		_, err = q.Exec("DELETE FROM agents WHERE id=?", a.I("id"))
		return err
	})
	if err != nil {
		return err
	}
	c.Audit("agent.delete", a.S("name"))
	return c.Go("/app/agents", "The agent, its versions and its runs are deleted.")
}

// bench shows the draft, as a drawing or as a list. Both send the same changes.
func (s *service) bench(c *ctx, kind string) error {
	a, err := s.agent(c)
	if err != nil {
		return err
	}
	d, err := s.benchData(c, a, c.F("n"), "")
	if err != nil {
		return err
	}
	d["Title"], d["Tab"] = a.S("name"), kind
	return s.render(c, kind, d)
}

func (s *service) benchData(c *ctx, a Row, node, say string) (Row, error) {
	g, err := flow.Parse(a.S("doc"))
	if err != nil {
		return nil, err
	}
	dr := draw(g)
	found := g.Check()
	for _, f := range found {
		for _, n := range dr.Nodes {
			if n.N.ID == f.Node && n.Wrong == "" {
				n.Wrong = f.Text
			}
		}
	}
	missing := []string{}
	for _, n := range dr.Nodes {
		n.Selected = n.N.ID == node
		if n.Spec.Out == "model" && !s.hasModel(c.WSID()) {
			missing = append(missing, n.N.Name)
		}
	}
	groups := []Row{}
	for _, gr := range flow.Groups {
		ks := []*flow.Spec{}
		for _, k := range flow.Order {
			if flow.Specs[k].Group == gr {
				ks = append(ks, flow.Specs[k])
			}
		}
		groups = append(groups, Row{"Name": gr, "Specs": ks})
	}
	d := Row{"A": a, "D": dr, "Found": found, "NoModel": missing, "Groups": groups, "Write": c.Can("editor"), "Say": say, "Back": "bench", "Steps": s.a.DB.Int("SELECT COUNT(*) FROM edits WHERE agent_id=?", a.I("id"))}
	if p := s.panelOf(g, dr, node, c.WSID()); p != nil {
		d["P"] = p
	}
	if c.R.Method == "GET" && strings.HasSuffix(c.R.URL.Path, "/list") {
		all := []*panel{}
		for _, n := range g.Of(flow.Order...) {
			all = append(all, s.panelOf(g, dr, n.ID, c.WSID()))
		}
		d["All"], d["Back"] = all, "list"
	}
	return d, nil
}

// op makes one change to the draft. It names the state that the person was looking at,
// so two people at one bench cannot overwrite each other without knowing.
func (s *service) op(c *ctx) error {
	a, err := s.agent(c)
	if err != nil {
		return err
	}
	_ = c.F("op")
	rev, _ := strconv.ParseInt(c.F("rev"), 10, 64)
	node, say, was := c.F("node"), "", false
	err = s.do(func(q query) error {
		if a, err = one(q, "SELECT * FROM agents WHERE id=? AND workspace_id=?", a.I("id"), c.WSID()); err != nil || a == nil {
			return platform.ErrNotFound
		}
		if a.I("rev") != rev {
			was = true
			return fail("Somebody changed this agent in the meantime. You now see the latest state. Your last change was not made.")
		}
		old := a.S("doc")
		doc, what := "", ""
		if c.F("op") == "undo" {
			e, err := one(q, "SELECT * FROM edits WHERE agent_id=? ORDER BY id DESC LIMIT 1", a.I("id"))
			if err != nil {
				return err
			}
			if e == nil {
				return fail("There is nothing to take back.")
			}
			if _, err := q.Exec("DELETE FROM edits WHERE id=?", e.I("id")); err != nil {
				return err
			}
			doc, say = e.S("doc"), "Taken back: "+e.S("what")
		} else {
			g, err := flow.Parse(old)
			if err != nil {
				return err
			}
			if node, what, say, err = s.change(q, c, a, g, node); err != nil {
				return told(err)
			}
			if doc = g.JSON(); len(doc) > 600_000 {
				return fail("The agent has too much text in its blocks.")
			}
			if doc == old {
				return nil
			}
			if _, err := insert(q, "edits", Row{"workspace_id": c.WSID(), "agent_id": a.I("id"), "doc": old, "what": what, "created_by": c.UID(), "created_at": platform.Now()}); err != nil {
				return err
			}
			if _, err := q.Exec("DELETE FROM edits WHERE agent_id=? AND id NOT IN (SELECT id FROM edits WHERE agent_id=? ORDER BY id DESC LIMIT 50)", a.I("id"), a.I("id")); err != nil {
				return err
			}
		}
		a["doc"], a["rev"] = doc, rev+1
		_, err := q.Exec("UPDATE agents SET doc=?,rev=rev+1,updated_at=? WHERE id=?", doc, platform.Now(), a.I("id"))
		return err
	})
	var ue platform.UserError
	bad := false
	if err != nil {
		if !asUser(err, &ue) {
			return err
		}
		say, bad = ue.Error(), true
	} else {
		s.a.Hub.Publish(fmt.Sprintf("ws:%d", c.WSID()), "bench", Row{"id": a.I("id"), "rev": a.I("rev"), "by": c.UID()})
	}
	if c.F("via") != "js" {
		to := fmt.Sprintf("/app/agents/%d/%s", a.I("id"), map[bool]string{true: "list", false: "bench"}[c.F("back") == "list"])
		if node != "" {
			to += "?n=" + node
			if c.F("back") == "list" {
				to += "#" + node
			}
		}
		if bad {
			return c.Fail(to, say)
		}
		return c.Go(to, say)
	}
	d, err := s.benchData(c, a, node, say)
	if err != nil {
		return err
	}
	d["Bad"] = bad
	if was {
		c.W.WriteHeader(409)
	} else if bad {
		c.W.WriteHeader(422)
	}
	return s.render(c, "benchpart", d)
}

// change applies one operation to the graph and says which block to show next, what was done, and what else happened.
func (s *service) change(q query, c *ctx, a Row, g *flow.Graph, node string) (string, string, string, error) {
	num := func(k string) int { n, _ := strconv.Atoi(c.F(k)); return n }
	name := func() string {
		if n := g.Node(node); n != nil {
			return "“" + n.Name + "”"
		}
		return "a block"
	}
	switch c.F("op") {
	case "add":
		n, err := g.Add(c.F("block"), num("x"), num("y"))
		if err != nil {
			return node, "", "", err
		}
		if c.F("x") == "" {
			for _, o := range g.Nodes {
				if o != n {
					n.X, n.Y = max(n.X, 40), max(n.Y, o.Y+o.Height()+40)
				}
			}
		}
		return n.ID, "added “" + n.Name + "”", "", nil
	case "remove":
		what := "removed " + name()
		return "", what, "", g.Remove(node)
	case "move":
		n := g.Node(node)
		if n == nil {
			return "", "", "", fail("This block is no longer on the bench.")
		}
		n.X, n.Y = min(max(num("x"), 0), 8000), min(max(num("y"), 0), 8000)
		return node, "moved " + name(), "", nil
	case "tidy":
		g.Tidy()
		return node, "tidied up", "", nil
	case "connect":
		f, o, _ := strings.Cut(c.F("from"), ".")
		err := g.Connect(flow.Wire{From: f, Out: o, To: node, In: c.F("in")})
		return node, "connected " + name(), "", err
	case "disconnect":
		g.Disconnect(node, c.F("in"))
		return node, "took a wire from " + name(), "", nil
	case "block":
		n := g.Node(node)
		if n == nil {
			return "", "", "", fail("This block is no longer on the bench.")
		}
		if _, ok := c.R.Form["name"]; ok {
			if err := g.Rename(node, c.F("name")); err != nil {
				return node, "", "", err
			}
		}
		set := map[string]string{}
		for _, t := range flow.Specs[n.Block].Settings {
			vs, ok := c.R.Form["s_"+t.Key]
			if !ok {
				continue
			}
			switch t.Type {
			case "bool":
				set[t.Key] = vs[len(vs)-1]
			case "blocks":
				ids := []string{}
				for _, v := range vs {
					if v != "" {
						ids = append(ids, v)
					}
				}
				set[t.Key] = strings.Join(ids, ",")
			default:
				set[t.Key] = vs[0]
			}
		}
		lost, err := g.Change(node, set)
		if err != nil {
			return node, "", "", err
		}
		ins, _ := n.Ports()
		for _, p := range ins {
			vs, ok := c.R.Form["in_"+p.ID]
			if !ok {
				continue
			}
			have := ""
			if w := g.Into(node, p.ID); w != nil {
				have = w.From + "." + w.Out
			}
			if vs[0] == "" && have != "" {
				g.Disconnect(node, p.ID)
			} else if vs[0] != "" && vs[0] != have {
				f, o, _ := strings.Cut(vs[0], ".")
				if err := g.Connect(flow.Wire{From: f, Out: o, To: node, In: p.ID}); err != nil {
					return node, "", "", err
				}
			}
		}
		say := ""
		if len(lost) > 0 {
			say = "A wire was taken away. " + strings.Join(lost, " ")
		}
		return node, "changed " + name(), say, nil
	case "restore":
		r, err := s.release(q, a.I("id"), int64(num("n")))
		if err != nil || r == nil {
			return "", "", "", platform.ErrNotFound
		}
		h, err := flow.Parse(r.S("doc"))
		if err != nil {
			return "", "", "", err
		}
		*g = *h
		return "", fmt.Sprintf("put version %d on the bench", r.I("n")), "", nil
	}
	return node, "", "", fail("This change is not known.")
}

// reachLine is one thing outside that an agent may touch, with what is still missing here.
type reachLine struct{ Icon, Text, Missing string }

func (s *service) reach(ws int64, g *flow.Graph) []reachLine {
	r, out := g.Reach(), []reachLine{}
	if len(r.Model) > 0 {
		x := reachLine{Icon: "brain", Text: "Sends texts to the language model of the workspace, in “" + strings.Join(r.Model, "”, “") + "”."}
		if !s.hasModel(ws) {
			x.Missing = "No language model is connected. These blocks stop the run until a manager adds one under Settings."
		}
		out = append(out, x)
	}
	if r.AnySite {
		out = append(out, reachLine{Icon: "globe", Text: "Reads any public web page whose address it is given."})
	}
	for _, h := range r.Sites {
		out = append(out, reachLine{Icon: "globe", Text: "Reads pages of " + h + "."})
	}
	for _, n := range r.Sends {
		x := reachLine{Icon: "plug", Text: "Sends data to the connection “" + n + "”."}
		if k, _ := s.a.DB.One("SELECT base FROM connections WHERE workspace_id=? AND name=?", ws, n); k == nil {
			x.Missing = "This connection does not exist here."
		} else {
			x.Text = "Sends data to the connection “" + n + "” at " + k.S("base") + "."
		}
		out = append(out, x)
	}
	if r.People {
		out = append(out, reachLine{Icon: "users", Text: "Asks people of the workspace and waits for their answer."})
	}
	for _, w := range r.Words {
		x := reachLine{Icon: "file", Text: "Uses the standard text “" + w + "”."}
		if s.a.DB.Int("SELECT COUNT(*) FROM wordings WHERE workspace_id=? AND title=? COLLATE NOCASE", ws, w) == 0 {
			x.Missing = "This standard text does not exist here."
		}
		out = append(out, x)
	}
	return out
}
