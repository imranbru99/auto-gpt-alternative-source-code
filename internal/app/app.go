package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/imranbru99/auto-gpt-alternative-source-code/internal/agent"
	"github.com/imranbru99/auto-gpt-alternative-source-code/internal/flow"
	"github.com/imranbru99/auto-gpt-alternative-source-code/internal/platform"
)

type (
	// Row is a database record.
	Row = platform.Row
	ctx = platform.Ctx
)

// An agent has a draft that people change on the bench, and releases that never change. Every run belongs to one
// frozen graph, so a change of the draft cannot reach a run that has already begun.
// Money is counted in millionths of a dollar.
const schema = `
CREATE TABLE IF NOT EXISTS agents(id INTEGER PRIMARY KEY, workspace_id INTEGER NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE, name TEXT NOT NULL, purpose TEXT NOT NULL DEFAULT '', state TEXT NOT NULL DEFAULT 'off', review TEXT NOT NULL DEFAULT '', version INTEGER NOT NULL DEFAULT 0, doc TEXT NOT NULL, rev INTEGER NOT NULL DEFAULT 1, private INTEGER NOT NULL DEFAULT 0, ceiling INTEGER NOT NULL DEFAULT 0, created_by INTEGER NOT NULL, created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS agents_ws ON agents(workspace_id);
CREATE TABLE IF NOT EXISTS edits(id INTEGER PRIMARY KEY, workspace_id INTEGER NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE, agent_id INTEGER NOT NULL REFERENCES agents(id) ON DELETE CASCADE, doc TEXT NOT NULL, what TEXT NOT NULL, created_by INTEGER NOT NULL, created_at INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS edits_agent ON edits(agent_id);
CREATE TABLE IF NOT EXISTS frozen(id INTEGER PRIMARY KEY, workspace_id INTEGER NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE, agent_id INTEGER NOT NULL REFERENCES agents(id) ON DELETE CASCADE, sum TEXT NOT NULL, doc TEXT NOT NULL, UNIQUE(agent_id,sum));
CREATE TABLE IF NOT EXISTS releases(id INTEGER PRIMARY KEY, workspace_id INTEGER NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE, agent_id INTEGER NOT NULL REFERENCES agents(id) ON DELETE CASCADE, n INTEGER NOT NULL, frozen_id INTEGER NOT NULL REFERENCES frozen(id), note TEXT NOT NULL DEFAULT '', cases INTEGER NOT NULL, created_by INTEGER NOT NULL, created_at INTEGER NOT NULL, UNIQUE(agent_id,n));
CREATE TABLE IF NOT EXISTS cases(id INTEGER PRIMARY KEY, workspace_id INTEGER NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE, agent_id INTEGER NOT NULL REFERENCES agents(id) ON DELETE CASCADE, name TEXT NOT NULL, doc TEXT NOT NULL, created_by INTEGER NOT NULL, created_at INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS cases_agent ON cases(agent_id);
CREATE TABLE IF NOT EXISTS verdicts(case_id INTEGER NOT NULL REFERENCES cases(id) ON DELETE CASCADE, workspace_id INTEGER NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE, sum TEXT NOT NULL, ok INTEGER NOT NULL, detail TEXT NOT NULL, created_at INTEGER NOT NULL, PRIMARY KEY(case_id,sum));
CREATE TABLE IF NOT EXISTS batches(id INTEGER PRIMARY KEY, workspace_id INTEGER NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE, agent_id INTEGER NOT NULL REFERENCES agents(id) ON DELETE CASCADE, name TEXT NOT NULL, version INTEGER NOT NULL, state TEXT NOT NULL DEFAULT 'running', ceiling INTEGER NOT NULL DEFAULT 0, cols TEXT NOT NULL, created_by INTEGER NOT NULL, created_at INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS runs(id INTEGER PRIMARY KEY, workspace_id INTEGER NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE, agent_id INTEGER NOT NULL REFERENCES agents(id) ON DELETE CASCADE, frozen_id INTEGER NOT NULL REFERENCES frozen(id), version INTEGER NOT NULL DEFAULT 0, batch_id INTEGER REFERENCES batches(id) ON DELETE CASCADE, row_n INTEGER NOT NULL DEFAULT 0, row_doc TEXT NOT NULL DEFAULT '', origin TEXT NOT NULL, state TEXT NOT NULL DEFAULT 'queued', inputs TEXT NOT NULL, day TEXT NOT NULL, ceiling INTEGER NOT NULL DEFAULT 0, node TEXT NOT NULL DEFAULT '', err TEXT NOT NULL DEFAULT '', stop INTEGER NOT NULL DEFAULT 0, lease TEXT NOT NULL DEFAULT '', lease_until INTEGER NOT NULL DEFAULT 0, tries INTEGER NOT NULL DEFAULT 0, emptied INTEGER NOT NULL DEFAULT 0, created_by INTEGER NOT NULL, created_at INTEGER NOT NULL, started_at INTEGER NOT NULL DEFAULT 0, ended_at INTEGER NOT NULL DEFAULT 0);
CREATE INDEX IF NOT EXISTS runs_state ON runs(state,id);
CREATE INDEX IF NOT EXISTS runs_agent ON runs(agent_id,id);
CREATE INDEX IF NOT EXISTS runs_ws ON runs(workspace_id,state);
CREATE INDEX IF NOT EXISTS runs_batch ON runs(batch_id,row_n);
CREATE TABLE IF NOT EXISTS steps(run_id INTEGER NOT NULL REFERENCES runs(id) ON DELETE CASCADE, workspace_id INTEGER NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE, node TEXT NOT NULL, iter INTEGER NOT NULL, state TEXT NOT NULL, out BLOB, err TEXT NOT NULL DEFAULT '', note TEXT NOT NULL DEFAULT '', retire INTEGER NOT NULL DEFAULT 0, ms INTEGER NOT NULL DEFAULT 0, at INTEGER NOT NULL, PRIMARY KEY(run_id,node,iter)) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS questions(id INTEGER PRIMARY KEY, workspace_id INTEGER NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE, agent_id INTEGER NOT NULL, run_id INTEGER REFERENCES runs(id) ON DELETE SET NULL, batch_id INTEGER, node TEXT NOT NULL, iter INTEGER NOT NULL, k INTEGER NOT NULL, state TEXT NOT NULL, print TEXT NOT NULL, answer TEXT NOT NULL DEFAULT '', tokens INTEGER NOT NULL DEFAULT 0, reserved INTEGER NOT NULL DEFAULT 0, cost INTEGER NOT NULL DEFAULT 0, month TEXT NOT NULL, created_at INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS questions_run ON questions(run_id,node,iter,k);
CREATE INDEX IF NOT EXISTS questions_month ON questions(workspace_id,month);
CREATE INDEX IF NOT EXISTS questions_batch ON questions(batch_id);
CREATE TABLE IF NOT EXISTS sendings(id INTEGER PRIMARY KEY, workspace_id INTEGER NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE, run_id INTEGER NOT NULL REFERENCES runs(id) ON DELETE CASCADE, node TEXT NOT NULL, iter INTEGER NOT NULL, state TEXT NOT NULL, once TEXT NOT NULL, target TEXT NOT NULL, status INTEGER NOT NULL DEFAULT 0, answer TEXT NOT NULL DEFAULT '', created_at INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS sendings_run ON sendings(run_id,node,iter);
CREATE TABLE IF NOT EXISTS picks(run_id INTEGER NOT NULL REFERENCES runs(id) ON DELETE CASCADE, workspace_id INTEGER NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE, node TEXT NOT NULL, iter INTEGER NOT NULL, k INTEGER NOT NULL, doc TEXT NOT NULL, PRIMARY KEY(run_id,node,iter,k)) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS asks(id INTEGER PRIMARY KEY, workspace_id INTEGER NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE, run_id INTEGER NOT NULL REFERENCES runs(id) ON DELETE CASCADE, node TEXT NOT NULL, iter INTEGER NOT NULL, state TEXT NOT NULL DEFAULT 'open', doc TEXT NOT NULL, about BLOB, who TEXT NOT NULL, starter INTEGER NOT NULL, answer TEXT NOT NULL DEFAULT '', answered_by INTEGER NOT NULL DEFAULT 0, due INTEGER NOT NULL, created_at INTEGER NOT NULL, answered_at INTEGER NOT NULL DEFAULT 0);
CREATE INDEX IF NOT EXISTS asks_ws ON asks(workspace_id,state);
CREATE INDEX IF NOT EXISTS asks_run ON asks(run_id,node,iter);
CREATE TABLE IF NOT EXISTS files(id INTEGER PRIMARY KEY, workspace_id INTEGER NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE, run_id INTEGER REFERENCES runs(id) ON DELETE CASCADE, batch_id INTEGER REFERENCES batches(id) ON DELETE CASCADE, node TEXT NOT NULL DEFAULT '', name TEXT NOT NULL, mime TEXT NOT NULL, size INTEGER NOT NULL, data BLOB NOT NULL, created_by INTEGER NOT NULL, created_at INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS files_run ON files(run_id);
CREATE TABLE IF NOT EXISTS connections(id INTEGER PRIMARY KEY, workspace_id INTEGER NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE, name TEXT NOT NULL COLLATE NOCASE, base TEXT NOT NULL, kind TEXT NOT NULL, header TEXT NOT NULL DEFAULT '', secret TEXT NOT NULL DEFAULT '', sign TEXT NOT NULL DEFAULT '', created_by INTEGER NOT NULL, created_at INTEGER NOT NULL, UNIQUE(workspace_id,name));
CREATE TABLE IF NOT EXISTS clocks(id INTEGER PRIMARY KEY, workspace_id INTEGER NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE, agent_id INTEGER NOT NULL REFERENCES agents(id) ON DELETE CASCADE, every TEXT NOT NULL, at TEXT NOT NULL, on_day INTEGER NOT NULL DEFAULT 0, zone TEXT NOT NULL, inputs TEXT NOT NULL, active INTEGER NOT NULL DEFAULT 1, next_at INTEGER NOT NULL, last_at INTEGER NOT NULL DEFAULT 0, last_err TEXT NOT NULL DEFAULT '', created_by INTEGER NOT NULL, created_at INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS doors(id INTEGER PRIMARY KEY, workspace_id INTEGER NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE, agent_id INTEGER NOT NULL REFERENCES agents(id) ON DELETE CASCADE, kind TEXT NOT NULL, token TEXT NOT NULL UNIQUE, secret TEXT NOT NULL DEFAULT '', active INTEGER NOT NULL DEFAULT 1, created_by INTEGER NOT NULL, created_at INTEGER NOT NULL, UNIQUE(agent_id,kind));
CREATE TABLE IF NOT EXISTS once(workspace_id INTEGER NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE, scope TEXT NOT NULL, k TEXT NOT NULL, run_id INTEGER NOT NULL, created_at INTEGER NOT NULL, PRIMARY KEY(workspace_id,scope,k)) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS house(workspace_id INTEGER PRIMARY KEY REFERENCES workspaces(id) ON DELETE CASCADE, price INTEGER NOT NULL DEFAULT 2000, month_cap INTEGER NOT NULL DEFAULT 20000000, run_cap INTEGER NOT NULL DEFAULT 500000, keep_days INTEGER NOT NULL DEFAULT 90);
CREATE TABLE IF NOT EXISTS shelf(id INTEGER PRIMARY KEY, workspace_id INTEGER NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE, name TEXT NOT NULL, purpose TEXT NOT NULL, doc TEXT NOT NULL, created_by INTEGER NOT NULL, created_at INTEGER NOT NULL);
`

type service struct {
	a    *platform.App
	bg   context.Context
	wake chan struct{}
	self string // name of this process in leases
	hold bool   // new runs belong to this process at once and never reach the queue; for the demo workspace
}

func newService(a *platform.App, bg context.Context) *service {
	return &service{a: a, bg: bg, wake: make(chan struct{}, 1), self: platform.Token(6)}
}

// Setup adds the product to the platform.
func Setup(bg context.Context, a *platform.App) error {
	s := newService(a, bg)
	if _, err := a.DB.Exec(schema); err != nil {
		return err
	}
	for _, r := range modules() {
		if err := a.AddResource(r); err != nil {
			return err
		}
	}
	s.benchRoutes()
	s.runRoutes()
	s.batchRoutes()
	s.caseRoutes()
	s.triggerRoutes()
	s.galleryRoutes()
	s.houseRoutes()
	s.apiRoutes()
	a.Dashboard = s.desk
	a.Starter = s.starter
	for range workers {
		go s.worker()
	}
	a.Every(bg, 15*time.Second, func(context.Context) { s.clock(time.Now()) })
	a.Every(bg, 10*time.Minute, func(context.Context) { s.tidy(time.Now()) })
	return nil
}

func modules() []*platform.Resource {
	return []*platform.Resource{
		{Key: "wordings", Title: "Standard texts", Singular: "standard text", Icon: "file", Order: "title", Desc: "Texts that several agents use, such as a greeting, a legal notice or an address. The block “Standard text” takes them by their title, in the wording that they have when the run gets there.", Fields: []platform.Field{
			{Name: "title", Label: "Title", Type: "text", Required: true, List: true},
			{Name: "text", Label: "Text", Type: "textarea", Required: true, List: true},
		}, Check: func(c *ctx, r Row) error {
			if utf8.RuneCountInString(r.S("title")) > 80 || len(r.S("text")) > 20000 {
				return fail("A standard text can have a title of 80 and a text of 20,000 characters.")
			}
			return nil
		}},
		{Key: "holidays", Title: "Holidays", Singular: "holiday", Icon: "clock", Order: "day", Desc: "Days on which your office is closed. Blocks that count working days skip them, and Saturdays and Sundays.", Fields: []platform.Field{
			{Name: "name", Label: "Name", Type: "text", Required: true, List: true},
			{Name: "day", Label: "Day", Type: "date", Required: true, List: true},
		}, Check: func(c *ctx, r Row) error {
			if utf8.RuneCountInString(r.S("name")) > 80 {
				return fail("The name can have 80 characters.")
			}
			if _, err := flow.ParseDate(r.S("day")); err != nil {
				return fail("%s", err)
			}
			return nil
		}},
	}
}

func fail(f string, a ...any) error { return platform.UserError(fmt.Sprintf(f, a...)) }

// told makes a problem of the graph readable for the person.
func told(err error) error {
	var p flow.Problem
	var u flow.Unusable
	if errors.As(err, &p) {
		return platform.UserError(p)
	}
	if errors.As(err, &u) {
		return platform.UserError(u.Problem)
	}
	return err
}

type query interface {
	Query(string, ...any) (*sql.Rows, error)
	Exec(string, ...any) (sql.Result, error)
}

func one(q query, text string, args ...any) (Row, error) {
	rs, err := q.Query(text, args...)
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	cols, err := rs.Columns()
	if err != nil || !rs.Next() {
		return nil, errors.Join(err, rs.Err())
	}
	vals, ptrs, r := make([]any, len(cols)), make([]any, len(cols)), Row{}
	for i := range vals {
		ptrs[i] = &vals[i]
	}
	if err := rs.Scan(ptrs...); err != nil {
		return nil, err
	}
	for i, c := range cols {
		if b, ok := vals[i].([]byte); ok {
			vals[i] = string(b)
		}
		r[c] = vals[i]
	}
	return r, nil
}

func count(q query, text string, args ...any) (int64, error) {
	r, err := one(q, text, args...)
	for _, k := range r {
		return Row{"n": k}.I("n"), err
	}
	return 0, err
}

func changed(q query, text string, args ...any) (int64, error) {
	r, err := q.Exec(text, args...)
	if err != nil {
		return 0, err
	}
	return r.RowsAffected()
}

func insert(q query, table string, r Row) (int64, error) {
	cols, marks, args := []string{}, []string{}, []any{}
	for k, v := range r {
		cols, marks, args = append(cols, k), append(marks, "?"), append(args, v)
	}
	res, err := q.Exec("INSERT INTO "+table+"("+strings.Join(cols, ",")+") VALUES("+strings.Join(marks, ",")+")", args...)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// do runs fn in one transaction. The database lets only one writer in at a time.
// fn must use the query it is given and nothing else of the database.
func (s *service) do(fn func(query) error) error {
	t, err := s.a.DB.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = t.Rollback() }()
	if err := fn(t); err != nil {
		return err
	}
	return t.Commit()
}

func toJSON(v any) string { b, _ := json.Marshal(v); return string(b) }

func fromJSON[T any](s string) T {
	var v T
	_ = json.Unmarshal([]byte(s), &v)
	return v
}

// render adds what every page of the product may need: a way to write small amounts of money, and the kinds of values.
func (s *service) render(c *ctx, name string, d Row) error {
	d["Usd"], d["Kinds"] = money, flow.Kinds
	return c.Render(name, d)
}

// house reads the limits of a workspace.
func (s *service) house(q query, ws int64) (Row, error) {
	h, err := one(q, "SELECT * FROM house WHERE workspace_id=?", ws)
	if err != nil || h != nil {
		return h, err
	}
	return Row{"workspace_id": ws, "price": int64(2000), "month_cap": int64(20_000_000), "run_cap": int64(500_000), "keep_days": int64(90)}, nil
}

// model returns the language model of a workspace. The kit gives no name when none is connected.
func (s *service) model(ws int64) agent.Model {
	t := 0.0
	w, _ := s.a.DB.One("SELECT * FROM workspaces WHERE id=?", ws)
	if w.S("llm_base") != "" && w.S("llm_model") != "" {
		return agent.Model{Base: w.S("llm_base"), Name: w.S("llm_model"), Key: s.a.Open(w.S("llm_key")), AllowPrivate: s.a.Cfg.AllowPrivateNet, Temperature: &t}
	}
	return agent.Model{Base: s.a.Cfg.LLMBase, Name: s.a.Cfg.LLMModel, Key: s.a.Cfg.LLMKey, AllowPrivate: true, Temperature: &t}
}

func (s *service) hasModel(ws int64) bool { return s.model(ws).Ready() }

// money writes millionths of a dollar. Small amounts keep enough places to be told apart from nothing.
func money(n int64) string {
	switch {
	case n == 0:
		return "$0.00"
	case n < 10_000:
		return fmt.Sprintf("$%.4f", float64(n)/1e6)
	}
	return fmt.Sprintf("$%.2f", float64(n)/1e6)
}

// dollars reads an amount that a person typed.
func dollars(s string) (int64, error) {
	r, err := flow.ParseNumber(s)
	if err != nil {
		return 0, told(err)
	}
	f, _ := r.Float64()
	if f < 0 || f > 1e6 {
		return 0, fail("An amount lies between 0 and 1,000,000 dollars.")
	}
	return int64(f*1e6 + .5), nil
}

func zone(name string) *time.Location {
	l, err := time.LoadLocation(name)
	if err != nil {
		return time.UTC
	}
	return l
}

// agent loads an agent of the workspace.
func (s *service) agent(c *ctx) (Row, error) {
	r, err := s.a.DB.One("SELECT * FROM agents WHERE id=? AND workspace_id=?", c.ID("id"), c.WSID())
	if err != nil {
		return nil, err
	}
	if r == nil {
		return nil, platform.ErrNotFound
	}
	return r, nil
}
