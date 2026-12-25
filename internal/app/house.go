package app

import (
	"fmt"
	"net"
	"net/url"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/imranbru99/auto-gpt-alternative-source-code/internal/platform"
)

func (s *service) houseRoutes() {
	a := s.a
	a.Member("GET /app/connections", "editor", s.connections)
	a.Member("POST /app/connections", "manager", s.saveConnection)
	a.Member("POST /app/connections/{id}/delete", "manager", s.deleteConnection)
	a.Member("GET /app/costs", "viewer", s.costs)
	a.Member("POST /app/costs", "manager", s.saveCosts)
}

func (s *service) connections(c *ctx) error {
	rs, err := s.a.DB.All("SELECT id,name,base,kind,header,secret<>'' AS has_secret,sign<>'' AS has_sign,created_at FROM connections WHERE workspace_id=? ORDER BY name", c.WSID())
	if err != nil {
		return err
	}
	return s.render(c, "connections", Row{"Title": "Connections", "Rows": rs, "Manage": c.Can("manager")})
}

var goodHeader = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9-]{0,60}$`)

// base checks the address of a connection and returns it without a slash at the end.
func (s *service) base(x string) (string, error) {
	u, err := url.Parse(strings.TrimRight(strings.TrimSpace(x), "/"))
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || len(x) > 300 || strings.Contains(u.Path, "..") {
		return "", fail("Write the address like https://api.example.com/v1, without a user name or a question mark.")
	}
	private := s.a.Cfg.AllowPrivateNet
	if u.Scheme != "https" && !(private && u.Scheme == "http") {
		return "", fail("The address has to begin with https://.")
	}
	if ip := net.ParseIP(u.Hostname()); ip != nil && !private && (ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsUnspecified()) {
		return "", fail("This address is private. This server only connects to public addresses.")
	}
	return u.Scheme + "://" + strings.ToLower(u.Host) + u.EscapedPath(), nil
}

// saveConnection stores a connection. Secrets belong to the address they were saved for: a new address needs new ones.
func (s *service) saveConnection(c *ctx) error {
	name, kind, header := strings.Join(strings.Fields(c.F("name")), " "), c.F("kind"), c.F("header")
	if name == "" || utf8.RuneCountInString(name) > 60 {
		return fail("A connection needs a name of up to 60 characters.")
	}
	base, err := s.base(c.F("base"))
	if err != nil {
		return err
	}
	secret, key := c.R.FormValue("secret"), c.R.FormValue("sign")
	if len(secret) > 4000 || len(key) > 4000 || strings.ContainsAny(secret, "\r\n") {
		return fail("A secret has up to 4,000 characters on one line.")
	}
	switch kind {
	case "none":
		secret, header = "", ""
	case "bearer", "basic":
		header = ""
	case "header":
		l := strings.ToLower(header)
		if !goodHeader.MatchString(header) || l == "host" || l == "content-length" || l == "transfer-encoding" || l == "connection" || strings.HasPrefix(l, "x-tenon") || l == "idempotency-key" || l == "cookie" || strings.HasPrefix(l, "content-") {
			return fail("This header cannot be used. A common one is X-Api-Key.")
		}
	default:
		return fail("Choose how to sign in.")
	}
	err = s.do(func(q query) error {
		id := Row{"n": c.F("id")}.I("n")
		old, err := one(q, "SELECT * FROM connections WHERE id=? AND workspace_id=?", id, c.WSID())
		if err != nil {
			return err
		}
		if id > 0 && old == nil {
			return platform.ErrNotFound
		}
		same := old != nil && old.S("base") == base
		r := Row{"name": name, "base": base, "kind": kind, "header": header, "secret": "", "sign": ""}
		if secret != "" {
			r["secret"] = s.a.Seal(secret)
		} else if same && old.S("kind") == kind && old.S("header") == header {
			r["secret"] = old.S("secret")
		}
		if key != "" {
			r["sign"] = s.a.Seal(key)
		} else if same && c.F("nosign") == "" {
			r["sign"] = old.S("sign")
		}
		if kind != "none" && r["secret"] == "" {
			return fail("Enter the secret. A changed address or another way of signing in needs it again.")
		}
		n, err := count(q, "SELECT COUNT(*) FROM connections WHERE workspace_id=? AND name=? AND id<>?", c.WSID(), name, id)
		if err != nil {
			return err
		}
		if n > 0 {
			return fail("There is already a connection with this name.")
		}
		if old != nil {
			_, err = q.Exec("UPDATE connections SET name=?,base=?,kind=?,header=?,secret=?,sign=? WHERE id=?", name, base, kind, header, r["secret"], r["sign"], id)
			return err
		}
		r["workspace_id"], r["created_by"], r["created_at"] = c.WSID(), c.UID(), platform.Now()
		_, err = insert(q, "connections", r)
		return err
	})
	if err != nil {
		return err
	}
	c.Audit("connection.save", name)
	return c.Go("/app/connections", "Saved.")
}

func (s *service) deleteConnection(c *ctx) error {
	n, err := s.a.DB.Changed("DELETE FROM connections WHERE id=? AND workspace_id=?", c.ID("id"), c.WSID())
	if err != nil {
		return err
	}
	if n == 0 {
		return platform.ErrNotFound
	}
	c.Audit("connection.delete", fmt.Sprint(c.ID("id")))
	return c.Go("/app/connections", "The connection and its secrets are deleted.")
}

func (s *service) costs(c *ctx) error {
	h, err := s.house(s.a.DB, c.WSID())
	if err != nil {
		return err
	}
	by, err := s.a.DB.All("SELECT a.name,a.id,COUNT(*) AS n,SUM(q.tokens) AS tokens,SUM(q.cost) AS cost FROM questions q LEFT JOIN agents a ON a.id=q.agent_id WHERE q.workspace_id=? AND q.month=? GROUP BY q.agent_id ORDER BY cost DESC", c.WSID(), month())
	if err != nil {
		return err
	}
	ms, err := s.a.DB.All("SELECT month,COUNT(*) AS n,SUM(cost) AS cost FROM questions WHERE workspace_id=? GROUP BY month ORDER BY month DESC LIMIT 12", c.WSID())
	if err != nil {
		return err
	}
	spent := s.a.DB.Int("SELECT COALESCE(SUM(cost),0) FROM questions WHERE workspace_id=? AND month=?", c.WSID(), month())
	held := s.a.DB.Int("SELECT COALESCE(SUM(reserved),0) FROM questions WHERE workspace_id=? AND month=?", c.WSID(), month())
	usd := func(k string) string { return fmt.Sprintf("%g", float64(h.I(k))/1e6) }
	return s.render(c, "costs", Row{"Title": "Costs", "H": h, "By": by, "Months": ms, "Spent": spent, "Held": held, "Cap": h.I("month_cap"), "Price": usd("price"), "MonthCap": usd("month_cap"), "RunCap": usd("run_cap"), "Manage": c.Can("manager"), "Model": s.hasModel(c.WSID())})
}

func (s *service) saveCosts(c *ctx) error {
	vals := []any{c.WSID()}
	for _, k := range []string{"price", "month_cap", "run_cap"} {
		n, err := dollars(c.F(k))
		if err != nil {
			return err
		}
		vals = append(vals, n)
	}
	d := Row{"n": c.F("keep_days")}.I("n")
	if d < 0 || d > 3650 {
		return fail("Contents can be kept for up to 3,650 days. 0 keeps them until you delete the agent.")
	}
	if _, err := s.a.DB.Run("INSERT INTO house(workspace_id,price,month_cap,run_cap,keep_days) VALUES(?,?,?,?,?) ON CONFLICT(workspace_id) DO UPDATE SET price=excluded.price,month_cap=excluded.month_cap,run_cap=excluded.run_cap,keep_days=excluded.keep_days", append(vals, d)...); err != nil {
		return err
	}
	c.Audit("costs.save", fmt.Sprintf("month %s, run %s", c.F("month_cap"), c.F("run_cap")))
	return c.Go("/app/costs", "Saved. The limits count from the next question on.")
}

// desk is the first page of the panel.
func (s *service) desk(c *ctx) (string, Row, error) {
	as, err := s.a.DB.All("SELECT id,name,purpose,state,version,review FROM agents WHERE workspace_id=? ORDER BY state='on' DESC,updated_at DESC LIMIT 6", c.WSID())
	if err != nil {
		return "", nil, err
	}
	asks, err := s.openAsks(c, 0)
	if err != nil {
		return "", nil, err
	}
	see, args := seesRuns(c)
	q := "SELECT r.id,r.state,r.origin,r.created_at,r.err,a.name AS agent FROM runs r JOIN agents a ON a.id=r.agent_id WHERE r.workspace_id=? AND r.batch_id IS NULL AND " + see
	args = append([]any{c.WSID()}, args...)
	rs, err := s.a.DB.All(q+" ORDER BY r.created_at DESC,r.id DESC LIMIT 7", args...)
	if err != nil {
		return "", nil, err
	}
	stuck, err := s.a.DB.All(q+" AND r.state IN ('failed','unsure') ORDER BY r.created_at DESC,r.id DESC LIMIT 4", args...)
	if err != nil {
		return "", nil, err
	}
	ls, err := s.a.DB.All("SELECT r.id,r.name,r.state,a.name AS agent,(SELECT COUNT(*) FROM runs x WHERE x.batch_id=r.id) AS total,(SELECT COUNT(*) FROM runs x WHERE x.batch_id=r.id AND x.state='done') AS done,(SELECT COUNT(*) FROM runs x WHERE x.batch_id=r.id AND x.state='failed') AS failed FROM batches r JOIN agents a ON a.id=r.agent_id WHERE r.workspace_id=? AND "+see+" ORDER BY r.id DESC LIMIT 3", args...)
	if err != nil {
		return "", nil, err
	}
	h, err := s.house(s.a.DB, c.WSID())
	if err != nil {
		return "", nil, err
	}
	n := len(asks)
	if n > 2 {
		asks = asks[:2]
	}
	return "desk", Row{"Usd": money, "Title": "Overview", "Agents": as, "Asks": asks, "AskN": n, "Runs": rs, "Stuck": stuck, "Lists": ls, "Model": s.hasModel(c.WSID()), "Spent": s.a.DB.Int("SELECT COALESCE(SUM(cost),0) FROM questions WHERE workspace_id=? AND month=?", c.WSID(), month()), "Cap": h.I("month_cap"), "Write": c.Can("editor")}, nil
}
