package app

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/imranbru99/auto-gpt-alternative-source-code/internal/flow"
	"github.com/imranbru99/auto-gpt-alternative-source-code/internal/platform"
)

const (
	workers  = 6
	perHouse = 4  // runs of one workspace at the same time, so that a long list does not hold up everybody else
	leaseFor = 20 // seconds without a sign of life until another worker takes over
)

// freeze stores a graph that will never change again and returns its number.
func freeze(q query, a Row, g *flow.Graph) (int64, error) {
	sum := g.Sum()
	if _, err := q.Exec("INSERT OR IGNORE INTO frozen(workspace_id,agent_id,sum,doc) VALUES(?,?,?,?)", a.I("workspace_id"), a.I("id"), sum, g.JSON()); err != nil {
		return 0, err
	}
	return count(q, "SELECT id FROM frozen WHERE agent_id=? AND sum=?", a.I("id"), sum)
}

func (s *service) release(q query, agent, n int64) (Row, error) {
	return one(q, "SELECT r.*,f.doc,f.sum,u.name AS who FROM releases r JOIN frozen f ON f.id=r.frozen_id LEFT JOIN users u ON u.id=r.created_by WHERE r.agent_id=? AND r.n=?", agent, n)
}

// begin describes a run that is about to be stored.
type begin struct {
	agent  Row
	frozen int64
	n      int64 // version, 0 for the draft
	origin string
	uid    int64
	inputs map[string]flow.Value
	day    string
	batch  int64
	row    int
	rowDoc string
	house  Row
}

// add stores a run in the queue, together with the files that came with it.
func (s *service) add(q query, b begin) (int64, error) {
	cap := b.agent.I("ceiling")
	if cap == 0 {
		cap = b.house.I("run_cap")
	}
	now := platform.Now()
	r := Row{"workspace_id": b.agent.I("workspace_id"), "agent_id": b.agent.I("id"), "frozen_id": b.frozen, "version": b.n, "origin": b.origin, "inputs": "{}", "day": b.day, "ceiling": cap, "created_by": b.uid, "created_at": now, "row_n": b.row, "row_doc": b.rowDoc}
	if b.batch > 0 {
		r["batch_id"] = b.batch
	}
	if s.hold {
		r["state"], r["lease"], r["lease_until"], r["started_at"] = "running", s.self, now+3600, now
	}
	id, err := insert(q, "runs", r)
	if err != nil {
		return 0, err
	}
	in := map[string]flow.Value{}
	for k, v := range b.inputs {
		if v.Blob != nil && v.Blob.ID == 0 {
			f, err := insert(q, "files", Row{"workspace_id": b.agent.I("workspace_id"), "run_id": id, "node": k, "name": v.Blob.Name, "mime": "application/octet-stream", "size": len(v.Blob.Data), "data": v.Blob.Data, "created_by": b.uid, "created_at": now})
			if err != nil {
				return 0, err
			}
			v.Blob = &flow.Blob{ID: f, Name: v.Blob.Name, Size: int64(len(v.Blob.Data))}
		}
		in[k] = v
	}
	_, err = q.Exec("UPDATE runs SET inputs=? WHERE id=?", toJSON(in), id)
	return id, err
}

func (s *service) today(uid int64) string {
	u, _ := s.a.DB.One("SELECT timezone FROM users WHERE id=?", uid)
	return time.Now().In(zone(u.S("timezone"))).Format("2006-01-02")
}

// launch starts one run of the released version, or of the draft when try is set.
// once keeps a caller that repeats itself from starting the same work twice.
func (s *service) launch(a Row, uid int64, origin string, try bool, once string, fill func(*flow.Graph) (map[string]flow.Value, error)) (int64, bool, error) {
	ws := a.I("workspace_id")
	if a.S("review") != "" {
		return 0, false, fail("This agent was imported. A manager has to look at what it may reach first.")
	}
	doc, n := a.S("doc"), int64(0)
	if !try {
		r, err := s.release(s.a.DB, a.I("id"), a.I("version"))
		if err != nil {
			return 0, false, err
		}
		if r == nil {
			return 0, false, fail("No version of this agent has been released yet.")
		}
		if a.S("state") != "on" {
			return 0, false, fail("This agent is switched off.")
		}
		doc, n = r.S("doc"), r.I("n")
	}
	g, err := flow.Parse(doc)
	if err != nil {
		return 0, false, err
	}
	if f := g.Check(); len(f) > 0 {
		return 0, false, fail("The agent cannot run yet. %s", f[0].Text)
	}
	in, err := fill(g)
	if err != nil {
		return 0, false, told(err)
	}
	scope, k, _ := strings.Cut(once, "|")
	before := func(q query) (int64, error) {
		if once == "" {
			return 0, nil
		}
		return count(q, "SELECT run_id FROM once WHERE workspace_id=? AND scope=? AND k=?", ws, scope, k)
	}
	if id, err := before(s.a.DB); err != nil || id > 0 {
		return id, true, err
	}
	if err := s.a.Spend(ws, "runs", 1); err != nil {
		return 0, false, err
	}
	var id int64
	again := false
	day := s.today(uid)
	err = s.do(func(q query) error {
		if id, err = before(q); err != nil || id > 0 {
			again = id > 0
			return err
		}
		h, err := s.house(q, ws)
		if err != nil {
			return err
		}
		f, err := freeze(q, a, g)
		if err != nil {
			return err
		}
		if id, err = s.add(q, begin{agent: a, frozen: f, n: n, origin: origin, uid: uid, inputs: in, day: day, house: h}); err != nil || once == "" {
			return err
		}
		_, err = insert(q, "once", Row{"workspace_id": ws, "scope": scope, "k": k, "run_id": id, "created_at": platform.Now()})
		return err
	})
	if err != nil || again {
		s.a.Meter(ws, "runs", -1)
	}
	s.poke()
	return id, again, err
}

func (s *service) poke() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

func (s *service) worker() {
	for {
		select {
		case <-s.bg.Done():
			return
		case <-s.wake:
		case <-time.After(700 * time.Millisecond):
		}
		for s.bg.Err() == nil && s.next() {
		}
	}
}

// next takes one run from the queue and works on it. Taking is a single statement, so two workers never get the same one.
func (s *service) next() bool {
	now := time.Now().Unix()
	if s.a.DB.Int("SELECT EXISTS(SELECT 1 FROM runs WHERE state='queued') OR EXISTS(SELECT 1 FROM runs WHERE state='running' AND lease_until<?)", now) == 0 {
		return false
	}
	lease := s.self + "-" + platform.Token(6)
	rs, err := s.a.DB.All(`UPDATE runs SET state='running',lease=?1,lease_until=?2,tries=tries+1,started_at=CASE started_at WHEN 0 THEN ?3 ELSE started_at END
		WHERE id=(SELECT id FROM runs WHERE (state='queued' OR state='running' AND lease_until<?3)
			AND workspace_id NOT IN (SELECT workspace_id FROM runs WHERE state='running' AND lease_until>=?3 GROUP BY workspace_id HAVING COUNT(*)>=?4)
			ORDER BY batch_id IS NOT NULL, id LIMIT 1) RETURNING *`, lease, now+leaseFor, now, perHouse)
	if err != nil {
		slog.Warn("queue", "err", err)
		return false
	}
	if len(rs) == 0 {
		return false
	}
	s.poke() // there may be more for the next worker
	s.work(rs[0])
	return true
}

func (s *service) work(run Row) {
	id := run.I("id")
	c, cancel := context.WithCancel(s.bg)
	defer cancel()
	go func() { // signs of life
		t := time.NewTicker(leaseFor / 4 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-c.Done():
				return
			case <-t.C:
				if n, err := s.a.DB.Changed("UPDATE runs SET lease_until=? WHERE id=? AND lease=? AND state='running'", time.Now().Unix()+leaseFor, id, run.S("lease")); err == nil && n == 0 {
					cancel()
					return
				}
			}
		}
	}()
	s.tell(run)
	out, err := s.execute(c, run)
	switch {
	case errors.Is(err, errLost):
		return
	case s.bg.Err() != nil: // the server goes down; the run is free for whoever comes next
		_, _ = s.a.DB.Run("UPDATE runs SET lease_until=0 WHERE id=? AND lease=? AND state='running'", id, run.S("lease"))
		return
	case c.Err() != nil:
		return
	case err != nil:
		slog.Error("run", "id", id, "err", err)
		out = flow.Outcome{State: flow.Failed, Err: "The server had a problem with this run. The details are in its log."}
	}
	s.end(run, out)
}

func (s *service) execute(c context.Context, run Row) (out flow.Outcome, err error) {
	defer func() {
		if v := recover(); v != nil {
			err = fmt.Errorf("panic: %v", v)
		}
	}()
	id := run.I("id")
	f, err := s.a.DB.One("SELECT doc FROM frozen WHERE id=?", run.I("frozen_id"))
	if err != nil || f == nil {
		return out, errors.Join(err, errors.New("the graph is missing"))
	}
	g, err := flow.Parse(f.S("doc"))
	if err != nil {
		return out, err
	}
	w := &world{s: s, run: run, ws: run.I("workspace_id"), g: g, inputs: fromJSON[map[string]flow.Value](run.S("inputs")), free: s.holidays(run.I("workspace_id"))}
	if err := s.do(func(q query) error {
		if err := w.mine(q); err != nil {
			return err
		}
		_, err := q.Exec("DELETE FROM steps WHERE run_id=? AND state IN ('waiting','unsure')", id)
		return err
	}); err != nil {
		return out, err
	}
	rs, err := s.a.DB.All("SELECT * FROM steps WHERE run_id=?", id)
	if err != nil {
		return out, err
	}
	old, err := loadSteps(rs)
	if err != nil {
		return out, err
	}
	return flow.Run(c, g, w, old)
}

// end writes the outcome down. An answer that came while the worker was finishing sends the run back into the queue.
func (s *service) end(run Row, out flow.Outcome) {
	id, state := run.I("id"), out.State
	err := s.do(func(q query) error {
		w := &world{s: s, run: run}
		if err := w.mine(q); err != nil {
			return err
		}
		now, err := one(q, "SELECT stop FROM runs WHERE id=?", id)
		if err != nil {
			return err
		}
		switch {
		case now.B("stop") && state != flow.Done && state != flow.Failed:
			state = "stopped"
		case state == "stopped":
			state = "queued"
		case state == flow.Waiting:
			n, err := count(q, "SELECT COUNT(*) FROM asks k JOIN steps t ON t.run_id=k.run_id AND t.node=k.node AND t.iter=k.iter AND t.state='waiting' WHERE k.run_id=? AND k.state<>'open' AND k.id=(SELECT MAX(id) FROM asks m WHERE m.run_id=k.run_id AND m.node=k.node AND m.iter=k.iter)", id)
			if err != nil {
				return err
			}
			if n > 0 {
				state = "queued"
			}
		}
		if state == flow.Failed || state == "stopped" {
			if _, err := q.Exec("UPDATE asks SET state='closed' WHERE run_id=? AND state='open'", id); err != nil {
				return err
			}
		}
		_, err = q.Exec("UPDATE runs SET state=?,node=?,err=?,stop=0,lease='',lease_until=0,ended_at=? WHERE id=?", state, out.Node, out.Err, platform.Now(), id)
		return err
	})
	if err != nil {
		if !errors.Is(err, errLost) {
			slog.Error("end of a run", "id", id, "err", err)
		}
		return
	}
	run["state"] = state
	s.tell(run)
	if state == "queued" {
		s.poke()
		return
	}
	name, _ := s.a.DB.One("SELECT name FROM agents WHERE id=?", run.I("agent_id"))
	if b := run.I("batch_id"); b > 0 {
		if s.a.DB.Int("SELECT COUNT(*) FROM runs WHERE batch_id=? AND state IN ('queued','running')", b) == 0 {
			if n, _ := s.a.DB.Changed("UPDATE batches SET state='done' WHERE id=? AND state='running'", b); n > 0 {
				s.a.Notify(run.I("created_by"), "Every row of a list is worked through: "+name.S("name"), fmt.Sprintf("/app/lists/%d", b))
			}
		}
		return
	}
	href := fmt.Sprintf("/app/journal/%d", id)
	switch {
	case state == flow.Unsure:
		s.a.Notify(run.I("created_by"), "A request got no answer. Please have a look: "+name.S("name"), href)
	case state == flow.Failed && run.S("origin") != "try" && run.S("origin") != "form":
		s.a.Notify(run.I("created_by"), "A run did not work: "+name.S("name"), href)
	}
}

// tell lets open pages know that a run moved. It carries numbers only, and pages ask again with their own rights.
func (s *service) tell(run Row) {
	s.a.Hub.Publish(fmt.Sprintf("ws:%d", run.I("workspace_id")), "run", Row{"id": run.I("id"), "list": run.I("batch_id")})
}

// upload is a file as it arrives.
type upload struct {
	name string
	data []byte
}

func (u *upload) value() (flow.Value, error) {
	if len(u.data) == 0 {
		return flow.Value{}, flow.Problem("The file “" + platform.Trunc(60, u.name) + "” is empty.")
	}
	if len(u.data) > flow.MaxFile {
		return flow.Value{}, flow.Problem("A file can have up to 5 MB.")
	}
	return flow.Value{Kind: flow.File, Blob: &flow.Blob{Name: flow.FileName(u.name), Data: u.data, Size: int64(len(u.data))}}, nil
}

// parse reads a form with files. Everything larger than the limit of the server is refused in words.
func parse(c *ctx) error {
	if err := c.R.ParseMultipartForm(8 << 20); err != nil && !errors.Is(err, http.ErrNotMultipart) {
		return fail("The upload is larger than 5 MB, or it broke off.")
	}
	return nil
}

func formFile(c *ctx, name string) (*upload, error) {
	f, h, err := c.R.FormFile(name)
	if err != nil {
		if errors.Is(err, http.ErrMissingFile) || errors.Is(err, http.ErrNotMultipart) {
			return nil, nil
		}
		return nil, fail("The upload broke off, or it is larger than 5 MB.")
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, flow.MaxFile+1))
	if err != nil {
		return nil, fail("The upload broke off.")
	}
	return &upload{h.Filename, b}, nil
}

// fromForm reads the values for the form fields of an agent.
func fromForm(c *ctx) func(*flow.Graph) (map[string]flow.Value, error) {
	return func(g *flow.Graph) (map[string]flow.Value, error) {
		out := map[string]flow.Value{}
		for _, n := range g.Of("field") {
			label := n.Get("label")
			if n.Get("kind") == "file" {
				u, err := formFile(c, "f_"+n.ID)
				if err != nil {
					return nil, err
				}
				if u == nil || u.name == "" {
					if n.Get("optional") != "yes" {
						return nil, fail("“%s” needs a file.", label)
					}
					continue
				}
				if out[n.ID], err = u.value(); err != nil {
					return nil, fail("“%s”: %s", label, err)
				}
				continue
			}
			s := c.R.FormValue("f_" + n.ID)
			if strings.TrimSpace(s) == "" {
				if n.Get("optional") != "yes" {
					return nil, fail("“%s” is empty.", label)
				}
				continue
			}
			v, err := n.Fill(s)
			if err != nil {
				return nil, fail("“%s”: %s", label, err)
			}
			out[n.ID] = v
		}
		return out, nil
	}
}

// fromMap reads values that another program sent. A field is named by its question or by the number of its block.
func fromMap(m map[string]any) func(*flow.Graph) (map[string]flow.Value, error) {
	return func(g *flow.Graph) (map[string]flow.Value, error) {
		out, used := map[string]flow.Value{}, map[string]bool{}
		for _, n := range g.Of("field") {
			label := n.Get("label")
			var x any
			for k, v := range m {
				if k == n.ID || strings.EqualFold(strings.TrimSpace(k), label) {
					x, used[k] = v, true
				}
			}
			if x == nil {
				if n.Get("optional") != "yes" {
					return nil, fail("The value for “%s” is missing.", label)
				}
				continue
			}
			var v flow.Value
			var err error
			if n.Get("kind") == "file" {
				f, ok := x.(map[string]any)
				if !ok {
					return nil, fail("“%s” is a file. Send an object with name and text, or with name and base64.", label)
				}
				u := &upload{name: "file"}
				if s, ok := f["name"].(string); ok {
					u.name = s
				}
				if t, ok := f["text"].(string); ok {
					u.data = []byte(t)
				} else if t, ok := f["base64"].(string); ok {
					if u.data, err = base64.StdEncoding.DecodeString(t); err != nil {
						return nil, fail("“%s”: the file is not valid base64.", label)
					}
				}
				v, err = u.value()
			} else {
				switch t := x.(type) {
				case string:
					v, err = n.Fill(t)
				case bool:
					v, err = n.Fill(map[bool]string{true: "yes", false: "no"}[t])
				case fmt.Stringer: // a number, as it was written
					v, err = n.Fill(t.String())
				default:
					err = flow.Problem("this is not a single value")
				}
			}
			if err != nil {
				return nil, fail("“%s”: %s", label, err)
			}
			out[n.ID] = v
		}
		for k := range m {
			if !used[k] {
				return nil, fail("The agent has no field “%s”.", platform.Trunc(60, k))
			}
		}
		return out, nil
	}
}

// guess puts an estimate into words.
type guess struct {
	Likely, Most       string
	Calls, Tokens      int64
	Cap, Left          string
	None, Loops, Tight bool
}

func (s *service) guess(a Row, g *flow.Graph, times int) (guess, error) {
	ws := a.I("workspace_id")
	h, err := s.house(s.a.DB, ws)
	if err != nil {
		return guess{}, err
	}
	e, k := g.Guess(0), int64(max(1, times))
	cap := a.I("ceiling")
	if cap == 0 {
		cap = h.I("run_cap")
	}
	left := max(0, h.I("month_cap")-s.a.DB.Int("SELECT COALESCE(SUM(cost+reserved),0) FROM questions WHERE workspace_id=? AND month=?", ws, month()))
	likely, most := price(e.Tokens, h.I("price"))*k, min(price(e.MostTokens, h.I("price")), cap)*k
	return guess{Likely: money(likely), Most: money(min(most, left)), Calls: e.Calls * k, Tokens: e.Tokens * k, Cap: money(cap), Left: money(left), None: e.Calls == 0, Loops: e.Loops, Tight: likely > min(left, cap*k)}, nil
}

// again prepares a failed or stopped run for going on. Only what did not work is done again; paid answers that could be used stay.
func again(q query, run int64) error {
	for _, x := range []string{
		"UPDATE questions SET state='old' WHERE run_id=? AND state='back' AND EXISTS(SELECT 1 FROM steps t WHERE t.run_id=questions.run_id AND t.node=questions.node AND t.iter=questions.iter AND t.state='failed' AND t.retire=1)",
		"DELETE FROM picks WHERE run_id=? AND EXISTS(SELECT 1 FROM steps t WHERE t.run_id=picks.run_id AND t.node=picks.node AND t.iter=picks.iter AND t.state='failed' AND t.retire=1)",
		"DELETE FROM steps WHERE run_id=? AND state='failed'",
		"UPDATE asks SET state='closed' WHERE run_id=? AND state='late'",
		"UPDATE runs SET state='queued',node='',err='',stop=0,ended_at=0 WHERE id=?",
	} {
		if _, err := q.Exec(x, run); err != nil {
			return err
		}
	}
	return nil
}

func (s *service) reopen(batch int64) {
	if batch > 0 {
		_, _ = s.a.DB.Run("UPDATE batches SET state='running' WHERE id=? AND state='done'", batch)
	}
}

// tidy closes questions whose time ran out and deletes the contents of old runs.
func (s *service) tidy(now time.Time) {
	rs, _ := s.a.DB.All("SELECT id,run_id FROM asks WHERE state='open' AND due<? LIMIT 500", now.Unix())
	for _, r := range rs {
		_ = s.do(func(q query) error {
			n, err := changed(q, "UPDATE asks SET state='late' WHERE id=? AND state='open'", r.I("id"))
			if err == nil && n > 0 {
				_, err = q.Exec("UPDATE runs SET state='queued' WHERE id=? AND state='waiting'", r.I("run_id"))
			}
			return err
		})
	}
	hs, _ := s.a.DB.All("SELECT r.id FROM runs r LEFT JOIN house h ON h.workspace_id=r.workspace_id WHERE r.emptied=0 AND r.state IN ('done','failed','stopped') AND COALESCE(h.keep_days,90)>0 AND r.ended_at>0 AND r.ended_at<?-86400*COALESCE(h.keep_days,90) LIMIT 500", now.Unix())
	for _, r := range hs {
		if err := s.empty(r.I("id")); err != nil {
			slog.Error("deleting old contents", "err", err)
		}
	}
	_, _ = s.a.DB.Run("DELETE FROM once WHERE created_at<?", now.AddDate(0, 0, -30).Unix())
	_, _ = s.a.DB.Run("DELETE FROM files WHERE batch_id IS NOT NULL AND NOT EXISTS(SELECT 1 FROM runs r WHERE r.batch_id=files.batch_id AND r.emptied=0)")
}

// empty deletes what went through a run. That it took place, what it cost and how it ended stays.
func (s *service) empty(run int64) error {
	return s.do(func(q query) error {
		for _, x := range []string{"DELETE FROM steps WHERE run_id=?", "DELETE FROM picks WHERE run_id=?", "DELETE FROM asks WHERE run_id=?", "DELETE FROM files WHERE run_id=?", "DELETE FROM sendings WHERE run_id=?", "UPDATE questions SET answer='',print='' WHERE run_id=?", "UPDATE runs SET inputs='{}',row_doc='',err='',emptied=1 WHERE id=?"} {
			if _, err := q.Exec(x, run); err != nil {
				return err
			}
		}
		return nil
	})
}
