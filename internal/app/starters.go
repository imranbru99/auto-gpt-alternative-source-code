package app

import (
	"fmt"
	"strings"

	"github.com/imranbru99/auto-gpt-alternative-source-code/internal/flow"
)

// starter is an example that comes with the program. It is made of the same blocks that people use.
type starter struct {
	Key, Name, Purpose, Needs string
	build                     func(*maker)
	tests                     func(*maker) []kase
}

// maker puts a graph together from short words. A mistake in it is a mistake in the program, and a test finds it.
type maker struct {
	g   *flow.Graph
	ids map[string]string
}

func (m *maker) add(key, block, name string, set ...string) {
	n, err := m.g.Add(block, 0, len(m.g.Nodes)*10)
	if err == nil && name != "" {
		err = m.g.Rename(n.ID, name)
	}
	kv := map[string]string{}
	for i := 0; i+1 < len(set); i += 2 {
		kv[set[i]] = set[i+1]
	}
	if err == nil {
		_, err = m.g.Change(n.ID, kv)
	}
	if err != nil {
		panic(fmt.Sprintf("%s: %v", key, err))
	}
	m.ids[key] = n.ID
}

func (m *maker) wire(pairs ...string) {
	for _, p := range pairs {
		a, b, _ := strings.Cut(p, " > ")
		f, o, _ := strings.Cut(a, ".")
		t, i, _ := strings.Cut(b, ".")
		if err := m.g.Connect(flow.Wire{From: m.ids[f], Out: o, To: m.ids[t], In: i}); err != nil {
			panic(fmt.Sprintf("%s: %v", p, err))
		}
	}
}

func (x *starter) make() *maker {
	m := &maker{g: &flow.Graph{}, ids: map[string]string{}}
	x.build(m)
	m.g.Tidy()
	return m
}

func (x *starter) graph() *flow.Graph { return x.make().g }
func (x *starter) cases() []kase      { return x.tests(x.make()) }

func starterBy(key string) *starter {
	for _, x := range starters {
		if x.Key == key {
			return x
		}
	}
	return nil
}

func csv(name, text string) given { return given{File: name, Data: []byte(text)} }

const (
	demoOrders   = "Order,Supplier,Agreed\nP-311,Marlow Timber,1840.00\nP-312,Orchard Print,265.50\nP-313,Stanwick Lifts,990.00\nP-314,Marlow Timber,412.75\n"
	demoInvoices = "Invoice;Order;Amount\nMT-9021;P-311;1.840,00\nOP-118;P-312;312,00\nSL-77;P-313;990,00\nMT-9040;P-314;421,75\nZZ-1;P-399;80,00\n"
	demoOpen     = "Customer,Contact,Invoice,Amount,Due\nFenwick Dental,Ana Ruiz,2041,480.00,2026-02-20\nLark Bakery,Tom Yeo,2044,96.40,2026-03-25\nHill & Son,Ruth Hill,2050,1310.00,2026-04-15\n"
	demoUsage    = "Room;Tenant;Old;New\n1.01;Fenwick Dental;10420;11020\n1.02;Lark Bakery;8815;10890,5\n2.01;Studio Quill;4102;4377\n"
	demoFreight  = "Parcel,Promised,Delivered\nK-501,2026-03-02,2026-03-02\nK-502,2026-03-04,2026-03-11\n"
)

var starters = []*starter{
	{Key: "invoices", Name: "Check supplier invoices", Purpose: "Compares the invoices of the month with what was agreed in the orders and lists every difference.", Needs: "Works without a language model.",
		build: func(m *maker) {
			m.add("o", "field", "Orders", "label", "Orders", "kind", "file", "help", "CSV with Order, Supplier and Agreed")
			m.add("i", "field", "Invoices", "label", "Invoices", "kind", "file", "help", "CSV with Invoice, Order and Amount")
			m.add("ro", "readtable", "Read the orders", "numbers", "Agreed")
			m.add("ri", "readtable", "Read the invoices", "numbers", "Amount", "form", "comma")
			m.add("j", "join", "Find the order", "left", "Order", "right", "Order")
			m.add("c", "column", "Difference", "name", "Difference", "formula", "fixed([Amount] - [Agreed], 2)")
			m.add("f", "filter", "Not as agreed", "column", "Difference", "op", "not", "value", "0")
			m.add("s", "sort", "Largest first", "column", "Difference", "down", "yes")
			m.add("t", "total", "Total difference", "column", "Difference")
			m.add("x", "template", "Summary", "text", "Invoices that differ from their order: {{rows}}, by {{sum}} in total.\nInvoices that name an unknown order: {{lost}}.")
			m.add("m", "calculate", "Two places", "formula", "fixed(total, 2)", "gives", "text")
			m.add("n", "total", "Count without an order")
			m.add("out", "outtable", "Differences", "title", "Differences")
			m.add("lost", "outtable", "Without an order", "title", "Without an order")
			m.add("doc", "outtext", "Note", "title", "Summary")
			m.add("file", "outfile", "File", "title", "Differences as a file", "name", "differences-{{today}}")
			m.wire("o.value > ro.file", "i.value > ri.file", "ri.table > j.left", "ro.table > j.right", "j.table > c.table", "c.table > f.table", "f.match > s.table", "f.match > t.table", "j.alone > n.table", "t.rows > x.:rows", "t.total > m.:total", "m.result > x.:sum", "n.rows > x.:lost", "s.table > out.value", "j.alone > lost.value", "x.text > doc.value", "s.table > file.value")
		},
		tests: func(m *maker) []kase {
			return []kase{{Name: "Two differences and an unknown order", Day: "2026-03-31", In: map[string]given{m.ids["o"]: csv("orders.csv", demoOrders), m.ids["i"]: csv("invoices.csv", demoInvoices)}, Want: []want{
				{m.ids["out"], "contains", "OP-118,P-312,312.00,Orchard Print,265.50,46.50"}, {m.ids["lost"], "contains", "ZZ-1"}, {m.ids["doc"], "is", "Invoices that differ from their order: 2, by 55.50 in total.\nInvoices that name an unknown order: 1."}, {m.ids["file"], "contains", "MT-9040"}}}}
		}},
	{Key: "reminders", Name: "Payment reminders", Purpose: "Finds the invoices that are overdue, writes a reminder for each of them and lets a manager look before anything goes out.", Needs: "Works without a language model.",
		build: func(m *maker) {
			m.add("in", "field", "Open invoices", "label", "Open invoices", "kind", "file", "help", "CSV with Customer, Contact, Invoice, Amount and Due")
			m.add("r", "readtable", "Read the invoices")
			m.add("d", "today", "Today")
			m.add("f", "filter", "Overdue", "column", "Due", "op", "less")
			m.add("e", "each", "For every invoice")
			m.add("due", "cell", "Due date", "column", "Due", "kind", "date")
			m.add("n", "between", "Days late")
			m.add("w", "saydate", "Date in words")
			m.add("nd", "move", "New date", "amount", "7", "unit", "work")
			m.add("nw", "saydate", "New date in words")
			m.add("t", "template", "Letter", "text", "Dear {{row.Contact}},\n\nour invoice {{row.Invoice}} over {{row.Amount}} was due on {{due}}, {{days}} days ago. Please pay it by {{until}}. If your payment is already on its way, please ignore this letter.")
			m.add("c", "collect", "Collect the letters", "columns", "Days late,Letter")
			m.add("a", "person", "Manager looks", "task", "May these reminders go out?", "who", "manager", "days", "5")
			m.add("g", "gate", "Only with a yes", "kind", "table")
			m.add("l", "fromtable", "All letters", "text", "{{Letter}}\n\n— — —\n")
			m.add("doc", "outtext", "Letters", "title", "Letters to send")
			m.add("tab", "outtable", "List", "title", "Reminded customers")
			m.wire("in.value > r.file", "r.table > f.table", "d.date > f.value", "f.match > e.table", "e.row > due.row", "due.value > n.from", "d.date > n.to", "due.value > w.date", "d.date > nd.date", "nd.date > nw.date", "e.row > t.row", "w.text > t.:due", "n.days > t.:days", "nw.text > t.:until", "e.row > c.row", "n.days > c.:Days late", "t.text > c.:Letter", "c.table > a.about", "a.answer > g.if", "c.table > g.value", "g.then > l.table", "l.text > doc.value", "g.then > tab.value")
		},
		tests: func(m *maker) []kase {
			in := map[string]given{m.ids["in"]: csv("open.csv", demoOpen)}
			return []kase{
				{Name: "Two are late, the manager agrees", Day: "2026-03-31", In: in, Stubs: map[string]string{m.ids["a"]: "yes"}, Want: []want{{m.ids["doc"], "contains", "invoice 2041 over 480.00 was due on 20 February 2026, 39 days ago"}, {m.ids["tab"], "rows", "2"}}},
				{Name: "The manager says no", Day: "2026-03-31", In: in, Stubs: map[string]string{m.ids["a"]: "no"}, Want: []want{{m.ids["doc"], "nothing", ""}, {m.ids["tab"], "nothing", ""}}}}
		}},
	{Key: "meters", Name: "Meter readings", Purpose: "Works out what every tenant used and owes, sets readings aside that cannot be right, and makes a file for the accounts.", Needs: "Works without a language model.",
		build: func(m *maker) {
			m.add("in", "field", "Readings", "label", "Readings", "kind", "file", "help", "CSV with Room, Tenant, Old and New")
			m.add("p", "field", "Price", "label", "Price per unit", "kind", "number")
			m.add("lim", "field", "Limit", "label", "Largest use that is plausible", "kind", "number")
			m.add("r", "readtable", "Read the meters", "numbers", "Old,New", "form", "comma")
			m.add("u", "column", "Units used", "name", "Used", "formula", "[New] - [Old]")
			m.add("hi", "filter", "Too much", "column", "Used", "op", "more")
			m.add("e", "each", "For every room")
			m.add("v", "cell", "Units", "column", "Used", "kind", "number")
			m.add("k", "calculate", "Amount", "formula", "fixed(units * price, 2)", "gives", "text")
			m.add("c", "collect", "Collect", "columns", "Amount")
			m.add("t", "total", "Sum", "column", "Amount")
			m.add("s2", "calculate", "Two places", "formula", "fixed(total, 2)", "gives", "text")
			m.add("tab", "outtable", "Amounts", "title", "Amounts")
			m.add("sum", "outvalue", "Total", "title", "Total")
			m.add("odd", "outtable", "To check", "title", "Please read these meters again")
			m.add("file", "outfile", "File", "title", "For the accounts", "name", "meters-{{today}}", "separator", "semicolon")
			m.wire("in.value > r.file", "r.table > u.table", "u.table > hi.table", "lim.value > hi.value", "hi.rest > e.table", "e.row > v.row", "v.value > k.:units", "p.value > k.:price", "e.row > c.row", "k.result > c.:Amount", "c.table > t.table", "c.table > tab.value", "t.total > s2.:total", "s2.result > sum.value", "hi.match > odd.value", "c.table > file.value")
		},
		tests: func(m *maker) []kase {
			return []kase{{Name: "Three rooms, one reading is off", Day: "2026-03-31", In: map[string]given{m.ids["in"]: csv("meters.csv", demoUsage), m.ids["p"]: {Text: "0.31"}, m.ids["lim"]: {Text: "1500"}}, Want: []want{{m.ids["sum"], "is", "271.25"}, {m.ids["odd"], "contains", "Lark Bakery"}, {m.ids["tab"], "rows", "2"}}}}
		}},
	{Key: "enquiries", Name: "Answer an enquiry", Purpose: "Finds out what a message is about, notes who wrote it, drafts an answer and lets a person decide about it.", Needs: "Needs a language model.",
		build: func(m *maker) {
			m.add("in", "field", "Message", "label", "Message", "kind", "long")
			m.add("c", "choose", "Topic", "task", "What does the writer want?", "options", "Repair\nInvoice\nNotice to leave\nOther question")
			m.add("f", "fields", "Who and where", "fields", "Name | text | who wrote the message\nRoom | text? | such as 1.02\nUrgent | yes or no | is somebody in danger, or is water running")
			m.add("w", "write", "Draft", "task", "Write a friendly answer of at most five sentences. Say that the message has arrived and what happens next. Promise no date and no money.")
			m.add("s", "wording", "Closing", "title", "Closing")
			m.add("t", "template", "Letter", "text", "{{draft}}\n\n{{closing}}")
			m.add("a", "person", "Look at the draft", "task", "May this answer go out?", "who", "editor", "days", "3")
			m.add("g", "gate", "Only with a yes", "kind", "text")
			m.add("doc", "outtext", "Answer", "title", "Answer")
			m.add("top", "outvalue", "Topic out", "title", "Topic")
			m.add("ur", "outvalue", "Urgent out", "title", "Urgent")
			m.wire("in.value > c.text", "in.value > f.text", "in.value > w.text", "c.choice > w.more", "w.text > t.:draft", "s.text > t.:closing", "t.text > a.about", "a.answer > g.if", "t.text > g.value", "g.then > doc.value", "c.choice > top.value", "f.:Urgent > ur.value")
		},
		tests: func(m *maker) []kase {
			return []kase{{Name: "Water in the bakery", Day: "2026-03-31", In: map[string]given{m.ids["in"]: {Text: "Hello, water is running from the ceiling in 1.02 since this morning! Tom Yeo"}}, Stubs: map[string]string{m.ids["c"]: "Repair", m.ids["f"]: "Name: Tom Yeo\nRoom: 1.02\nUrgent: yes", m.ids["w"]: "Dear Tom Yeo, thank you for your message.", m.ids["a"]: "yes"}, Want: []want{{m.ids["top"], "is", "Repair"}, {m.ids["ur"], "is", "yes"}, {m.ids["doc"], "contains", "Dear Tom Yeo"}}}}
		}},
	{Key: "late", Name: "Was the parcel late?", Purpose: "Reads a complaint and works out, with a list of parcels and a calendar, whether the customer is right.", Needs: "Needs a language model that may take a few steps.",
		build: func(m *maker) {
			m.add("in", "field", "Complaint", "label", "Complaint", "kind", "long")
			m.add("li", "field", "Parcels", "label", "Parcels", "kind", "file", "help", "CSV with Parcel, Promised and Delivered")
			m.add("r", "readtable", "Read the list")
			m.add("l", "lookup", "Look up a parcel", "column", "Parcel")
			m.add("b", "between", "Working days between", "unit", "work")
			m.add("d", "decide", "Find out", "task", "Find out whether the parcel in the complaint came later than promised, and by how many working days. Look the parcel up first. Answer in two sentences.", "offers", m.ids["l"]+","+m.ids["b"], "steps", "5", "cents", "4")
			m.add("doc", "outtext", "Finding", "title", "Finding")
			m.add("n", "outvalue", "Steps", "title", "Steps taken")
			m.wire("in.value > d.text", "li.value > r.file", "r.table > l.table", "d.text > doc.value", "d.steps > n.value")
		},
		tests: func(m *maker) []kase {
			return []kase{{Name: "The finding reaches the page", Day: "2026-03-31", In: map[string]given{m.ids["in"]: {Text: "K-502 came far too late."}, m.ids["li"]: csv("parcels.csv", demoFreight)}, Stubs: map[string]string{m.ids["d"]: "K-502 came 5 working days late."}, Want: []want{{m.ids["doc"], "contains", "5 working days"}}}}
		}},
	{Key: "figures", Name: "Weekly figures", Purpose: "Adds up the sales of the week by region and hands the sums to the reporting system.", Needs: "Needs a connection called Reporting.",
		build: func(m *maker) {
			m.add("in", "field", "Sales", "label", "Sales", "kind", "file", "help", "CSV with Region and Amount")
			m.add("r", "readtable", "Read the sales", "numbers", "Amount", "uneven", "aside")
			m.add("g", "group", "By region", "by", "Region", "sum", "Amount")
			m.add("s", "send", "Hand over", "connection", "Reporting", "path", "/figures")
			m.add("tab", "outtable", "Sums", "title", "Sums by region")
			m.add("bad", "outtable", "Broken lines", "title", "Lines that could not be read")
			m.add("a", "outvalue", "Answer", "title", "Status of the other system")
			m.wire("in.value > r.file", "r.table > g.table", "g.table > s.body", "g.table > tab.value", "r.aside > bad.value", "s.status > a.value")
		},
		tests: func(m *maker) []kase {
			return []kase{{Name: "Three sales and a broken line", Day: "2026-03-31", In: map[string]given{m.ids["in"]: csv("sales.csv", "Region,Amount\nNorth,10.10\nSouth,5\nNorth,0.20\nSouth\n")}, Stubs: map[string]string{m.ids["s"]: "stored"}, Want: []want{{m.ids["tab"], "contains", "North,2,10.3"}, {m.ids["bad"], "rows", "1"}, {m.ids["a"], "is", "200"}}}}
		}},
	{Key: "notice", Name: "Monthly notice", Purpose: "Writes the notice that goes on the board on the last days of a month, with the dates of the month to come.", Needs: "Works without a language model. Good for a schedule.",
		build: func(m *maker) {
			m.add("d", "today", "Today")
			m.add("n", "move", "End of next month", "amount", "1", "unit", "months", "end", "yes")
			m.add("p", "move", "Payment day", "amount", "5", "unit", "work")
			m.add("a", "saydate", "Month in words", "form", "January 2006")
			m.add("b", "saydate", "Payment day in words")
			m.add("w", "wording", "Closing", "title", "Closing")
			m.add("t", "template", "Notice", "text", "Notice for {{month}}\n\nPlease pay your rent by {{day}}. The meters are read on the last working day of the month.\n\n{{closing}}")
			m.add("o", "outtext", "Notice for the board", "title", "Notice")
			m.add("f", "outfile", "File", "title", "Notice as a file", "name", "notice-{{today}}")
			m.wire("d.date > n.date", "d.date > p.date", "n.date > a.date", "p.date > b.date", "a.text > t.:month", "b.text > t.:day", "w.text > t.:closing", "t.text > o.value", "t.text > f.value")
		},
		tests: func(m *maker) []kase {
			return []kase{{Name: "The end of March", Day: "2026-03-31", In: map[string]given{}, Want: []want{{m.ids["o"], "contains", "Notice for April 2026"}, {m.ids["o"], "contains", "by 7 April 2026"}}}}
		}},
}
