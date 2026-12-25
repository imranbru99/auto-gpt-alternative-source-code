// Package app contains the product modules.
package app

import "github.com/imranbru99/auto-gpt-alternative-source-code/internal/platform"

// Brand is the product description used on every page.
var Brand = platform.Brand{
	Name: "Tenon", Tagline: "Office agents whose parts fit together",
	Description: "Tenon is a self-hosted workbench for office agents. Join typed blocks for tables, texts, dates, people and language models. A connection that does not fit cannot be made, and every run shows what each block received and produced.",
	Repo:        "https://github.com/imranbru99/auto-gpt-alternative-source-code",
	Features: []platform.Feature{
		{Icon: "layers", Title: "Blocks with types", Text: "Every input and output has a kind: text, number, date, yes or no, row, table or file. What does not fit cannot be joined, and the bench tells you why and which block belongs in between."},
		{Icon: "file", Title: "Tables as they really are", Text: "Reads CSV files with commas, semicolons or tabs, in UTF-8, UTF-16 or Windows letters. Damaged lines are named by their number. Sums are exact to the last cent."},
		{Icon: "list", Title: "Loops with an end", Text: "Run a few blocks once for every row and collect the results. Each loop has a limit, and one bad row can be set aside without losing the others."},
		{Icon: "search", Title: "A run you can look into", Text: "The drawing shows what became of every block. Choose one and read what came in, what went out, what it cost and why it stopped."},
		{Icon: "brain", Title: "Models in their place", Text: "Ask a language model for a text, for fixed fields or for one of your answers. The form of the answer is checked. One block may decide for itself among tools that you name, with a limit on steps and money."},
		{Icon: "users", Title: "People in between", Text: "A run can stop and ask. The question waits on the desk of the right people, and the run goes on when somebody has answered, also after a restart."},
		{Icon: "play", Title: "Whole lists", Text: "Send a list of up to 5,000 rows through an agent. Stop it, let it go on, and repeat only the rows that failed. Answers that are already paid for are used again."},
		{Icon: "card", Title: "Ceilings for costs", Text: "See an estimate before you start. Limits for a run, a list and a month hold even when many questions go out at the same time."},
		{Icon: "check", Title: "Tested before released", Text: "Write down what should come out. A version is released only when its tests pass, and every run stays tied to the version it began with."},
		{Icon: "shield", Title: "Nothing hidden in a file", Text: "Exported agents carry no secrets and no data. An imported one stays off until a manager has read what it may reach."},
	},
	FAQ: []platform.QA{
		{Q: "Do I need a language model?", A: "No. Reading files, tables, calculations, dates, templates, loops, questions to people, tests, schedules and files as results work without one. Only the four blocks of the group “Model” need it, and a run that gets to one of them says what is missing."},
		{Q: "Which models can I connect?", A: "Any service with an OpenAI-compatible interface, in the cloud or on your own machine. The workspace brings its own address and key. No particular service was tested. The tests use a stand-in that follows the interface."},
		{Q: "What happens when the server stops in the middle of a run?", A: "The run goes on by itself after the restart, from the last block that was finished. If a question to the model or a request to another system was out at that moment, nobody can know whether it arrived. The run then asks you, and does not send it a second time by itself."},
		{Q: "Can a text inside a document take over an agent?", A: "A text can mislead a language model, and no program can rule that out. What it cannot do is change the graph, start a block that you did not offer, or read a secret, because those things are not within the reach of a model here. Put a person in front of everything that matters."},
		{Q: "Can it read Excel files or PDFs?", A: "Not directly. Save the sheet as CSV or the text as a text file. The program says so when it meets such a file."},
		{Q: "How large may a file be?", A: "Up to 5 MB and 100,000 rows for one run. A loop can go through at most 2,000 rows, a list has up to 5,000."},
		{Q: "Does it act without asking?", A: "Only where you built it that way. The block that sends something to another system sends to connections that a manager has set up, and a question to a person can stand before it."},
		{Q: "Is Tenon the same as AutoGPT?", A: "No. It is an independent project with its own code and has no connection to AutoGPT. It cannot open AutoGPT's own files."},
	},
	Plans: []platform.Plan{
		{Key: "free", Name: "Offcut", Blurb: "For trying it out.", Limits: map[string]int64{"agents": 5, "runs": 200, "seats": 3}, Perks: []string{"5 agents", "200 runs a month", "3 seats", "All blocks"}},
		{Key: "bench", Name: "Bench", Blurb: "For a team with regular paperwork.", Price: 2400, Limits: map[string]int64{"agents": 50, "runs": 10000, "seats": 15}, Perks: []string{"50 agents", "10,000 runs a month", "15 seats", "Each row of a list is one run"}},
		{Key: "workshop", Name: "Workshop", Blurb: "For several departments.", Price: 11900, Limits: map[string]int64{"agents": -1, "runs": -1, "seats": -1}, Perks: []string{"Unlimited agents", "Unlimited runs", "Unlimited seats"}},
	},
	Nav: []platform.NavItem{
		{Href: "/app/agents", Label: "Agents", Icon: "layers", Min: "viewer"}, {Href: "/app/asks", Label: "Questions for you", Icon: "chat", Min: "editor"}, {Href: "/app/journal", Label: "Runs", Icon: "play", Min: "viewer"}, {Href: "/app/gallery", Label: "Gallery", Icon: "folder", Min: "viewer"}, {Href: "/app/connections", Label: "Connections", Icon: "plug", Min: "editor"}, {Href: "/app/wordings", Label: "Standard texts", Icon: "file", Min: "viewer"}, {Href: "/app/holidays", Label: "Holidays", Icon: "clock", Min: "viewer"}, {Href: "/app/costs", Label: "Costs", Icon: "chart", Min: "viewer"},
	},
	Metrics:   map[string]string{"runs": "runs"},
	About:     []string{"A tenon is the end of a piece of wood that is cut to fit exactly one opening. Joints like that hold without glue, and you see at a glance how they were made.", "Office work is full of steps that fit together in the same way: a file is read, two lists are compared, a letter is written, somebody nods. Tenon lets you join these steps, look into every one of them, and leave to a language model only what needs one."},
	DocsIntro: "Start agents and read their results with a workspace key. Send signed events. Manage standard texts and holidays.",
}
