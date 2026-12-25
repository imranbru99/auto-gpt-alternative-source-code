package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/imranbru99/auto-gpt-alternative-source-code/internal/flow"
	"github.com/imranbru99/auto-gpt-alternative-source-code/internal/platform"
	"github.com/imranbru99/auto-gpt-alternative-source-code/web"
)

type rig struct {
	*testing.T
	a    *platform.App
	s    *service // without workers of its own
	ws   int64
	uid  int64
	stop []context.CancelFunc
}

// setup makes an application with a workspace and as many independent processes with workers as asked for.
func setup(t *testing.T, llm string, private bool, processes int) *rig {
	t.Helper()
	a, err := platform.New(platform.Config{DataDir: t.TempDir(), BaseURL: "http://127.0.0.1:1", Secret: strings.Repeat("k", 40), AllowPrivateNet: private, LLMBase: llm, LLMModel: map[bool]string{true: "test"}[llm != ""]}, Brand, web.FS)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.DB.Exec(schema); err != nil {
		t.Fatal(err)
	}
	for _, r := range modules() {
		if err := a.AddResource(r); err != nil {
			t.Fatal(err)
		}
	}
	r := &rig{T: t, a: a, s: newService(a, context.Background())}
	t.Cleanup(func() {
		for _, f := range r.stop {
			f()
		}
		time.Sleep(100 * time.Millisecond)
		_ = a.DB.Close()
	})
	for range processes {
		r.process(workers)
	}
	if r.uid, err = a.CreateUser("One", "one@example.com", "long enough 1", ""); err != nil {
		t.Fatal(err)
	}
	if r.ws, err = a.CreateWorkspace("W", r.uid); err != nil {
		t.Fatal(err)
	}
	r.must(a.DB.Run("UPDATE workspaces SET plan='workshop' WHERE id=?", r.ws))
	return r
}

func (r *rig) must(_ int64, err error) {
	r.Helper()
	if err != nil {
		r.Fatal(err)
	}
}

func (r *rig) process(n int) context.CancelFunc {
	bg, stop := context.WithCancel(context.Background())
	s := newService(r.a, bg)
	for range n {
		go s.worker()
	}
	r.stop = append(r.stop, stop)
	return stop
}

// agent makes an agent whose draft can be tried.
func (r *rig) agent(build func(*maker)) (Row, *maker) {
	r.Helper()
	x := &starter{build: build}
	m := x.make()
	if f := m.g.Check(); len(f) > 0 {
		r.Fatal(f)
	}
	id, err := r.s.create(r.a.DB, r.ws, r.uid, "T "+platform.Token(4), "", m.g, "")
	r.must(id, err)
	a, _ := r.a.DB.One("SELECT * FROM agents WHERE id=?", id)
	return a, m
}

func (r *rig) try(a Row, in map[string]flow.Value) int64 {
	r.Helper()
	id, _, err := r.s.launch(a, r.uid, "try", true, "", func(*flow.Graph) (map[string]flow.Value, error) { return in, nil })
	r.must(id, err)
	return id
}

func (r *rig) wait(run int64, states ...string) Row {
	r.Helper()
	for end := time.Now().Add(40 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		x, _ := r.a.DB.One("SELECT * FROM runs WHERE id=?", run)
		for _, s := range states {
			if x.S("state") == s {
				return x
			}
		}
	}
	x, _ := r.a.DB.One("SELECT state,err FROM runs WHERE id=?", run)
	r.Fatalf("run %d is %v, not %v", run, x, states)
	return nil
}

func (r *rig) result(run int64, node string) string {
	x, _ := r.a.DB.One("SELECT r.*,f.doc FROM runs r JOIN frozen f ON f.id=r.frozen_id WHERE r.id=?", run)
	_, seen, _, err := r.s.seen(x)
	r.must(0, err)
	v, _ := seen.In(node, "value", -1)
	return v.Plain()
}

// brain is a stand-in for a language model. It counts what it is asked.
type brain struct {
	mu    sync.Mutex
	asked map[string]int
	total int
	say   func(user string, n int) string
	gate  chan struct{}
	in    chan string
}

func (b *brain) ServeHTTP(w http.ResponseWriter, q *http.Request) {
	var m struct{ Messages []struct{ Content string } }
	_ = json.NewDecoder(q.Body).Decode(&m)
	u := m.Messages[len(m.Messages)-1].Content
	b.mu.Lock()
	b.asked[u]++
	b.total++
	n := b.total
	b.mu.Unlock()
	if b.in != nil {
		b.in <- u
	}
	if b.gate != nil {
		<-b.gate
	}
	s := "fine"
	if b.say != nil {
		s = b.say(u, n)
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(Row{"choices": []Row{{"message": Row{"role": "assistant", "content": s}}}, "usage": Row{"prompt_tokens": 60, "completion_tokens": 40, "total_tokens": 100}})
}

func (b *brain) count() int { b.mu.Lock(); defer b.mu.Unlock(); return b.total }

func model(t *testing.T, b *brain) string {
	b.asked = map[string]int{}
	s := httptest.NewServer(b)
	t.Cleanup(s.Close)
	return s.URL
}

func loop(limit string) func(*maker) {
	return func(m *maker) {
		m.add("in", "field", "In", "label", "In", "kind", "file")
		m.add("r", "readtable", "Read")
		m.add("e", "each", "Each", "limit", limit, "wrong", "skip")
		m.add("w", "write", "Write", "task", "Say something", "tokens", "100")
		m.add("c", "collect", "Collect", "columns", "Said")
		m.add("o", "outtable", "Out", "title", "Out")
		m.wire("in.value > r.file", "r.table > e.table", "e.row > w.text", "e.row > c.row", "w.text > c.:Said", "c.table > o.value")
	}
}

func rows(n int) flow.Value {
	b := &strings.Builder{}
	b.WriteString("Nr,Name\n")
	for i := range n {
		fmt.Fprintf(b, "%d,name-%d\n", i, i)
	}
	v, _ := (&upload{"in.csv", []byte(b.String())}).value()
	return v
}

func one1(m *maker) {
	m.add("in", "field", "In", "label", "In", "kind", "text")
	m.add("w", "write", "Write", "task", "Say something", "tokens", "100")
	m.add("o", "outtext", "Out", "title", "Out")
	m.wire("in.value > w.text", "w.text > o.value")
}

func TestStarters(t *testing.T) {
	r := setup(t, "", false, 0)
	r.must(r.a.DB.Insert("wordings", Row{"workspace_id": r.ws, "title": "Closing", "text": "Bye", "created_by": r.uid, "created_at": 1, "updated_at": 1}))
	for _, x := range starters {
		g := x.graph()
		if f := g.Check(); len(f) > 0 {
			t.Errorf("%s: %v", x.Key, f)
			continue
		}
		for _, k := range x.cases() {
			if s := r.s.judge(r.ws, g, k); s != "" {
				t.Errorf("%s, %s:\n%s", x.Key, k.Name, s)
			}
		}
		if _, err := r.s.fromStarter(r.ws, r.uid, x.Key, "", true); err != nil {
			t.Errorf("%s: %v", x.Key, err)
		}
	}
}

func TestSeed(t *testing.T) {
	r := setup(t, "", false, 0)
	if err := r.a.SeedDemo(Seed); err != nil {
		t.Fatal(err)
	}
	rs, _ := r.a.DB.All("SELECT r.state,r.err,a.name FROM runs r JOIN agents a ON a.id=r.agent_id ORDER BY r.id")
	for _, x := range rs {
		t.Log(x)
	}
	if n := r.a.DB.Int("SELECT COUNT(*) FROM runs WHERE state IN ('queued','running')"); n > 0 {
		t.Errorf("%d runs were left in the queue", n)
	}
}

// Three processes with six workers each fight for one list. Every row is worked on once, and every question is asked once.
func TestManyWorkersOneList(t *testing.T) {
	b := &brain{}
	r := setup(t, model(t, b), true, 3)
	a, m := r.agent(one1)
	k := kase{Name: "x", Day: "2026-01-01", In: map[string]given{m.ids["in"]: {Text: "a"}}, Stubs: map[string]string{m.ids["w"]: "b"}, Want: []want{{m.ids["o"], "is", "b"}}}
	r.must(r.s.storeCase(a, r.uid, 0, k))
	r.must(r.s.publishDraft(a, r.uid, ""))
	a, _ = r.a.DB.One("SELECT * FROM agents WHERE id=?", a.I("id"))
	rel, _ := r.s.release(r.a.DB, a.I("id"), 1)
	in, g := []map[string]flow.Value{}, &flow.Grid{Cols: []string{"In"}}
	for i := range 120 {
		x := fmt.Sprintf("row-%d-end", i)
		in, g.Rows = append(in, map[string]flow.Value{m.ids["in"]: flow.T(x)}), append(g.Rows, []string{x})
	}
	id, err := r.s.storeList(a, rel, r.uid, "list", g, in, 1e6, "")
	r.must(id, err)
	for end := time.Now().Add(40 * time.Second); r.a.DB.Int("SELECT COUNT(*) FROM runs WHERE batch_id=? AND state='done'", id) < 120 && time.Now().Before(end); time.Sleep(30 * time.Millisecond) {
	}
	if n := r.a.DB.Int("SELECT COUNT(*) FROM runs WHERE batch_id=? AND state='done' AND tries=1", id); n != 120 {
		t.Errorf("%d of 120 rows were done in one go", n)
	}
	if b.count() != 120 {
		t.Errorf("%d questions for 120 rows", b.count())
	}
	for q, n := range b.asked {
		if n > 1 {
			t.Errorf("asked %d times: %s", n, q)
		}
	}
	time.Sleep(50 * time.Millisecond)
	if x, _ := r.a.DB.One("SELECT state FROM batches WHERE id=?", id); x.S("state") != "done" {
		t.Error("the list is ", x)
	}
}

// Many runs ask at the same time. What was spent and what was set aside never passes the limit of the month.
func TestCeilingAtTheSameTime(t *testing.T) {
	b := &brain{}
	r := setup(t, model(t, b), true, 2)
	r.must(r.a.DB.Insert("house", Row{"workspace_id": r.ws, "price": 2000, "month_cap": 3000, "run_cap": 100000, "keep_days": 0}))
	a, m := r.agent(loop("50"))
	runs := []int64{}
	for range 6 {
		runs = append(runs, r.try(a, map[string]flow.Value{m.ids["in"]: rows(12)}))
	}
	most := int64(0)
	for _, id := range runs {
		for r.a.DB.Int("SELECT COUNT(*) FROM runs WHERE id=? AND state IN ('queued','running')", id) > 0 {
			most = max(most, r.a.DB.Int("SELECT COALESCE(SUM(cost+reserved),0) FROM questions"))
			time.Sleep(2 * time.Millisecond)
		}
	}
	spent := r.a.DB.Int("SELECT SUM(cost) FROM questions")
	if most > 3000 || spent > 3000 || spent != int64(b.count())*200 {
		t.Errorf("spent %d, at most %d, for %d questions", spent, most, b.count())
	}
	if b.count() < 5 {
		t.Errorf("only %d questions were asked", b.count())
	}
}

// The process dies while questions are out. What is done stays done, what was out is not asked again without a word of a person.
func TestRestartWhileAsking(t *testing.T) {
	b := &brain{gate: make(chan struct{}, 100), in: make(chan string, 100)}
	r := setup(t, model(t, b), true, 0)
	kill := r.process(2)
	a, m := r.agent(loop("50"))
	id := r.try(a, map[string]flow.Value{m.ids["in"]: rows(10)})
	for range 4 { // the first four are answered
		<-b.in
		b.gate <- struct{}{}
	}
	for range 4 {
		<-b.in
	}
	kill()
	time.Sleep(200 * time.Millisecond)
	for range 50 {
		b.gate <- struct{}{}
	}
	r.process(2)
	r.wait(id, "unsure")
	if n := r.a.DB.Int("SELECT COUNT(*) FROM steps WHERE run_id=? AND state='unsure'", id); n != 4 {
		t.Errorf("%d rows are unsure", n)
	}
	before := b.count()
	r.must(r.a.DB.Run("UPDATE questions SET state='old',cost=cost+reserved,reserved=0 WHERE run_id=? AND state='unsure'", id))
	r.must(r.a.DB.Run("DELETE FROM steps WHERE run_id=? AND state='unsure'", id))
	r.must(r.a.DB.Run("UPDATE runs SET state='queued' WHERE id=?", id))
	r.wait(id, "done")
	if n := strings.Count(r.result(id, m.ids["o"]), "fine"); n != 10 {
		t.Errorf("%d rows arrived", n)
	}
	t.Log("questions before and after:", before, b.count())
	if b.count() != 14 {
		t.Errorf("%d questions, and 14 are right: 10 rows and 4 that a person let go again", b.count())
	}
}

// Stop is pressed while a question is out. Its answer is kept, and going on does not pay for it again.
func TestStopWhileAsking(t *testing.T) {
	b := &brain{gate: make(chan struct{}, 100), in: make(chan string, 100)}
	r := setup(t, model(t, b), true, 1)
	a, m := r.agent(loop("50"))
	id := r.try(a, map[string]flow.Value{m.ids["in"]: rows(6)})
	for range 4 {
		<-b.in
	}
	r.must(r.a.DB.Run("UPDATE runs SET stop=1 WHERE id=?", id))
	for range 50 {
		b.gate <- struct{}{}
	}
	r.wait(id, "stopped")
	if b.count() != 4 {
		t.Errorf("%d questions went out before the stop", b.count())
	}
	r.must(0, r.s.do(func(q query) error { return again(q, id) }))
	r.wait(id, "done")
	if b.count() != 6 {
		t.Errorf("%d questions for 6 rows", b.count())
	}
}

// The draft changes while a run waits for a person. The run ends as it began.
func TestEditWhileRunning(t *testing.T) {
	r := setup(t, "", true, 1)
	a, m := r.agent(func(m *maker) {
		m.add("p", "person", "Ask", "task", "Go on?")
		m.add("v", "value", "Text", "kind", "text", "value", "old")
		m.add("g", "gate", "Gate", "kind", "text")
		m.add("o", "outtext", "Out", "title", "Out")
		m.wire("p.answer > g.if", "v.value > g.value", "g.then > o.value")
	})
	id := r.try(a, nil)
	r.wait(id, "waiting")
	g, _ := flow.Parse(a.S("doc"))
	_, err := g.Change(m.ids["v"], map[string]string{"value": "new"})
	r.must(0, err)
	r.must(r.a.DB.Run("UPDATE agents SET doc=?,rev=rev+1 WHERE id=?", g.JSON(), a.I("id")))
	r.must(r.a.DB.Run("UPDATE asks SET state='answered',answer=? WHERE run_id=?", toJSON(flow.Yes(true)), id))
	r.must(r.a.DB.Run("UPDATE runs SET state='queued' WHERE id=?", id))
	r.wait(id, "done")
	if s := r.result(id, m.ids["o"]); s != "old" {
		t.Errorf("the run gave %q", s)
	}
}

// An answer in the wrong form is asked for once more. When that fails too, going on asks anew, because the old answers are of no use.
func TestWrongForm(t *testing.T) {
	bad := true
	b := &brain{say: func(string, int) string {
		if bad {
			return "I would say it is a bit of both"
		}
		return "Red"
	}}
	r := setup(t, model(t, b), true, 1)
	a, m := r.agent(func(m *maker) {
		m.add("in", "field", "In", "label", "In", "kind", "text")
		m.add("w", "choose", "Colour", "options", "Red\nBlue", "none", "")
		m.add("o", "outvalue", "Out", "title", "Out")
		m.wire("in.value > w.text", "w.choice > o.value")
	})
	id := r.try(a, map[string]flow.Value{m.ids["in"]: flow.T("x")})
	x := r.wait(id, "failed", "done")
	if x.S("state") != "failed" || b.count() != 2 {
		t.Errorf("%s after %d questions", x.S("state"), b.count())
	}
	bad = false
	r.must(0, r.s.do(func(q query) error { return again(q, id) }))
	r.wait(id, "done")
	if s := r.result(id, m.ids["o"]); s != "Red" || b.count() != 3 {
		t.Errorf("%q after %d questions", s, b.count())
	}
}

// Private addresses are refused, for pages and for connections, also behind a redirect.
func TestPrivateAddresses(t *testing.T) {
	r := setup(t, "", false, 0)
	for _, u := range []string{"http://127.0.0.1:80/", "http://localhost/", "http://[::1]/", "http://10.0.0.1/", "http://169.254.169.254/latest/meta-data", "http://192.168.1.1/", "http://[::ffff:127.0.0.1]/", "http://0.0.0.0/", "http://2130706433/", "file:///etc/passwd", "http://user@example.com/", "gopher://example.com/"} {
		c, stop := context.WithTimeout(context.Background(), 5*time.Second)
		if text, err := readPage(c, u, nil, false); err == nil {
			t.Errorf("%s was read: %q", u, text)
		} else if strings.Contains(err.Error(), "127.0.0.1:") {
			t.Errorf("%s: the message names an address: %s", u, err)
		}
		stop()
	}
	for _, u := range []string{"http://api.example.com", "https://127.0.0.1/x", "https://u:p@api.example.com", "https://api.example.com/?key=1", "https://api.example.com/../x", "ftp://api.example.com", "https://10.1.2.3"} {
		if b, err := r.s.base(u); err == nil {
			t.Errorf("%s was taken as %s", u, b)
		}
	}
	// with private addresses allowed, a redirect still cannot leave the named sites
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "secret page") }))
	defer other.Close()
	first := httptest.NewServer(http.RedirectHandler(strings.Replace(other.URL, "127.0.0.1", "localhost", 1), 302))
	defer first.Close()
	if text, err := readPage(context.Background(), first.URL, []string{"127.0.0.1"}, true); err == nil {
		t.Errorf("the redirect was followed: %q", text)
	}
	if text, err := readPage(context.Background(), first.URL, []string{"127.0.0.1", "localhost"}, true); err != nil || text != "secret page" {
		t.Errorf("%q %v", text, err)
	}
}

func TestNextTime(t *testing.T) {
	at := func(s string) time.Time { x, _ := time.Parse(time.RFC3339, s); return x }
	for _, x := range []struct {
		every, at, zone, from, want string
		on                          int
	}{
		{"day", "08:30", "UTC", "2026-03-31T08:30:00Z", "2026-04-01T08:30:00Z", 0},
		{"work", "08:30", "UTC", "2026-04-03T09:00:00Z", "2026-04-06T08:30:00Z", 0},
		{"week", "00:00", "UTC", "2026-04-03T09:00:00Z", "2026-04-05T00:00:00Z", 0},
		{"month", "06:00", "UTC", "2026-02-01T00:00:00Z", "2026-02-28T06:00:00Z", 31},
		{"month", "06:00", "UTC", "2026-02-28T06:00:00Z", "2026-03-31T06:00:00Z", 31},
		{"day", "02:30", "Europe/Berlin", "2026-03-28T12:00:00Z", "2026-03-29T01:30:00Z", 0}, // this hour does not exist
		{"day", "23:15", "Asia/Dhaka", "2026-03-28T17:15:00Z", "2026-03-29T17:15:00Z", 0},
	} {
		if got := nextTime(x.every, x.at, x.on, x.zone, at(x.from)); !got.Equal(at(x.want)) {
			t.Errorf("%s %s in %s after %s: %s", x.every, x.at, x.zone, x.from, got.UTC().Format(time.RFC3339))
		}
	}
}

// A file with thousands of rows goes through tables quickly, and through a loop up to its limit.
func TestThousandsOfRows(t *testing.T) {
	r := setup(t, "", true, 1)
	a, m := r.agent(func(m *maker) {
		m.add("in", "field", "In", "label", "In", "kind", "file")
		m.add("r", "readtable", "Read", "numbers", "Nr")
		m.add("e", "each", "Each", "limit", "2000", "over", "cut")
		m.add("n", "cell", "Nr", "column", "Nr", "kind", "number")
		m.add("k", "calculate", "Double", "formula", "x * 2")
		m.add("c", "collect", "Collect", "columns", "Double")
		m.add("t", "total", "All", "column", "Nr")
		m.add("o", "outtable", "Out", "title", "Out")
		m.add("s", "outvalue", "Sum", "title", "Sum")
		m.wire("in.value > r.file", "r.table > e.table", "r.table > t.table", "e.row > n.row", "n.value > k.:x", "e.row > c.row", "k.result > c.:Double", "c.table > o.value", "t.total > s.value")
	})
	from := time.Now()
	id := r.try(a, map[string]flow.Value{m.ids["in"]: rows(60000)})
	x := r.wait(id, "done", "failed")
	if x.S("state") != "done" || r.result(id, m.ids["s"]) != "1799970000" || !strings.Contains(r.result(id, m.ids["o"]), "1999,name-1999,3998") {
		t.Errorf("%v %s", x["err"], r.result(id, m.ids["s"]))
	}
	t.Log(time.Since(from))
}

// A process that was killed leaves its run marked as taken. When the mark is too old, another process goes on,
// and the old one can no longer write anything.
func TestKilledProcess(t *testing.T) {
	r := setup(t, "", true, 0)
	a, m := r.agent(func(m *maker) {
		m.add("v", "value", "Text", "kind", "text", "value", "x")
		m.add("o", "outtext", "Out", "title", "Out")
		m.wire("v.value > o.value")
	})
	id := r.try(a, nil)
	r.must(r.a.DB.Run("UPDATE runs SET state='running',lease='dead',lease_until=?,started_at=1 WHERE id=?", time.Now().Unix()+1, id))
	old, _ := r.a.DB.One("SELECT * FROM runs WHERE id=?", id)
	if r.s.next() {
		t.Error("the run was taken from a process that is still alive")
	}
	r.process(1)
	r.wait(id, "done")
	if s := r.result(id, m.ids["o"]); s != "x" {
		t.Errorf("%q", s)
	}
	w := &world{s: r.s, run: old, ws: r.ws}
	if err := w.Save([]*flow.Step{{Node: m.ids["v"], Iter: -1, State: "failed", Err: "late"}}); err != errLost {
		t.Errorf("the dead process could still write: %v", err)
	}
	r.s.end(old, flow.Outcome{State: "failed"})
	if x := r.wait(id, "done", "failed"); x.S("state") != "done" {
		t.Error("the dead process changed the outcome")
	}
}

// A schedule starts one run when it is due, also when two servers look at the same time, and only one after a long pause.
func TestSchedule(t *testing.T) {
	r := setup(t, "", true, 0)
	r.must(r.a.DB.Insert("wordings", Row{"workspace_id": r.ws, "title": "Closing", "text": "Bye", "created_by": r.uid, "created_at": 1, "updated_at": 1}))
	a, err := r.s.fromStarter(r.ws, r.uid, "notice", "", true)
	r.must(0, err)
	now := time.Now()
	id, err := r.a.DB.Insert("clocks", Row{"workspace_id": r.ws, "agent_id": a.I("id"), "every": "day", "at": "07:30", "zone": "UTC", "inputs": "{}", "next_at": now.AddDate(0, 0, -5).Unix(), "created_by": r.uid, "created_at": 1})
	r.must(id, err)
	var g sync.WaitGroup
	for range 4 {
		g.Go(func() { newService(r.a, context.Background()).clock(now) })
	}
	g.Wait()
	if n := r.a.DB.Int("SELECT COUNT(*) FROM runs"); n != 1 {
		t.Errorf("%d runs", n)
	}
	k, _ := r.a.DB.One("SELECT * FROM clocks WHERE id=?", id)
	if k.I("next_at") <= now.Unix() || k.S("last_err") != "" {
		t.Error(k)
	}
	// somebody who has left starts nothing
	r.must(r.a.DB.Run("UPDATE members SET role='viewer' WHERE user_id=?", r.uid))
	r.must(r.a.DB.Run("UPDATE clocks SET next_at=1 WHERE id=?", id))
	r.s.clock(now)
	k, _ = r.a.DB.One("SELECT * FROM clocks WHERE id=?", id)
	if n := r.a.DB.Int("SELECT COUNT(*) FROM runs"); n != 1 || k.S("last_err") == "" {
		t.Errorf("%d runs, %v", n, k)
	}
}

// Old contents go, and what the run cost stays. Questions that nobody answers end.
func TestTidy(t *testing.T) {
	r := setup(t, "", true, 1)
	a, _ := r.agent(func(m *maker) {
		m.add("p", "person", "Ask", "task", "Go on?", "days", "2")
		m.add("o", "outvalue", "Out", "title", "Out")
		m.wire("p.answer > o.value")
	})
	id := r.try(a, nil)
	r.wait(id, "waiting")
	r.s.tidy(time.Now().AddDate(0, 0, 1))
	r.wait(id, "waiting")
	r.s.tidy(time.Now().AddDate(0, 0, 3))
	x := r.wait(id, "failed", "done")
	if x.S("state") != "failed" {
		t.Error(x)
	}
	r.s.tidy(time.Now().AddDate(0, 0, 89))
	if r.a.DB.Int("SELECT COUNT(*) FROM steps WHERE run_id=?", id) == 0 {
		t.Error("the contents went too early")
	}
	r.s.tidy(time.Now().AddDate(0, 0, 92))
	if n := r.a.DB.Int("SELECT (SELECT COUNT(*) FROM steps)+(SELECT COUNT(*) FROM asks)+(SELECT COUNT(*) FROM files)"); n > 0 || r.a.DB.Int("SELECT emptied FROM runs WHERE id=?", id) != 1 {
		t.Errorf("%d records are left", n)
	}
}
