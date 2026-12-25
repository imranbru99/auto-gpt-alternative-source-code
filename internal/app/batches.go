package app

import (
	"errors"
	"fmt"
	"strings"

	"github.com/imranbru99/auto-gpt-alternative-source-code/internal/flow"
	"github.com/imranbru99/auto-gpt-alternative-source-code/internal/platform"
)

const maxList = 5000

func (s *service) batchRoutes() {
	a := s.a
	a.Member("GET /app/agents/{id}/rows", "editor", s.rowsPage)
	a.Member("POST /app/agents/{id}/rows", "editor", s.startRows)
	a.Member("GET /app/lists/{id}", "viewer", s.listPage)
	a.Member("POST /app/lists/{id}/{do}", "editor", s.listDo)
	a.Member("GET /app/lists/{id}/results.csv", "viewer", s.listCSV)
}

func (s *service) released(a Row) (*flow.Graph, Row, error) {
	r, err := s.release(s.a.DB, a.I("id"), a.I("version"))
	if err != nil {
		return nil, nil, err
	}
	if r == nil || a.S("state") != "on" || a.S("review") != "" {
		return nil, nil, fail("Release a version and switch the agent on first. A list always runs with a released version.")
	}
	g, err := flow.Parse(r.S("doc"))
	return g, r, err
}

func (s *service) rowsPage(c *ctx) error {
	a, err := s.agent(c)
	if err != nil {
		return err
	}
	g, _, err := s.released(a)
	if err != nil {
		var ue platform.UserError
		if asUser(err, &ue) {
			return c.Fail(fmt.Sprintf("/app/agents/%d", a.I("id")), ue.Error())
		}
		return err
	}
	return s.render(c, "rows", Row{"Title": a.S("name"), "A": a, "Tab": "rows", "Fields": g.Of("field"), "Step": "upload"})
}

// startRows has two steps: the first shows the file, the columns and the costs, the second starts the runs.
func (s *service) startRows(c *ctx) error {
	a, err := s.agent(c)
	if err != nil {
		return err
	}
	if err := parse(c); err != nil {
		return err
	}
	g, rel, err := s.released(a)
	if err != nil {
		return err
	}
	name, data := c.F("name"), c.R.FormValue("data")
	if data == "" {
		u, err := formFile(c, "file")
		if err != nil {
			return err
		}
		if u == nil || u.name == "" {
			return fail("Choose a CSV file.")
		}
		if len(u.data) > 2<<20 {
			return fail("A list can have up to 2 MB. Larger files go into one run with “For every row”.")
		}
		if data, _, err = flow.Decode(u.data, "auto"); err != nil {
			return told(err)
		}
		if name == "" {
			name = u.name
		}
	}
	name = platform.Trunc(80, flow.FileName(name))
	t, _, err := flow.ReadCSV(data, flow.CSVOptions{Uneven: "stop"})
	if err != nil {
		return told(err)
	}
	if len(t.Rows) == 0 || len(t.Rows) > maxList {
		return fail("A list has between 1 and %s rows. This one has %d.", platform.Big(maxList), len(t.Rows))
	}
	fields := g.Of("field")
	if c.F("go") == "" {
		est, err := s.guess(a, g, len(t.Rows))
		if err != nil {
			return err
		}
		maps := []Row{}
		for _, n := range fields {
			on := ""
			if i := t.Col(n.Get("label")); i >= 0 {
				on = t.Cols[i]
			}
			maps = append(maps, Row{"N": n, "On": on})
		}
		few := t.Rows[:min(5, len(t.Rows))]
		return s.render(c, "rows", Row{"Title": a.S("name"), "A": a, "Tab": "rows", "Step": "map", "Maps": maps, "Cols": t.Cols, "Few": few, "Total": int64(len(t.Rows)), "Data": data, "Name": name, "Est": est, "Once": platform.Token(8)})
	}
	fixed, cols := map[string]flow.Value{}, map[string]int{}
	for _, n := range fields {
		label := n.Get("label")
		if n.Get("kind") == "file" {
			u, err := formFile(c, "f_"+n.ID)
			if err != nil {
				return err
			}
			if u == nil || u.name == "" {
				if n.Get("optional") != "yes" {
					return fail("“%s” needs a file. Every row gets the same one.", label)
				}
				continue
			}
			if fixed[n.ID], err = u.value(); err != nil {
				return told(err)
			}
			continue
		}
		if col := c.R.FormValue("c_" + n.ID); col != "" {
			i := t.Col(col)
			if i < 0 {
				return fail("There is no column “%s”.", platform.Trunc(60, col))
			}
			cols[n.ID] = i
			continue
		}
		if x := c.F("f_" + n.ID); x != "" {
			v, err := n.Fill(x)
			if err != nil {
				return fail("“%s”: %s", label, err)
			}
			fixed[n.ID] = v
		} else if n.Get("optional") != "yes" {
			return fail("Choose a column for “%s”, or write a value for all rows.", label)
		}
	}
	inputs := make([]map[string]flow.Value, len(t.Rows))
	for i, r := range t.Rows {
		in := map[string]flow.Value{}
		for _, n := range fields {
			k, ok := cols[n.ID]
			if !ok {
				if v, ok := fixed[n.ID]; ok {
					in[n.ID] = v
				}
				continue
			}
			if strings.TrimSpace(r[k]) == "" && n.Get("optional") == "yes" {
				continue
			}
			v, err := n.Fill(r[k])
			if err == nil && strings.TrimSpace(r[k]) == "" {
				err = flow.Problem("the cell is empty")
			}
			if err != nil {
				return fail("Nothing was started. Row %d, “%s”: %s", i+1, n.Get("label"), err)
			}
			in[n.ID] = v
		}
		inputs[i] = in
	}
	ceiling, err := dollars(c.F("ceiling"))
	if err != nil {
		return err
	}
	once := platform.Trunc(60, c.F("once"))
	if err := s.a.Spend(c.WSID(), "runs", int64(len(inputs))); err != nil {
		return err
	}
	id, err := s.storeList(a, rel, c.UID(), name, t, inputs, ceiling, once)
	if err != nil {
		s.a.Meter(c.WSID(), "runs", -int64(len(inputs)))
		return err
	}
	c.Audit("list.start", fmt.Sprintf("%s, %d rows", name, len(inputs)))
	s.poke()
	return c.Go(fmt.Sprintf("/app/lists/%d", id), "")
}

func (s *service) storeList(a, rel Row, uid int64, name string, t *flow.Grid, inputs []map[string]flow.Value, ceiling int64, once string) (int64, error) {
	var id int64
	day := s.today(uid)
	err := s.do(func(q query) error {
		if once != "" {
			n, err := count(q, "SELECT COUNT(*) FROM once WHERE workspace_id=? AND scope='list' AND k=?", a.I("workspace_id"), once)
			if err != nil {
				return err
			}
			if n > 0 {
				return fail("This list has been started already. You find it under Runs.")
			}
		}
		h, err := s.house(q, a.I("workspace_id"))
		if err != nil {
			return err
		}
		now := platform.Now()
		if id, err = insert(q, "batches", Row{"workspace_id": a.I("workspace_id"), "agent_id": a.I("id"), "name": name, "version": rel.I("n"), "ceiling": ceiling, "cols": toJSON(t.Cols), "created_by": uid, "created_at": now}); err != nil {
			return err
		}
		if once != "" {
			if _, err := insert(q, "once", Row{"workspace_id": a.I("workspace_id"), "scope": "list", "k": once, "run_id": id, "created_at": now}); err != nil {
				return err
			}
		}
		files := map[string]*flow.Blob{} // one file for all rows is stored once
		for _, in := range inputs {
			for k, v := range in {
				if v.Blob == nil {
					continue
				}
				if files[k] == nil {
					f, err := insert(q, "files", Row{"workspace_id": a.I("workspace_id"), "batch_id": id, "node": k, "name": v.Blob.Name, "mime": "application/octet-stream", "size": len(v.Blob.Data), "data": v.Blob.Data, "created_by": uid, "created_at": now})
					if err != nil {
						return err
					}
					files[k] = &flow.Blob{ID: f, Name: v.Blob.Name, Size: v.Blob.Size}
				}
				v.Blob = files[k]
				in[k] = v
			}
		}
		for i, in := range inputs {
			if _, err := s.add(q, begin{agent: a, frozen: rel.I("frozen_id"), n: rel.I("n"), origin: "list", uid: uid, inputs: in, day: day, batch: id, row: i + 1, rowDoc: toJSON(t.Rows[i]), house: h}); err != nil {
				return err
			}
		}
		return nil
	})
	return id, err
}

func (s *service) listOf(c *ctx) (Row, error) {
	see, args := seesRuns(c)
	r, err := s.a.DB.One("SELECT r.*,a.name AS agent,u.name AS who FROM batches r JOIN agents a ON a.id=r.agent_id LEFT JOIN users u ON u.id=r.created_by WHERE r.id=? AND r.workspace_id=? AND "+see, append([]any{c.ID("id"), c.WSID()}, args...)...)
	if err == nil && r == nil {
		err = platform.ErrNotFound
	}
	return r, err
}

func (s *service) listPage(c *ctx) error {
	l, err := s.listOf(c)
	if err != nil {
		return err
	}
	id := l.I("id")
	ns, err := s.a.DB.All("SELECT state,COUNT(*) AS n FROM runs WHERE batch_id=? GROUP BY state", id)
	if err != nil {
		return err
	}
	by, total := map[string]int64{}, int64(0)
	for _, n := range ns {
		by[n.S("state")] = n.I("n")
		total += n.I("n")
	}
	where, args, state := "batch_id=?", []any{id}, ""
	for _, x := range append(runStates, "held") {
		if x == c.F("state") {
			state, where, args = x, where+" AND state=?", append(args, x)
		}
	}
	page := max(1, min(100000, Row{"n": c.F("page")}.I("n")))
	rs, err := s.a.DB.All("SELECT id,row_n,row_doc,state,err,emptied,(SELECT COALESCE(SUM(cost),0) FROM questions q WHERE q.run_id=runs.id) AS cost FROM runs WHERE "+where+" ORDER BY row_n LIMIT 51 OFFSET ?", append(args, (page-1)*50)...)
	if err != nil {
		return err
	}
	more := len(rs) > 50
	if more {
		rs = rs[:50]
	}
	for _, r := range rs {
		r["Cells"] = fromJSON[[]string](r.S("row_doc"))
	}
	cols := fromJSON[[]string](l.S("cols"))
	return s.render(c, "rowlist", Row{"Title": l.S("name"), "L": l, "Rows": rs, "Cols": cols[:min(4, len(cols))], "By": by, "Total": total, "Over": total - by["queued"] - by["running"] - by["held"], "State": state, "Page": page, "Prev": page - 1, "Next": page + 1, "More": more, "Cost": s.a.DB.Int("SELECT COALESCE(SUM(cost),0) FROM questions WHERE batch_id=?", id), "Write": c.Can("editor"), "States": append(runStates, "held")})
}

func (s *service) listDo(c *ctx) error {
	l, err := s.listOf(c)
	if err != nil {
		return err
	}
	id, do, say := l.I("id"), c.R.PathValue("do"), ""
	err = s.do(func(q query) error {
		switch do {
		case "stop":
			say = "Stopped. Rows that are being worked on come to their next pause."
			for _, x := range []string{"UPDATE batches SET state='stopped' WHERE id=?", "UPDATE runs SET state='held' WHERE batch_id=? AND state='queued'", "UPDATE runs SET stop=1 WHERE batch_id=? AND state='running'"} {
				if _, err := q.Exec(x, id); err != nil {
					return err
				}
			}
			return nil
		case "resume":
			say = "The list goes on where it stood."
			for _, x := range []string{"UPDATE batches SET state='running' WHERE id=?", "UPDATE runs SET state='queued',stop=0,ended_at=0 WHERE batch_id=? AND state IN ('held','stopped')", "UPDATE runs SET stop=0 WHERE batch_id=? AND state='running'"} {
				if _, err := q.Exec(x, id); err != nil {
					return err
				}
			}
			return nil
		case "repeat":
			rs, err := q.Query("SELECT id FROM runs WHERE batch_id=? AND state='failed' AND emptied=0", id)
			if err != nil {
				return err
			}
			ids := []int64{}
			for rs.Next() {
				var n int64
				if err := rs.Scan(&n); err != nil {
					_ = rs.Close()
					return err
				}
				ids = append(ids, n)
			}
			if err := errors.Join(rs.Err(), rs.Close()); err != nil {
				return err
			}
			if len(ids) == 0 {
				return fail("No row of this list has failed.")
			}
			for _, n := range ids {
				if err := again(q, n); err != nil {
					return err
				}
			}
			say = fmt.Sprintf("%d rows are repeated. What worked in them is not done again.", len(ids))
			_, err = q.Exec("UPDATE batches SET state='running' WHERE id=?", id)
			return err
		}
		return platform.ErrNotFound
	})
	if err != nil {
		return err
	}
	c.Audit("list."+do, l.S("name"))
	s.poke()
	return c.Go(fmt.Sprintf("/app/lists/%d", id), say)
}

// listCSV joins the rows of the file with their results.
func (s *service) listCSV(c *ctx) error {
	l, err := s.listOf(c)
	if err != nil {
		return err
	}
	rs, err := s.a.DB.All("SELECT id,row_n,row_doc,state,err,frozen_id FROM runs WHERE batch_id=? ORDER BY row_n", l.I("id"))
	if err != nil {
		return err
	}
	out := &flow.Grid{Cols: append([]string{}, fromJSON[[]string](l.S("cols"))...)}
	var g *flow.Graph
	var res []*flow.Node
	if len(rs) > 0 {
		f, err := s.a.DB.One("SELECT doc FROM frozen WHERE id=?", rs[0].I("frozen_id"))
		if err != nil {
			return err
		}
		if g, err = flow.Parse(f.S("doc")); err != nil {
			return err
		}
		res = g.Of("outtext", "outvalue", "outtable")
	}
	width := len(out.Cols)
	out.Cols = append(out.Cols, "State", "Reason")
	for _, n := range res {
		out.Cols = append(out.Cols, n.Get("title"))
	}
	for _, r := range rs {
		cells := fromJSON[[]string](r.S("row_doc"))
		for len(cells) < width {
			cells = append(cells, "")
		}
		cells = append(cells, r.S("state"), r.S("err"))
		var seen *flow.Seen
		if r.S("state") == flow.Done && len(res) > 0 {
			ss, err := s.a.DB.All("SELECT * FROM steps WHERE run_id=? AND iter=-1", r.I("id"))
			if err != nil {
				return err
			}
			steps, err := loadSteps(ss)
			if err != nil {
				return err
			}
			seen = flow.Look(g, steps)
		}
		for _, n := range res {
			x := ""
			if seen != nil {
				if v, ok := seen.In(n.ID, "value", -1); ok {
					x = v.Plain()
				}
			}
			cells = append(cells, x)
		}
		out.Rows = append(out.Rows, cells)
	}
	return attach(c, strings.TrimSuffix(flow.FileName(l.S("name")), ".csv")+"-results.csv", "text/csv; charset=utf-8", append([]byte("\xef\xbb\xbf"), flow.WriteCSV(out, ',', true)...))
}
