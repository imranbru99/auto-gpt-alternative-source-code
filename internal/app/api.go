package app

import (
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/imranbru99/auto-gpt-alternative-source-code/internal/flow"
	"github.com/imranbru99/auto-gpt-alternative-source-code/internal/platform"
)

func (s *service) apiRoutes() {
	a := s.a
	a.API("GET /api/v1/agents", "viewer", func(c *ctx) error {
		rs, err := s.a.DB.All("SELECT id,name,purpose,state,version FROM agents WHERE workspace_id=? ORDER BY id", c.WSID())
		if err != nil {
			return err
		}
		return c.JSON(200, Row{"agents": rs})
	})
	a.API("GET /api/v1/agents/{id}", "viewer", func(c *ctx) error {
		x, err := s.agent(c)
		if err != nil {
			return err
		}
		out, fields := Row{"id": x.I("id"), "name": x.S("name"), "purpose": x.S("purpose"), "state": x.S("state"), "version": x.I("version")}, []Row{}
		if r, err := s.release(s.a.DB, x.I("id"), x.I("version")); err != nil {
			return err
		} else if r != nil {
			g, err := flow.Parse(r.S("doc"))
			if err != nil {
				return err
			}
			for _, n := range g.Of("field") {
				f := Row{"name": n.Get("label"), "kind": n.Get("kind"), "required": n.Get("optional") != "yes"}
				if n.Get("kind") == "choice" {
					f["choices"] = n.Choices()
				}
				fields = append(fields, f)
			}
		}
		out["fields"] = fields
		return c.JSON(200, out)
	})
	a.API("POST /api/v1/agents/{id}/runs", "editor", func(c *ctx) error {
		x, err := s.agent(c)
		if err != nil {
			return err
		}
		b, err := io.ReadAll(c.R.Body)
		if err != nil {
			return c.JSON(413, Row{"error": "the request is larger than 6 MB, or it broke off"})
		}
		m, err := object(b)
		if err != nil {
			return err
		}
		in, ok := m["inputs"].(map[string]any)
		if !ok {
			if m["inputs"] != nil || len(m) > 0 {
				return fail("Send an object with inputs, such as {\"inputs\": {\"Name\": \"Mia\"}}.")
			}
			in = map[string]any{}
		}
		once := ""
		if k := c.R.Header.Get("Idempotency-Key"); k != "" {
			if len(k) > 100 {
				return fail("An Idempotency-Key has up to 100 characters.")
			}
			once = fmt.Sprintf("api:%d|%s", x.I("id"), k)
		}
		id, again, err := s.launch(x, c.UID(), "api", false, once, fromMap(in))
		if err != nil {
			return err
		}
		return c.JSON(202, Row{"run": id, "repeated": again, "href": fmt.Sprintf("/api/v1/runs/%d", id)})
	})
	a.API("GET /api/v1/runs/{id}", "viewer", func(c *ctx) error {
		run, err := s.runOf(c)
		if err != nil {
			return err
		}
		g, seen, _, err := s.seen(run)
		if err != nil {
			return err
		}
		res := []Row{}
		for _, r := range results(g, seen) {
			v, there := seen.In(r.Node, "value", -1)
			x := Row{"title": r.Title}
			switch {
			case r.File != nil:
				x["file"] = r.File.Name
				x["href"] = fmt.Sprintf("/api/v1/runs/%d/files/%d", run.I("id"), r.File.ID)
			case !there || run.S("state") != flow.Done:
				x["arrived"] = false
			case v.Grid != nil:
				x["columns"], x["rows"], x["total"] = v.Grid.Cols, v.Grid.Rows[:min(1000, len(v.Grid.Rows))], len(v.Grid.Rows)
			default:
				x["value"] = v.Text
			}
			res = append(res, x)
		}
		out := Row{"id": run.I("id"), "agent": run.I("agent_id"), "version": run.I("version"), "state": run.S("state"), "results": res, "cost_usd": strings.TrimPrefix(money(s.a.DB.Int("SELECT COALESCE(SUM(cost),0) FROM questions WHERE run_id=?", run.I("id"))), "$")}
		if run.S("err") != "" {
			out["error"] = run.S("err")
		}
		return c.JSON(200, out)
	})
	a.API("GET /api/v1/runs/{id}/files/{file}", "viewer", func(c *ctx) error {
		err := s.download(c)
		if errors.Is(err, platform.ErrNotFound) {
			return c.JSON(404, Row{"error": "not found"})
		}
		return err
	})
}
