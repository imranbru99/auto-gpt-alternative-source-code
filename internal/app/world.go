package app

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/imranbru99/auto-gpt-alternative-source-code/internal/agent"
	"github.com/imranbru99/auto-gpt-alternative-source-code/internal/flow"
	"github.com/imranbru99/auto-gpt-alternative-source-code/internal/platform"
)

// errLost means that another worker holds the run now. Whatever this worker still has is thrown away.
var errLost = errors.New("the run belongs to another worker")

// pack stores values small. Tables of a run repeat a lot.
func pack(v any) []byte {
	b, _ := json.Marshal(v)
	if len(b) < 2000 {
		return append([]byte{'j'}, b...)
	}
	var z bytes.Buffer
	z.WriteByte('z')
	w, _ := gzip.NewWriterLevel(&z, gzip.BestSpeed)
	_, _ = w.Write(b)
	_ = w.Close()
	return z.Bytes()
}

func unpack(s string, v any) error {
	if s == "" {
		return nil
	}
	if s[0] == 'j' {
		return json.Unmarshal([]byte(s[1:]), v)
	}
	r, err := gzip.NewReader(strings.NewReader(s[1:]))
	if err != nil {
		return err
	}
	return json.NewDecoder(r).Decode(v)
}

// world connects one run to the database, the model, the web and the people of its workspace.
type world struct {
	s      *service
	run    Row
	ws     int64
	inputs map[string]flow.Value
	g      *flow.Graph
	free   map[string]bool
	stubs  map[string]string // written answers instead of the outside, for the demo workspace
}

func (w *world) Today() time.Time {
	t, err := flow.ParseDate(w.run.S("day"))
	if err != nil {
		return time.Now().UTC()
	}
	return t
}

func (w *world) Input(node string) (flow.Value, bool) { v, ok := w.inputs[node]; return v, ok }

func (w *world) Load(b *flow.Blob) ([]byte, error) {
	r, err := w.s.a.DB.One("SELECT data FROM files WHERE id=? AND workspace_id=? AND (run_id=? OR batch_id=?)", b.ID, w.ws, w.run.I("id"), w.run["batch_id"])
	if err != nil {
		return nil, err
	}
	if r == nil {
		return nil, flow.Problem("The file is no longer there.")
	}
	return []byte(r.S("data")), nil
}

func (w *world) Store(name, mime string, data []byte) (*flow.Blob, error) {
	id, err := w.s.a.DB.Insert("files", Row{"workspace_id": w.ws, "run_id": w.run.I("id"), "node": "made", "name": name, "mime": mime, "size": len(data), "data": data, "created_by": w.run.I("created_by"), "created_at": platform.Now()})
	return &flow.Blob{ID: id, Name: name, Size: int64(len(data))}, err
}

func wording(s *service, ws int64, title string) (string, error) {
	r, err := s.a.DB.One("SELECT text FROM wordings WHERE workspace_id=? AND title=? COLLATE NOCASE ORDER BY id LIMIT 1", ws, title)
	if err == nil && r == nil {
		err = flow.Problem("There is no standard text with the title “" + title + "”.")
	}
	return r.S("text"), err
}

func (w *world) Wording(title string) (string, error) { return wording(w.s, w.ws, title) }

func (s *service) holidays(ws int64) map[string]bool {
	m := map[string]bool{}
	rs, _ := s.a.DB.All("SELECT day FROM holidays WHERE workspace_id=?", ws)
	for _, r := range rs {
		m[r.S("day")] = true
	}
	return m
}

func (w *world) Free(t time.Time) bool { return w.free[t.Format("2006-01-02")] }

func (w *world) Stub(node string, iter int) (string, bool) { return stub(w.stubs, node, iter) }

func (w *world) Stopped() bool {
	return w.s.a.DB.Int("SELECT stop FROM runs WHERE id=?", w.run.I("id")) != 0
}

// mine proves inside of a transaction that this worker still holds the run.
func (w *world) mine(q query) error {
	n, err := count(q, "SELECT COUNT(*) FROM runs WHERE id=? AND lease=? AND state='running'", w.run.I("id"), w.run.S("lease"))
	if err == nil && n == 0 {
		err = errLost
	}
	return err
}

func (w *world) Save(steps []*flow.Step) error {
	defer w.s.tell(w.run)
	return w.s.do(func(q query) error {
		if err := w.mine(q); err != nil {
			return err
		}
		return saveSteps(q, w.ws, w.run.I("id"), steps)
	})
}

func saveSteps(q query, ws, run int64, steps []*flow.Step) error {
	now := platform.Now()
	for _, s := range steps {
		if _, err := q.Exec("INSERT OR REPLACE INTO steps(run_id,workspace_id,node,iter,state,out,err,note,retire,ms,at) VALUES(?,?,?,?,?,?,?,?,?,?,?)", run, ws, s.Node, s.Iter, s.State, pack(s.Out), s.Err, s.Note, s.Retire, s.Took.Milliseconds(), now); err != nil {
			return err
		}
	}
	return nil
}

func loadSteps(rs []Row) ([]*flow.Step, error) {
	out := []*flow.Step{}
	for _, r := range rs {
		s := &flow.Step{Node: r.S("node"), Iter: int(r.I("iter")), State: r.S("state"), Err: r.S("err"), Note: r.S("note"), Retire: r.B("retire"), Took: time.Duration(r.I("ms")) * time.Millisecond}
		if err := unpack(r.S("out"), &s.Out); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, nil
}

func (w *world) Picked(at flow.Where, p flow.Pick) error {
	return w.s.do(func(q query) error {
		if err := w.mine(q); err != nil {
			return err
		}
		_, err := q.Exec("INSERT OR REPLACE INTO picks(run_id,workspace_id,node,iter,k,doc) VALUES(?,?,?,?,?,?)", w.run.I("id"), w.ws, at.Node, at.Iter, at.K, toJSON(p))
		return err
	})
}

func (w *world) Recall(at flow.Where) (*flow.Pick, error) {
	r, err := w.s.a.DB.One("SELECT doc FROM picks WHERE run_id=? AND node=? AND iter=? AND k=?", w.run.I("id"), at.Node, at.Iter, at.K)
	if err != nil || r == nil {
		return nil, err
	}
	p := fromJSON[flow.Pick](r.S("doc"))
	return &p, nil
}

func price(tokens, per int64) int64 { return (tokens*per + 999) / 1000 }

func month() string { return time.Now().UTC().Format("2006-01") }

// Think asks the model. The question is written down before it leaves and its answer before anything uses it.
// Money is set aside first, in one transaction, so that many questions at once cannot pass a ceiling together.
func (w *world) Think(ctx context.Context, at flow.Where, qu flow.Question) (string, error) {
	m := w.s.model(w.ws)
	if !m.Ready() {
		return "", flow.Problem("No language model is connected. A manager can add one under Settings. After that, this run can go on from here.")
	}
	h := sha256.Sum256([]byte(qu.System + "\x00" + qu.User + "\x00" + fmt.Sprint(qu.Tokens)))
	print := hex.EncodeToString(h[:16])
	run, answer, id, unit, lost := w.run.I("id"), "", int64(0), int64(0), false
	err := w.s.do(func(q query) error {
		if err := w.mine(q); err != nil {
			return err
		}
		old, err := one(q, "SELECT * FROM questions WHERE run_id=? AND node=? AND iter=? AND k=? AND state IN ('out','back','unsure') ORDER BY id DESC LIMIT 1", run, at.Node, at.Iter, at.K)
		if err != nil {
			return err
		}
		if old != nil {
			if old.S("state") != "back" { // it left in an earlier life, and nobody knows whether it was answered and paid
				lost = true
				_, err := q.Exec("UPDATE questions SET state='unsure' WHERE id=?", old.I("id"))
				return err
			}
			if old.S("print") == print {
				answer = old.S("answer")
				return nil
			}
			if _, err := q.Exec("UPDATE questions SET state='old' WHERE id=?", old.I("id")); err != nil {
				return err
			}
		}
		h, err := w.s.house(q, w.ws)
		if err != nil {
			return err
		}
		unit = h.I("price")
		most := price(flow.Tokens(qu.System+qu.User)+int64(qu.Tokens), unit)
		over := func(name, sql string, cap int64, args ...any) error {
			spent, err := count(q, "SELECT COALESCE(SUM(cost+reserved),0) FROM questions WHERE "+sql, args...)
			if err != nil {
				return err
			}
			if spent+most > cap {
				return flow.Problem(fmt.Sprintf("The next question to the model may cost up to %s, but only %s of the %s %s are left.", money(most), money(max(0, cap-spent)), money(cap), name))
			}
			return nil
		}
		if err := over("for this run", "run_id=?", w.run.I("ceiling"), run); err != nil {
			return err
		}
		if qu.Limit > 0 {
			if err := over("for this block", "run_id=? AND node=? AND iter=?", qu.Limit, run, at.Node, at.Iter); err != nil {
				return err
			}
		}
		if b := w.run.I("batch_id"); b > 0 {
			c, err := count(q, "SELECT ceiling FROM batches WHERE id=?", b)
			if err != nil {
				return err
			}
			if err := over("for this list", "batch_id=?", c, b); err != nil {
				return err
			}
		}
		if err := over("for this month", "workspace_id=? AND month=?", h.I("month_cap"), w.ws, month()); err != nil {
			return err
		}
		id, err = insert(q, "questions", Row{"workspace_id": w.ws, "agent_id": w.run.I("agent_id"), "run_id": run, "batch_id": w.run["batch_id"], "node": at.Node, "iter": at.Iter, "k": at.K, "state": "out", "print": print, "reserved": most, "month": month(), "created_at": platform.Now()})
		return err
	})
	if lost && err == nil {
		err = flow.ErrUnsure
	}
	if err != nil || id == 0 {
		return answer, err
	}
	m.MaxTokens = int64(qu.Tokens)
	// the request is not tied to the stop button: once it is out it is paid, so its answer is waited for and kept
	msg, tokens, err := m.Chat(ctx, []agent.Message{{Role: "system", Content: qu.System}, {Role: "user", Content: qu.User}}, nil)
	for try := 1; try <= 2 && refusedForNow(err); try++ {
		select {
		case <-ctx.Done():
		case <-time.After(time.Duration(try*try) * time.Second):
			msg, tokens, err = m.Chat(ctx, []agent.Message{{Role: "system", Content: qu.System}, {Role: "user", Content: qu.User}}, nil)
		}
	}
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err() // the server goes down; the question stays marked as out
		}
		if perhaps(err) {
			if _, e := w.s.a.DB.Run("UPDATE questions SET state='unsure' WHERE id=?", id); e != nil {
				return "", e
			}
			return "", flow.ErrUnsure
		}
		if _, e := w.s.a.DB.Run("UPDATE questions SET state='none',reserved=0 WHERE id=?", id); e != nil {
			return "", e
		}
		return "", flow.Problem("No answer from the language model: " + err.Error() + ".")
	}
	if tokens <= 0 {
		tokens = flow.Tokens(qu.System+qu.User) + flow.Tokens(msg.Content)
	}
	if _, err := w.s.a.DB.Run("UPDATE questions SET state='back',reserved=0,cost=?,tokens=?,answer=? WHERE id=?", price(tokens, unit), tokens, msg.Content, id); err != nil {
		return "", err
	}
	return msg.Content, nil
}

// refusedForNow is true when the service said that it did not take the question.
func refusedForNow(err error) bool {
	var f *agent.Failure
	return errors.As(err, &f) && (f.Status == 429 || f.Status == 503)
}

// perhaps is true when a request may have arrived although no answer came.
func perhaps(err error) bool {
	var f *agent.Failure
	if errors.As(err, &f) && f.Status != 0 {
		return false
	}
	if errors.As(err, &f) && f.Unwrap() == nil { // a success that could not be read was certainly paid
		return true
	}
	var op *net.OpError
	return !(errors.As(err, &op) && op.Op == "dial")
}

var errOther = errors.New("another site")

// Page reads a public page. Every hop is checked again, for the address by the client and for the site here.
func (w *world) Page(ctx context.Context, _ flow.Where, address string, hosts []string) (string, error) {
	return readPage(ctx, address, hosts, w.s.a.Cfg.AllowPrivateNet)
}

func readPage(ctx context.Context, address string, hosts []string, private bool) (string, error) {
	allowed := func(u *url.URL) bool {
		if len(hosts) == 0 {
			return true
		}
		h := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
		for _, x := range hosts {
			if h == x || strings.HasSuffix(h, "."+x) {
				return true
			}
		}
		return false
	}
	u, err := url.Parse(address)
	if err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Host == "" || u.User != nil || len(address) > 2000 {
		return "", flow.Problem("“" + platform.Trunc(80, address) + "” is not a web address. It begins with https:// and has no user name in it.")
	}
	if !allowed(u) {
		return "", flow.Problem("“" + platform.Trunc(80, u.Hostname()) + "” is not one of the sites that this block may open.")
	}
	rq, err := http.NewRequestWithContext(ctx, "GET", u.String(), nil)
	if err != nil {
		return "", flow.Problem("This web address cannot be opened.")
	}
	rq.Header.Set("User-Agent", "Mozilla/5.0 (compatible; TenonReader/1.0)")
	cl := agent.Client(private, 25*time.Second)
	cl.CheckRedirect = func(r *http.Request, via []*http.Request) error {
		if len(via) > 5 || r.URL.User != nil || r.URL.Scheme != "http" && r.URL.Scheme != "https" || !allowed(r.URL) {
			return errOther
		}
		return nil
	}
	rs, err := cl.Do(rq)
	if err != nil {
		var ne net.Error
		switch {
		case errors.Is(err, errOther):
			return "", flow.Problem("The page leads to another address that this block may not open.")
		case strings.Contains(err.Error(), "private and local addresses"):
			return "", flow.Problem("This address is private. Only public pages can be read.")
		case errors.As(err, &ne) && ne.Timeout():
			return "", flow.Problem("The site did not answer in time.")
		}
		return "", flow.Problem("The site could not be reached.")
	}
	defer rs.Body.Close()
	if rs.StatusCode >= 300 {
		return "", flow.Problem(fmt.Sprintf("The site answered with status %d.", rs.StatusCode))
	}
	ct := strings.ToLower(rs.Header.Get("Content-Type"))
	if ct != "" && !strings.HasPrefix(ct, "text/") && !strings.Contains(ct, "json") && !strings.Contains(ct, "xml") {
		return "", flow.Problem("The address leads to a file and not to a page with text.")
	}
	b, err := io.ReadAll(io.LimitReader(rs.Body, 3<<20))
	if err != nil {
		return "", flow.Problem("The page broke off while it was read.")
	}
	t, _, err := flow.Decode(b, map[bool]string{true: "windows-1252", false: "auto"}[strings.Contains(ct, "iso-8859-1")])
	if err != nil {
		return "", err
	}
	if strings.Contains(ct, "html") || ct == "" && strings.HasPrefix(strings.TrimSpace(t), "<") {
		t = agent.Text(t)
	}
	return strings.TrimSpace(t), nil
}

// Send passes a parcel to a connection, once. The signature covers the time, the method, the path and the content.
func (w *world) Send(ctx context.Context, at flow.Where, p flow.Parcel) (int, string, error) {
	run, once, id, lost := w.run.I("id"), "", int64(0), false
	var k, back Row
	err := w.s.do(func(q query) error {
		if err := w.mine(q); err != nil {
			return err
		}
		old, err := one(q, "SELECT * FROM sendings WHERE run_id=? AND node=? AND iter=? AND state IN ('out','back','unsure','again') ORDER BY id DESC LIMIT 1", run, at.Node, at.Iter)
		if err != nil {
			return err
		}
		switch old.S("state") {
		case "back":
			back = old
			return nil
		case "out", "unsure":
			lost = true
			_, err := q.Exec("UPDATE sendings SET state='unsure' WHERE id=?", old.I("id"))
			return err
		case "again":
			once = old.S("once")
			if _, err := q.Exec("UPDATE sendings SET state='old' WHERE id=?", old.I("id")); err != nil {
				return err
			}
		default:
			once = "tenon-" + platform.Token(12)
		}
		if k, err = one(q, "SELECT * FROM connections WHERE workspace_id=? AND name=?", w.ws, p.Connection); err != nil {
			return err
		}
		if k == nil {
			return flow.Problem("There is no connection with the name “" + p.Connection + "”.")
		}
		id, err = insert(q, "sendings", Row{"workspace_id": w.ws, "run_id": run, "node": at.Node, "iter": at.Iter, "state": "out", "once": once, "target": p.Method + " " + k.S("base") + p.Path, "created_at": platform.Now()})
		return err
	})
	if lost && err == nil {
		err = flow.ErrUnsure
	}
	if err != nil {
		return 0, "", err
	}
	if back != nil {
		return int(back.I("status")), back.S("answer"), nil
	}
	end := func(state string, status int, answer string) error {
		_, err := w.s.a.DB.Run("UPDATE sendings SET state=?,status=?,answer=? WHERE id=?", state, status, answer, id)
		return err
	}
	rq, err := http.NewRequestWithContext(ctx, p.Method, k.S("base")+p.Path, bytes.NewReader(p.Body))
	if err != nil {
		return 0, "", errors.Join(end("none", 0, ""), flow.Problem("The address of the connection cannot be used."))
	}
	ts := fmt.Sprint(time.Now().Unix())
	rq.Header.Set("Content-Type", p.Type)
	rq.Header.Set("User-Agent", "Tenon/1.0")
	rq.Header.Set("Idempotency-Key", once)
	secret := w.s.a.Open(k.S("secret"))
	switch k.S("kind") {
	case "bearer":
		rq.Header.Set("Authorization", "Bearer "+secret)
	case "header":
		rq.Header.Set(k.S("header"), secret)
	case "basic":
		u, pw, _ := strings.Cut(secret, ":")
		rq.SetBasicAuth(u, pw)
	}
	if key := w.s.a.Open(k.S("sign")); key != "" {
		rq.Header.Set("X-Tenon-Time", ts)
		rq.Header.Set("X-Tenon-Signature", "sha256="+sign(key, ts+"."+p.Method+" "+p.Path+"."+string(p.Body)))
	}
	cl := agent.Client(w.s.a.Cfg.AllowPrivateNet, 40*time.Second)
	cl.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	rs, err := cl.Do(rq)
	if err != nil {
		if ctx.Err() != nil {
			return 0, "", ctx.Err()
		}
		if perhaps(err) {
			slog.Warn("a sent request got no answer", "run", run)
			return 0, "", errors.Join(end("unsure", 0, ""), flow.ErrUnsure)
		}
		return 0, "", errors.Join(end("none", 0, ""), flow.Problem("“"+p.Connection+"” could not be reached. Nothing was sent."))
	}
	defer rs.Body.Close()
	b, err := io.ReadAll(io.LimitReader(rs.Body, 1<<20))
	text := strings.ToValidUTF8(string(b), "�")
	switch {
	case err != nil && rs.StatusCode < 300, rs.StatusCode >= 500, rs.StatusCode == 408, rs.StatusCode >= 300 && rs.StatusCode < 400:
		return 0, "", errors.Join(end("unsure", rs.StatusCode, ""), flow.ErrUnsure)
	case rs.StatusCode >= 400:
		return 0, "", errors.Join(end("none", rs.StatusCode, ""), flow.Problem(fmt.Sprintf("“%s” refused the request with status %d.", p.Connection, rs.StatusCode)))
	}
	return rs.StatusCode, text, end("back", rs.StatusCode, text)
}

func sign(key, s string) string {
	m := hmac.New(sha256.New, []byte(key))
	m.Write([]byte(s))
	return hex.EncodeToString(m.Sum(nil))
}

// Person looks for an answer, and puts the question on the desk of the people who may answer when there is none.
func (w *world) Person(_ context.Context, at flow.Where, d flow.Demand) (flow.Value, string, error) {
	run := w.run.I("id")
	var v flow.Value
	by, first := "", false
	err := w.s.do(func(q query) error {
		if err := w.mine(q); err != nil {
			return err
		}
		r, err := one(q, "SELECT k.*,u.name AS who_name FROM asks k LEFT JOIN users u ON u.id=k.answered_by WHERE k.run_id=? AND k.node=? AND k.iter=? AND k.state IN ('open','answered','late') ORDER BY k.id DESC LIMIT 1", run, at.Node, at.Iter)
		if err != nil {
			return err
		}
		switch r.S("state") {
		case "answered":
			v, by = fromJSON[flow.Value](r.S("answer")), r.S("who_name")
			return nil
		case "late":
			return flow.Problem("Nobody answered in time.")
		case "open":
			return flow.ErrWait
		}
		n, err := count(q, "SELECT COUNT(*) FROM asks WHERE run_id=? AND state='open'", run)
		if err != nil {
			return err
		}
		first = n == 0
		about := d.About
		d.About = flow.Value{}
		if _, err = insert(q, "asks", Row{"workspace_id": w.ws, "run_id": run, "node": at.Node, "iter": at.Iter, "doc": toJSON(d), "about": pack(about), "who": d.Who, "starter": w.run.I("created_by"), "due": time.Now().AddDate(0, 0, d.Days).Unix(), "created_at": platform.Now()}); err != nil {
			return err
		}
		return nil
	})
	if err != nil || v.Kind != "" {
		return v, by, err
	}
	if first {
		title := "A run waits for you: " + platform.Trunc(80, d.Text)
		switch d.Who {
		case "starter":
			w.s.a.Notify(w.run.I("created_by"), title, "/app/asks")
		default:
			w.s.a.NotifyWorkspace(w.ws, d.Who, title, "/app/asks")
		}
	}
	return v, "", flow.ErrWait
}
