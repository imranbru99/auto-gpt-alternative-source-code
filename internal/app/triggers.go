package app

import (
	"bytes"
	"crypto/hmac"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/imranbru99/auto-gpt-alternative-source-code/internal/flow"
	"github.com/imranbru99/auto-gpt-alternative-source-code/internal/platform"
)

func (s *service) triggerRoutes() {
	a := s.a
	a.Member("GET /app/agents/{id}/triggers", "editor", s.triggers)
	a.Member("POST /app/agents/{id}/clocks", "manager", s.addClock)
	a.Member("POST /app/agents/{id}/clocks/{clock}", "manager", s.clockDo)
	a.Member("POST /app/agents/{id}/doors/{kind}", "manager", s.doorDo)
	a.Public("GET /f/{token}", s.publicForm)
	a.Public("POST /f/{token}", s.publicForm)
	a.Public("POST /hooks/{token}", s.hook)
}

func (s *service) triggers(c *ctx) error {
	a, err := s.agent(c)
	if err != nil {
		return err
	}
	g, err := flow.Parse(a.S("doc"))
	if err != nil {
		return err
	}
	if r, _ := s.release(s.a.DB, a.I("id"), a.I("version")); r != nil {
		if g, err = flow.Parse(r.S("doc")); err != nil {
			return err
		}
	}
	cs, err := s.a.DB.All("SELECT k.*,u.name AS who FROM clocks k LEFT JOIN users u ON u.id=k.created_by WHERE k.agent_id=? ORDER BY k.id", a.I("id"))
	if err != nil {
		return err
	}
	for _, k := range cs {
		k["Next"] = time.Unix(k.I("next_at"), 0).In(zone(k.S("zone"))).Format("Mon 2 Jan 2006, 15:04")
		k["Says"] = clockWords(k)
	}
	doors, err := s.a.DB.All("SELECT * FROM doors WHERE agent_id=?", a.I("id"))
	if err != nil {
		return err
	}
	d := Row{"Title": a.S("name"), "A": a, "Tab": "triggers", "Clocks": cs, "Fields": g.Of("field"), "Manage": c.Can("manager"), "Base": s.a.Cfg.BaseURL, "Zone": c.User.S("timezone"), "Ready": a.I("version") > 0 && a.S("state") == "on"}
	sample := map[string]any{}
	for _, n := range g.Of("field") {
		var v any = "…"
		switch n.Get("kind") {
		case "number":
			v = 12.5
		case "date":
			v = "2026-03-31"
		case "yesno":
			v = true
		case "choice":
			v = n.Choices()[0]
		case "file":
			d["HasFile"] = true
			v = map[string]string{"name": "table.csv", "text": "Name,Amount\nMia,12.50\n"}
		}
		sample[n.Get("label")] = v
	}
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	_ = e.Encode(sample)
	d["Sample"] = strings.ReplaceAll(strings.TrimSpace(b.String()), "'", `\u0027`)
	for _, x := range doors {
		d[map[string]string{"form": "Form", "hook": "Hook"}[x.S("kind")]] = x
		if x.S("kind") == "hook" && c.Can("manager") {
			d["Secret"] = s.a.Open(x.S("secret"))
		}
	}
	return s.render(c, "triggers", d)
}

var weekdays = []string{"Sunday", "Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday"}

func clockWords(k Row) string {
	at := k.S("at") + " (" + k.S("zone") + ")"
	switch k.S("every") {
	case "work":
		return "Monday to Friday at " + at
	case "week":
		return "Every " + weekdays[k.I("on_day")%7] + " at " + at
	case "month":
		return fmt.Sprintf("On day %d of every month at %s", k.I("on_day"), at)
	}
	return "Every day at " + at
}

// nextTime finds the next moment after from. On days without that hour, when clocks go forward, the hour after it counts.
func nextTime(every, at string, on int, zoneName string, from time.Time) time.Time {
	l := zone(zoneName)
	var h, m int
	_, _ = fmt.Sscanf(at, "%d:%d", &h, &m)
	f := from.In(l)
	for i := range 800 {
		d := time.Date(f.Year(), f.Month(), f.Day()+i, 12, 0, 0, 0, l)
		switch every {
		case "work":
			if d.Weekday() == time.Saturday || d.Weekday() == time.Sunday {
				continue
			}
		case "week":
			if int(d.Weekday()) != on {
				continue
			}
		case "month": // a month without the 31st ends earlier
			last := time.Date(d.Year(), d.Month()+1, 0, 12, 0, 0, 0, l).Day()
			if d.Day() != min(on, last) {
				continue
			}
		}
		if t := time.Date(d.Year(), d.Month(), d.Day(), h, m, 0, 0, l); t.After(from) {
			return t
		}
	}
	return from.AddDate(1, 0, 0)
}

func (s *service) addClock(c *ctx) error {
	a, err := s.agent(c)
	if err != nil {
		return err
	}
	r, err := s.release(s.a.DB, a.I("id"), a.I("version"))
	if err != nil {
		return err
	}
	if r == nil {
		return fail("Release a version first. A schedule starts released versions only.")
	}
	g, err := flow.Parse(r.S("doc"))
	if err != nil {
		return err
	}
	for _, n := range g.Of("field") {
		if n.Get("kind") == "file" && n.Get("optional") != "yes" {
			return fail("“%s” asks for a file. An agent that starts by itself has nobody who could choose one.", n.Get("label"))
		}
	}
	in, err := fromForm(c)(g)
	if err != nil {
		return err
	}
	every, at := c.F("every"), c.F("at")
	if _, err := time.Parse("15:04", at); err != nil {
		return fail("Write the time as 08:30.")
	}
	on, _ := strconv.Atoi(c.F("day"))
	switch every {
	case "day", "work":
		on = 0
	case "week":
		if on, err = strconv.Atoi(c.F("weekday")); err != nil || on < 0 || on > 6 {
			return fail("Choose a day of the week.")
		}
	case "month":
		if on < 1 || on > 31 {
			return fail("Choose a day of the month from 1 to 31.")
		}
	default:
		return fail("Choose how often it starts.")
	}
	z := c.User.S("timezone")
	if s.a.DB.Int("SELECT COUNT(*) FROM clocks WHERE agent_id=?", a.I("id")) >= 10 {
		return fail("An agent can have up to ten schedules.")
	}
	if _, err := s.a.DB.Insert("clocks", Row{"workspace_id": c.WSID(), "agent_id": a.I("id"), "every": every, "at": at, "on_day": on, "zone": z, "inputs": toJSON(in), "next_at": nextTime(every, at, on, z, time.Now()).Unix(), "created_by": c.UID(), "created_at": platform.Now()}); err != nil {
		return err
	}
	c.Audit("schedule.add", a.S("name"))
	return c.Go(fmt.Sprintf("/app/agents/%d/triggers", a.I("id")), "The schedule is set.")
}

func (s *service) clockDo(c *ctx) error {
	a, err := s.agent(c)
	if err != nil {
		return err
	}
	k, err := s.a.DB.One("SELECT * FROM clocks WHERE id=? AND agent_id=?", c.ID("clock"), a.I("id"))
	if err != nil {
		return err
	}
	if k == nil {
		return platform.ErrNotFound
	}
	say := "The schedule is deleted."
	switch c.F("do") {
	case "delete":
		_, err = s.a.DB.Run("DELETE FROM clocks WHERE id=?", k.I("id"))
	case "toggle":
		say = "Saved."
		_, err = s.a.DB.Run("UPDATE clocks SET active=1-active,next_at=? WHERE id=?", nextTime(k.S("every"), k.S("at"), int(k.I("on_day")), k.S("zone"), time.Now()).Unix(), k.I("id"))
	default:
		return platform.ErrNotFound
	}
	if err != nil {
		return err
	}
	c.Audit("schedule."+c.F("do"), a.S("name"))
	return c.Go(fmt.Sprintf("/app/agents/%d/triggers", a.I("id")), say)
}

// clock starts what is due. The next time is moved on first, so a slow start cannot happen twice.
// A server that was off for days starts one run and not one for every day that it missed.
func (s *service) clock(now time.Time) {
	rs, err := s.a.DB.All("SELECT * FROM clocks WHERE active=1 AND next_at<=? ORDER BY next_at LIMIT 100", now.Unix())
	if err != nil {
		slog.Warn("schedules", "err", err)
		return
	}
	for _, k := range rs {
		n, err := s.a.DB.Changed("UPDATE clocks SET next_at=?,last_at=? WHERE id=? AND next_at=? AND active=1", nextTime(k.S("every"), k.S("at"), int(k.I("on_day")), k.S("zone"), now).Unix(), now.Unix(), k.I("id"), k.I("next_at"))
		if err != nil || n == 0 {
			continue
		}
		say := ""
		if err := s.startFor(k, "schedule", fmt.Sprintf("clock:%d|%d", k.I("id"), k.I("next_at")), func(*flow.Graph) (map[string]flow.Value, error) {
			return fromJSON[map[string]flow.Value](k.S("inputs")), nil
		}, nil); err != nil {
			var ue platform.UserError
			if say = "The server had a problem."; asUser(err, &ue) {
				say = ue.Error()
			}
			s.a.Notify(k.I("created_by"), "A schedule could not start: "+platform.Trunc(120, say), fmt.Sprintf("/app/agents/%d/triggers", k.I("agent_id")))
		}
		_, _ = s.a.DB.Run("UPDATE clocks SET last_err=? WHERE id=?", say, k.I("id"))
	}
}

// startFor starts an agent for a schedule or a door, on behalf of the person who set it up. When that person has left
// or may no longer start runs, nothing starts.
func (s *service) startFor(t Row, origin, once string, fill func(*flow.Graph) (map[string]flow.Value, error), out *int64) error {
	ok := s.a.DB.Int("SELECT COUNT(*) FROM members m JOIN users u ON u.id=m.user_id AND u.status='active' JOIN workspaces w ON w.id=m.workspace_id AND w.status='active' WHERE m.workspace_id=? AND m.user_id=? AND m.role IN ('owner','manager')", t.I("workspace_id"), t.I("created_by"))
	if ok == 0 {
		return fail("The person who set this up is no longer a manager here. Set it up again.")
	}
	a, err := s.a.DB.One("SELECT * FROM agents WHERE id=?", t.I("agent_id"))
	if err != nil || a == nil {
		return errors.Join(err, platform.ErrNotFound)
	}
	id, _, err := s.launch(a, t.I("created_by"), origin, false, once, fill)
	if out != nil {
		*out = id
	}
	return err
}

func (s *service) doorDo(c *ctx) error {
	a, err := s.agent(c)
	if err != nil {
		return err
	}
	kind := c.R.PathValue("kind")
	if kind != "form" && kind != "hook" {
		return platform.ErrNotFound
	}
	to := fmt.Sprintf("/app/agents/%d/triggers", a.I("id"))
	switch c.F("do") {
	case "open": // a new address each time, so an old link that went too far stops working
		if a.I("version") == 0 {
			return fail("Release a version first.")
		}
		secret := ""
		if kind == "hook" {
			secret = s.a.Seal(platform.Token(24))
		}
		if _, err := s.a.DB.Run("INSERT INTO doors(workspace_id,agent_id,kind,token,secret,created_by,created_at) VALUES(?,?,?,?,?,?,?) ON CONFLICT(agent_id,kind) DO UPDATE SET token=excluded.token,secret=excluded.secret,active=1,created_by=excluded.created_by,created_at=excluded.created_at", c.WSID(), a.I("id"), kind, platform.Token(16), secret, c.UID(), platform.Now()); err != nil {
			return err
		}
	case "close":
		if _, err := s.a.DB.Run("DELETE FROM doors WHERE agent_id=? AND kind=?", a.I("id"), kind); err != nil {
			return err
		}
	default:
		return platform.ErrNotFound
	}
	c.Audit("door."+c.F("do"), kind+" of "+a.S("name"))
	return c.Go(to, "Saved.")
}

func (s *service) door(c *ctx, kind string) (Row, *flow.Graph, Row, error) {
	d, err := s.a.DB.One("SELECT * FROM doors WHERE token=? AND kind=? AND active=1", c.R.PathValue("token"), kind)
	if err != nil || d == nil {
		return nil, nil, nil, errors.Join(err, platform.ErrNotFound)
	}
	a, err := s.a.DB.One("SELECT * FROM agents WHERE id=? AND state='on' AND review='' AND version>0", d.I("agent_id"))
	if err != nil || a == nil {
		return nil, nil, nil, errors.Join(err, platform.ErrNotFound)
	}
	r, err := s.release(s.a.DB, a.I("id"), a.I("version"))
	if err != nil || r == nil {
		return nil, nil, nil, errors.Join(err, platform.ErrNotFound)
	}
	g, err := flow.Parse(r.S("doc"))
	return d, g, a, err
}

// publicForm lets somebody without an account hand something in. They see the questions and a thank-you, never a result.
func (s *service) publicForm(c *ctx) error {
	d, g, a, err := s.door(c, "form")
	if err != nil {
		return err
	}
	page := Row{"Title": a.S("name"), "A": a, "Fields": g.Of("field"), "Once": platform.Token(8), "Token": d.S("token")}
	if c.R.Method == "GET" {
		page["Sent"] = c.F("sent") != ""
		return s.render(c, "form", page)
	}
	to := "/f/" + d.S("token")
	if !s.a.Allow("form:"+c.IP(), 10, time.Minute) || !s.a.Allow("form:"+d.S("token"), 200, time.Hour) {
		return c.Fail(to, "Too many forms in a short time. Please try again later.")
	}
	if err := parse(c); err != nil {
		return c.Fail(to, err.Error())
	}
	if c.F("website") != "" { // a field that people do not see
		return c.Go(to+"?sent=1", "")
	}
	if err := s.startFor(d, "link", fmt.Sprintf("door:%d|%s", d.I("id"), platform.Trunc(60, c.F("once"))), fromForm(c), nil); err != nil {
		var ue platform.UserError
		if asUser(err, &ue) && strings.HasPrefix(ue.Error(), "“") { // about a field; everything else is not the visitor's business
			return c.Fail(to, ue.Error())
		}
		slog.Warn("public form", "agent", a.I("id"), "err", err)
		return c.Fail(to, "This form cannot take anything at the moment. Please try again later.")
	}
	return c.Go(to+"?sent=1", "")
}

// hook takes a signed event. The signature covers the time, so an old message cannot be sent again,
// and the event number keeps a repeated one from starting a second run.
func (s *service) hook(c *ctx) error {
	no := func(code int, why string) error { return c.JSON(code, Row{"error": why}) }
	d, _, _, err := s.door(c, "hook")
	if err != nil {
		if errors.Is(err, platform.ErrNotFound) {
			return no(404, "not found")
		}
		return err
	}
	if !s.a.Allow("hook:"+d.S("token"), 120, time.Minute) {
		return no(429, "too many events")
	}
	body, err := io.ReadAll(c.R.Body)
	if err != nil {
		return no(413, "the event is larger than 6 MB, or it broke off")
	}
	ts, err := strconv.ParseInt(c.R.Header.Get("X-Tenon-Time"), 10, 64)
	if age := time.Now().Unix() - ts; err != nil || age > 300 || age < -300 {
		return no(401, "X-Tenon-Time is missing, or it is more than five minutes away")
	}
	mac := "sha256=" + sign(s.a.Open(d.S("secret")), fmt.Sprint(ts)+"."+string(body))
	if !hmac.Equal([]byte(mac), []byte(c.R.Header.Get("X-Tenon-Signature"))) {
		return no(401, "the signature does not fit")
	}
	event := c.R.Header.Get("X-Tenon-Event")
	if event == "" || len(event) > 100 {
		return no(422, "X-Tenon-Event needs a number or a name for this event, up to 100 characters")
	}
	m, err := object(body)
	if err != nil {
		return no(422, err.Error())
	}
	var id int64
	if err := s.startFor(d, "webhook", fmt.Sprintf("door:%d|%s", d.I("id"), event), fromMap(m), &id); err != nil {
		var ue platform.UserError
		if asUser(err, &ue) {
			return no(422, ue.Error())
		}
		return err
	}
	return c.JSON(202, Row{"run": id})
}

func object(b []byte) (map[string]any, error) {
	m := map[string]any{}
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	if err := d.Decode(&m); err != nil || d.More() || m == nil {
		return nil, fail("Send one JSON object.")
	}
	return m, nil
}
