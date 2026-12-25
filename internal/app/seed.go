package app

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/imranbru99/auto-gpt-alternative-source-code/internal/flow"
	"github.com/imranbru99/auto-gpt-alternative-source-code/internal/platform"
)

const closing = "Kind regards\nThe office at Alder Yard\nMonday to Friday, 8:30 to 16:00"

// starter gives a new workspace one agent that works without a language model.
func (s *service) starter(ws, owner int64) error {
	if _, err := s.a.DB.Insert("wordings", Row{"workspace_id": ws, "title": "Closing", "text": "Kind regards", "created_by": owner, "created_at": platform.Now(), "updated_at": platform.Now()}); err != nil {
		return err
	}
	_, err := s.fromStarter(ws, owner, "invoices", "", true)
	return err
}

// fromStarter makes an agent from an example, with its tests. A released one is tested first, like any other.
func (s *service) fromStarter(ws, uid int64, key, name string, on bool) (Row, error) {
	x := starterBy(key)
	if name == "" {
		name = x.Name
	}
	var id int64
	if err := s.do(func(q query) (err error) {
		if id, err = s.create(q, ws, uid, name, x.Purpose, x.graph(), ""); err != nil {
			return err
		}
		for _, k := range x.cases() {
			if _, err = insert(q, "cases", Row{"workspace_id": ws, "agent_id": id, "name": k.Name, "doc": toJSON(k), "created_by": uid, "created_at": platform.Now()}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return nil, err
	}
	load := func() (Row, error) { return s.a.DB.One("SELECT * FROM agents WHERE id=?", id) }
	a, err := load()
	if err != nil || !on {
		return a, err
	}
	if _, err := s.publishDraft(a, uid, "First version"); err != nil {
		return nil, fmt.Errorf("%s: %w", key, err)
	}
	if _, err := s.a.DB.Run("UPDATE agents SET state='on' WHERE id=?", id); err != nil {
		return nil, err
	}
	return load()
}

type demo struct {
	*service
	ws   int64
	uid  map[string]int64
	last int64
}

func (d *demo) shift(table string, id, ago int64, cols ...string) error {
	for _, c := range cols {
		if _, err := d.a.DB.Run("UPDATE "+table+" SET "+c+"="+c+"-? WHERE id=? AND "+c+">0", ago, id); err != nil {
			return err
		}
	}
	return nil
}

// work does a held run with written answers and moves it into the past.
func (d *demo) finish(id, ago int64, stubs map[string]string) error {
	run, err := d.a.DB.One("SELECT * FROM runs WHERE id=?", id)
	if err != nil {
		return err
	}
	f, err := d.a.DB.One("SELECT doc FROM frozen WHERE id=?", run.I("frozen_id"))
	if err != nil {
		return err
	}
	g, err := flow.Parse(f.S("doc"))
	if err != nil {
		return err
	}
	run["day"] = time.Unix(platform.Now()-ago, 0).UTC().Format("2006-01-02")
	if _, err := d.a.DB.Run("UPDATE runs SET day=? WHERE id=?", run["day"], id); err != nil {
		return err
	}
	w := &world{s: d.service, run: run, ws: d.ws, g: g, inputs: fromJSON[map[string]flow.Value](run.S("inputs")), free: d.holidays(d.ws), stubs: stubs}
	out, err := flow.Run(context.Background(), g, w, nil)
	if err != nil {
		return err
	}
	when := platform.Now() - ago
	for _, n := range g.Nodes { // what the written answers would have cost
		if s, ok := stubs[n.ID]; ok && flow.Specs[n.Block].Out == "model" {
			calls := 1
			if n.Block == "decide" {
				calls = 3
			}
			for k := range calls {
				tokens := int64(310+170*k) + int64(flow.Tokens(s))
				if _, err := d.a.DB.Insert("questions", Row{"workspace_id": d.ws, "agent_id": run.I("agent_id"), "run_id": id, "batch_id": run["batch_id"], "node": n.ID, "iter": -1, "k": k, "state": "back", "print": "", "tokens": tokens, "cost": price(tokens, 2000), "month": time.Unix(when, 0).UTC().Format("2006-01"), "created_at": when}); err != nil {
					return err
				}
			}
		}
	}
	d.end(run, out)
	if err := d.shift("runs", id, ago, "created_at", "started_at", "ended_at"); err != nil {
		return err
	}
	_, err = d.a.DB.Run("UPDATE asks SET created_at=created_at-?1 WHERE run_id=?2", ago, id)
	return err
}

func (d *demo) run(a Row, who, origin string, ago int64, in map[string]given, stubs map[string]string) (int64, error) {
	id, _, err := d.launch(a, d.uid[who], origin, false, "", func(g *flow.Graph) (map[string]flow.Value, error) {
		out := map[string]flow.Value{}
		for _, n := range g.Of("field") {
			x, ok := in[n.Get("label")]
			if !ok {
				continue
			}
			var err error
			if x.File != "" {
				out[n.ID], err = (&upload{x.File, x.Data}).value()
			} else {
				out[n.ID], err = n.Fill(x.Text)
			}
			if err != nil {
				return nil, err
			}
		}
		return out, nil
	})
	if err != nil {
		return 0, err
	}
	return id, d.finish(id, ago, stubs)
}

func ids(x string) map[string]string { return starterBy(x).make().ids }

// Seed fills the demo workspace: the office of a small business park. All names and figures are invented.
func Seed(a *platform.App, ws, owner int64) error {
	d := &demo{service: newService(a, context.Background()), ws: ws, uid: map[string]int64{}}
	d.hold = true
	for _, r := range []string{"owner", "manager", "editor", "viewer"} {
		d.uid[r] = a.DB.Int("SELECT id FROM users WHERE email=?", r+"@demo.test")
	}
	now := platform.Now()
	const day = int64(86400)
	for _, w := range [][2]string{{"Closing", closing}, {"Deposit", "The deposit is paid back within thirty days after the keys are returned, less any amount that is still open."}, {"Parking", "Please use the marked spaces only. Deliveries may stop at the gate for fifteen minutes."}} {
		if _, err := a.DB.Insert("wordings", Row{"workspace_id": ws, "title": w[0], "text": w[1], "created_by": owner, "created_at": now - 30*day, "updated_at": now - 30*day}); err != nil {
			return err
		}
	}
	y := time.Now().UTC().Year()
	for _, k := range []int{y, y + 1} {
		for _, h := range [][2]string{{"New Year", "01-01"}, {"Labour Day", "05-01"}, {"Christmas Day", "12-25"}, {"Boxing Day", "12-26"}} {
			if _, err := a.DB.Insert("holidays", Row{"workspace_id": ws, "name": h[0], "day": fmt.Sprintf("%d-%s", k, h[1]), "created_by": owner, "created_at": now - 30*day, "updated_at": now - 30*day}); err != nil {
				return err
			}
		}
	}
	if _, err := a.DB.Insert("connections", Row{"workspace_id": ws, "name": "Accounts", "base": "https://accounts.alderyard.example/v1", "kind": "bearer", "secret": a.Seal("demo-" + platform.Token(12)), "sign": a.Seal(platform.Token(16)), "created_by": owner, "created_at": now - 28*day}); err != nil {
		return err
	}
	made := map[string]Row{}
	for i, k := range [][2]string{{"invoices", ""}, {"meters", ""}, {"reminders", ""}, {"enquiries", "Answer tenant enquiries"}, {"late", ""}, {"notice", ""}} {
		x, err := d.fromStarter(ws, d.uid["manager"], k[0], k[1], true)
		if err != nil {
			return err
		}
		made[k[0]] = x
		if err := d.shift("agents", x.I("id"), int64(27-i)*day, "created_at", "updated_at"); err != nil {
			return err
		}
		if _, err := a.DB.Run("UPDATE releases SET created_at=created_at-? WHERE agent_id=?", int64(27-i)*day, x.I("id")); err != nil {
			return err
		}
	}
	orders, invoices := "Order,Supplier,Agreed\nA-1040,Marlow Timber,1840.00\nA-1041,Orchard Print,265.50\nA-1042,Stanwick Lifts,990.00\nA-1043,Marlow Timber,412.75\nA-1044,Brightwater Cleaning,1260.00\nA-1045,Kestrel Security,875.00\nA-1046,Orchard Print,118.20\n", "Invoice;Order;Amount\nMT-9021;A-1040;1.840,00\nOP-0118;A-1041;312,00\nSL-0077;A-1042;990,00\nMT-9040;A-1043;421,75\nBC-3310;A-1044;1.260,00\nKS-5502;A-1045;925,00\nOP-0121;A-1046;118,20\nVH-0009;A-1099;80,00\n"
	inv := made["invoices"]
	if _, err := d.run(inv, "editor", "form", 20*day, map[string]given{"Orders": csv("orders.csv", orders), "Invoices": csv("invoices.csv", strings.Replace(invoices, "925,00", "875,00", 1))}, nil); err != nil {
		return err
	}
	// the second version lets small differences pass
	g, err := flow.Parse(inv.S("doc"))
	if err != nil {
		return err
	}
	in := ids("invoices")
	if _, err := g.Change(in["f"], map[string]string{"column": "Difference", "op": "more", "value": "10"}); err != nil {
		return err
	}
	if err := g.Rename(in["f"], "More than 10 too much"); err != nil {
		return err
	}
	if _, err := a.DB.Run("UPDATE agents SET doc=?,rev=rev+1 WHERE id=?", g.JSON(), inv.I("id")); err != nil {
		return err
	}
	k := starterBy("invoices").cases()[0]
	k.Name = "Small differences pass"
	k.Want = []want{{in["out"], "rows", "1"}, {in["lost"], "contains", "ZZ-1"}, {in["doc"], "contains", "differ from their order: 1, by 46.50 in total"}}
	if _, err := a.DB.Run("UPDATE cases SET name=?,doc=? WHERE agent_id=?", k.Name, toJSON(k), inv.I("id")); err != nil {
		return err
	}
	if inv, err = a.DB.One("SELECT * FROM agents WHERE id=?", inv.I("id")); err != nil {
		return err
	}
	if _, err := d.publishDraft(inv, d.uid["manager"], "Differences of up to 10 are fine, as agreed with the accounts."); err != nil {
		return err
	}
	if _, err := a.DB.Run("UPDATE releases SET created_at=created_at-? WHERE agent_id=? AND n=2", 12*day, inv.I("id")); err != nil {
		return err
	}
	if inv, err = a.DB.One("SELECT * FROM agents WHERE id=?", inv.I("id")); err != nil {
		return err
	}
	for i, x := range []string{strings.Replace(invoices, "Amount", "Total", 1), invoices} { // the first file has another heading, so the run says so
		if _, err := d.run(inv, "editor", "form", int64(2*3600-i*900), map[string]given{"Orders": csv("orders.csv", orders), "Invoices": csv("invoices.csv", x)}, nil); err != nil {
			return err
		}
	}
	if _, err := d.run(made["meters"], "editor", "form", 5*day, map[string]given{"Readings": csv("readings.csv", "Room;Tenant;Old;New\n1.01;Fenwick Dental;10420;11020\n1.02;Lark Bakery;8815;10890,5\n1.03;Hill & Son;3310;3655\n2.01;Studio Quill;4102;4377\n2.02;Pine Street Yoga;990;1204,5\n2.04;Marrow Books;7215;7480\n"), "Price per unit": {Text: "0.31"}, "Largest use that is plausible": {Text: "1500"}}, nil); err != nil {
		return err
	}
	late := time.Now().UTC()
	date := func(n int) string { return late.AddDate(0, 0, n).Format("2006-01-02") }
	open := "Customer,Contact,Invoice,Amount,Due\nFenwick Dental,Ana Ruiz,2041,480.00," + date(-39) + "\nLark Bakery,Tom Yeo,2044,96.40," + date(-12) + "\nHill & Son,Ruth Hill,2050,1310.00," + date(9) + "\nMarrow Books,Ines Cole,2039,220.00," + date(-51) + "\n"
	if _, err := d.run(made["reminders"], "editor", "form", 3*3600, map[string]given{"Open invoices": csv("open-invoices.csv", open)}, nil); err != nil {
		return err
	}
	if _, err := d.run(made["notice"], "manager", "schedule", 6*day, nil, nil); err != nil {
		return err
	}
	if _, err := a.DB.Insert("clocks", Row{"workspace_id": ws, "agent_id": made["notice"].I("id"), "every": "month", "at": "07:30", "on_day": 28, "zone": "UTC", "inputs": "{}", "next_at": nextTime("month", "07:30", 28, "UTC", time.Now()).Unix(), "created_by": d.uid["manager"], "created_at": now - 20*day}); err != nil {
		return err
	}
	l := ids("late")
	id, err := d.run(made["late"], "editor", "form", 26*3600, map[string]given{"Complaint": {Text: "Hello, my parcel K-502 was promised for Wednesday and I got it a whole week later. Is that normal? Ines Cole, Marrow Books"}, "Parcels": csv("parcels.csv", demoFreight)}, map[string]string{l["d"]: "The complaint is right. K-502 was promised for 4 March 2026 and came on 11 March 2026, which is 5 working days late."})
	if err != nil {
		return err
	}
	for i, p := range []flow.Pick{{Block: "Look up a parcel", Why: "The complaint names K-502, so its dates come first.", With: map[string]string{"key": "K-502"}, Result: "Parcel: K-502\nPromised: 2026-03-04\nDelivered: 2026-03-11"}, {Block: "Working days between", Why: "Both dates are known. Now the working days between them.", With: map[string]string{"from": "2026-03-04", "to": "2026-03-11"}, Result: "5"}} {
		if _, err := a.DB.Insert("picks", Row{"run_id": id, "workspace_id": ws, "node": l["d"], "iter": -1, "k": i, "doc": toJSON(p)}); err != nil {
			return err
		}
	}
	ss, err := a.DB.All("SELECT * FROM steps WHERE run_id=?", id)
	if err != nil {
		return err
	}
	steps, err := loadSteps(ss)
	if err != nil {
		return err
	}
	for _, x := range steps { // the two choices above, counted
		if x.Node == l["d"] {
			x.Out["steps"] = flow.Value{Kind: flow.Number, Text: "2"}
		}
	}
	if err := d.do(func(q query) error { return saveSteps(q, ws, id, steps) }); err != nil {
		return err
	}
	if err := d.mail(made["enquiries"]); err != nil {
		return err
	}
	fig := starterBy("figures")
	if err := d.do(func(q query) error {
		_, err := d.create(q, ws, d.uid["editor"], fig.Name, fig.Purpose, fig.graph(), "pending")
		return err
	}); err != nil {
		return err
	}
	if _, err := a.DB.Insert("shelf", Row{"workspace_id": ws, "name": made["meters"].S("name"), "purpose": made["meters"].S("purpose"), "doc": made["meters"].S("doc"), "created_by": d.uid["manager"], "created_at": now - 9*day}); err != nil {
		return err
	}
	if _, err := a.DB.Insert("doors", Row{"workspace_id": ws, "agent_id": made["enquiries"].I("id"), "kind": "form", "token": platform.Token(16), "created_by": d.uid["manager"], "created_at": now - 15*day}); err != nil {
		return err
	}
	for i, p := range [][4]string{
		{"what-a-wire-can-carry", "What a wire can carry", "Why a workbench for office agents should refuse some connections.", "Most mistakes in office automation are dull. A date ends up in a field for amounts. A whole table is pasted where one name was expected. Nobody notices until a letter goes out that says Dear 2026-03-04.\n\nTenon gives every input and every output a kind. There are seven of them: text, number, yes or no, date, row, table and file. A wire goes only between two ends that agree. When they do not, the bench says so in a sentence and names the block that belongs in between.\n\nThis costs a moment while you build. It saves the afternoon on which you would have looked for the reason. It also makes an agent easier to read, because the shape of a wire already tells you what travels through it."},
		{"one-bad-row", "One bad row out of a thousand", "How a list goes on when a single line in it is wrong, and what happens to that line.", "A file with a thousand rows nearly always has one that is wrong. The amount says see note, or somebody typed two dates into one cell. There are two poor ways to deal with it. One is to stop everything. The other is to go on and tell nobody.\n\nIn a loop you decide what should happen. The run can stop at the first problem, or it can set the row aside and go on. A row that was set aside keeps its reason, and the run says how many there were.\n\nLater you repeat only those rows. Answers of a language model that have been paid for and could be used are not asked for a second time. The other nine hundred and ninety-nine rows stay as they are."},
		{"write-the-test-first", "Write down what should come out", "A small test before each release takes two minutes and answers the question whether anything broke.", "You change one block in an agent that has worked for months. Is everything else still right? Without a test the honest answer is that you will find out.\n\nA test in Tenon is a small example with a known result: these two files go in, these three rows come out. Blocks that would ask a model, a person or another system answer with what you wrote down, so a test costs nothing and sends nothing.\n\nA version is released only when all tests of the agent pass. A good start is a run that went well. One button turns it into a test. After that, add the case that once went wrong."},
	} {
		if _, err := a.DB.Insert("posts", Row{"slug": p[0], "title": p[1], "summary": p[2], "body": p[3], "created_at": now - int64(19-i*8)*day}); err != nil {
			return err
		}
	}
	return nil
}

// mail is a list of enquiries: most are answered, one answer of the model could not be used, two wait for a person.
func (d *demo) mail(a Row) error {
	m := ids("enquiries")
	type letter struct{ from, text, topic, room, urgent, draft, yes string }
	ls := []letter{
		{"Tom Yeo", "Water has been dripping from the ceiling above our oven in 1.02 since this morning. Can somebody come quickly?", "Repair", "1.02", "yes", "Dear Tom Yeo,\n\nthank you for telling us at once. Your message about the water in 1.02 is with our caretaker. Please move what stands below the leak and keep the switch by the oven off.", "yes"},
		{"Ana Ruiz", "Our last invoice names two parking spaces, but we have one. Could you check it?", "Invoice", "1.01", "no", "Dear Ana Ruiz,\n\nthank you for your message. We are checking the parking spaces on your invoice and will write to you again.", "yes"},
		{"Ruth Hill", "We are moving to a larger shop and would like to give notice for 1.03. What do you need from us?", "Notice to leave", "1.03", "no", "Dear Ruth Hill,\n\nwe are sorry to see you go. Please send us a signed letter that names the room and the day on which you want to leave.", "yes"},
		{"Ines Cole", "Is the yard open on Sunday? We would like to bring shelves in.", "Other question", "2.04", "no", "Dear Ines Cole,\n\nthank you for asking. Your question about Sunday is with the office, and we will come back to you.", "yes"},
		{"Pia Lund", "The light in the corridor on the second floor has been flickering for days.", "Something with the lamps, I think", "2.01", "no", "Dear Pia Lund,\n\nthank you for the hint about the light.", "yes"},
		{"Omar Finch", "The key for the yoga studio turns in the lock but the door does not open. Class starts at six.", "Repair", "2.02", "yes", "Dear Omar Finch,\n\nyour message about the lock of 2.02 has arrived. The caretaker knows that your class starts at six.", ""},
		{"Ana Ruiz", "Please send the invoice for the sign next to the entrance to our accountant as well.", "Invoice", "1.01", "no", "Dear Ana Ruiz,\n\nthank you, your request about the invoice for the sign has arrived. Please tell us the address of your accountant.", ""},
	}
	rel, err := d.release(d.a.DB, a.I("id"), a.I("version"))
	if err != nil {
		return err
	}
	t, in := &flow.Grid{Cols: []string{"From", "Message"}}, []map[string]flow.Value{}
	for _, l := range ls {
		t.Rows = append(t.Rows, []string{l.from, l.text})
		in = append(in, map[string]flow.Value{m["in"]: flow.T(l.text + "\n\n" + l.from)})
	}
	if err := d.a.Spend(d.ws, "runs", int64(len(ls))); err != nil {
		return err
	}
	list, err := d.storeList(a, rel, d.uid["editor"], "messages-of-the-week.csv", t, in, 1_000_000, "")
	if err != nil {
		return err
	}
	rs, err := d.a.DB.All("SELECT id FROM runs WHERE batch_id=? ORDER BY row_n", list)
	if err != nil {
		return err
	}
	const ago = 70 * 60
	for i, r := range rs {
		l := ls[i]
		st := map[string]string{m["c"]: l.topic, m["f"]: "Name: " + l.from + "\nRoom: " + l.room + "\nUrgent: " + l.urgent, m["w"]: l.draft}
		if l.yes != "" {
			st[m["a"]] = l.yes
		}
		if err := d.finish(r.I("id"), ago-int64(i)*40, st); err != nil {
			return err
		}
	}
	for _, x := range []string{"steps SET err=? WHERE state='failed' AND run_id IN (SELECT id FROM runs WHERE batch_id=?)", "runs SET err=? WHERE state='failed' AND batch_id=?"} {
		if _, err := d.a.DB.Run("UPDATE "+x, "The model chose “Something with the lamps, I think”, which is not one of the answers, also the second time.", list); err != nil {
			return err
		}
	}
	return d.shift("batches", list, ago+60, "created_at")
}
