package app

import (
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/imranbru99/auto-gpt-alternative-source-code/internal/flow"
	"github.com/imranbru99/auto-gpt-alternative-source-code/internal/platform"
)

func (s *service) galleryRoutes() {
	a := s.a
	a.Member("GET /app/gallery", "viewer", s.gallery)
	a.Member("POST /app/gallery", "editor", s.shelve)
	a.Member("POST /app/gallery/import", "editor", s.importFile)
	a.Member("POST /app/gallery/{id}/take", "editor", s.take)
	a.Member("POST /app/gallery/{id}/delete", "manager", s.unshelve)
	a.Member("GET /app/agents/{id}/export", "editor", s.export)
}

// parcel is an agent as a file. It has the graph and nothing else: no secrets, no runs, no tests and no names of people.
type parcel struct {
	Format  string          `json:"format"`
	Name    string          `json:"name"`
	Purpose string          `json:"purpose"`
	Reaches []string        `json:"reaches"`
	Graph   json.RawMessage `json:"graph"`
}

const format = "tenon-agent-1"

func (s *service) gallery(c *ctx) error {
	rs, err := s.a.DB.All("SELECT g.*,u.name AS who FROM shelf g LEFT JOIN users u ON u.id=g.created_by WHERE g.workspace_id=? ORDER BY g.name", c.WSID())
	if err != nil {
		return err
	}
	for _, r := range rs {
		if g, err := flow.Parse(r.S("doc")); err == nil {
			r["Blocks"], r["Reach"] = len(g.Nodes), s.reach(c.WSID(), g)
		}
		delete(r, "doc")
	}
	as, err := s.a.DB.All("SELECT id,name FROM agents WHERE workspace_id=? AND version>0 AND review='' ORDER BY name", c.WSID())
	if err != nil {
		return err
	}
	return s.render(c, "gallery", Row{"Title": "Gallery", "Rows": rs, "Agents": as, "Starters": starters, "Write": c.Can("editor"), "Manage": c.Can("manager")})
}

// shelve puts the released version of an agent into the gallery of the workspace.
func (s *service) shelve(c *ctx) error {
	id := Row{"n": c.F("agent")}.I("n")
	a, err := s.a.DB.One("SELECT * FROM agents WHERE id=? AND workspace_id=? AND review=''", id, c.WSID())
	if err != nil {
		return err
	}
	r, err := s.release(s.a.DB, a.I("id"), a.I("version"))
	if err != nil {
		return err
	}
	if a == nil || r == nil {
		return fail("Only a released agent can go into the gallery.")
	}
	if s.a.DB.Int("SELECT COUNT(*) FROM shelf WHERE workspace_id=?", c.WSID()) >= 100 {
		return fail("The gallery can hold 100 agents.")
	}
	if _, err := s.a.DB.Insert("shelf", Row{"workspace_id": c.WSID(), "name": a.S("name"), "purpose": a.S("purpose"), "doc": r.S("doc"), "created_by": c.UID(), "created_at": platform.Now()}); err != nil {
		return err
	}
	c.Audit("gallery.add", a.S("name"))
	return c.Go("/app/gallery", "Everybody in the workspace can now start from this agent.")
}

func (s *service) unshelve(c *ctx) error {
	n, err := s.a.DB.Changed("DELETE FROM shelf WHERE id=? AND workspace_id=?", c.ID("id"), c.WSID())
	if err != nil {
		return err
	}
	if n == 0 {
		return platform.ErrNotFound
	}
	return c.Go("/app/gallery", "Taken out of the gallery. Agents that were made from it stay.")
}

func (s *service) take(c *ctx) error {
	r, err := s.a.DB.One("SELECT * FROM shelf WHERE id=? AND workspace_id=?", c.ID("id"), c.WSID())
	if err != nil {
		return err
	}
	if r == nil {
		return platform.ErrNotFound
	}
	g, err := flow.Parse(r.S("doc"))
	if err != nil {
		return told(err)
	}
	return s.adopt(c, r.S("name"), r.S("purpose"), g, "")
}

func (s *service) adopt(c *ctx, name, purpose string, g *flow.Graph, review string) error {
	var id int64
	err := s.do(func(q query) (err error) {
		if err = s.room(q, c.WS); err != nil {
			return err
		}
		id, err = s.create(q, c.WSID(), c.UID(), name, purpose, g, review)
		return err
	})
	if err != nil {
		return err
	}
	c.Audit("agent.create", name)
	if review != "" {
		return c.Go(fmt.Sprintf("/app/agents/%d", id), "Imported. Look at what this agent may reach before it is used.")
	}
	return c.Go(fmt.Sprintf("/app/agents/%d/bench", id), "The agent is on the bench. Write a test and release it to use it.")
}

func (s *service) export(c *ctx) error {
	a, err := s.agent(c)
	if err != nil {
		return err
	}
	g, err := flow.Parse(a.S("doc"))
	if err != nil {
		return err
	}
	p := parcel{Format: format, Name: a.S("name"), Purpose: a.S("purpose"), Graph: json.RawMessage(g.JSON()), Reaches: []string{}}
	r := g.Reach()
	if len(r.Model) > 0 {
		p.Reaches = append(p.Reaches, "a language model")
	}
	if r.AnySite {
		p.Reaches = append(p.Reaches, "any public web page")
	}
	for _, h := range r.Sites {
		p.Reaches = append(p.Reaches, "pages of "+h)
	}
	for _, n := range r.Sends {
		p.Reaches = append(p.Reaches, "a connection called "+n)
	}
	b, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return err
	}
	c.Audit("agent.export", a.S("name"))
	return attach(c, flow.FileName(a.S("name"))+".tenon.json", "application/json", b)
}

func (s *service) importFile(c *ctx) error {
	if err := parse(c); err != nil {
		return err
	}
	u, err := formFile(c, "file")
	if err != nil {
		return err
	}
	if u == nil || u.name == "" {
		return fail("Choose a file that was exported from an agent.")
	}
	if len(u.data) > 1<<20 || !utf8.Valid(u.data) {
		return fail("This is not an exported agent.")
	}
	var p parcel
	d := json.NewDecoder(strings.NewReader(string(u.data)))
	d.DisallowUnknownFields()
	if err := d.Decode(&p); err != nil || d.More() || p.Format != format {
		return fail("This is not an exported agent, or it comes from a newer version.")
	}
	g, err := flow.Parse(string(p.Graph))
	if err != nil {
		return told(err)
	}
	return s.adopt(c, platform.Trunc(79, p.Name), platform.Trunc(499, p.Purpose), g, "pending")
}

// review records that a manager has read what an imported agent may reach.
func (s *service) review(c *ctx) error {
	a, err := s.agent(c)
	if err != nil {
		return err
	}
	if c.F("rev") != a.S("rev") {
		return fail("The agent was changed while you were reading. Look at the list again.")
	}
	if _, err := s.a.DB.Run("UPDATE agents SET review='' WHERE id=? AND rev=?", a.I("id"), a.I("rev")); err != nil {
		return err
	}
	c.Audit("agent.review", a.S("name"))
	return c.Go(fmt.Sprintf("/app/agents/%d", a.I("id")), "Noted. The agent can now be tried, tested and released.")
}
