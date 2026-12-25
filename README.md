<p align="center"><img src="web/static/icon.svg" width="72" alt="Tenon logo"></p>
<h1 align="center">Tenon: AutoGPT alternative in Go</h1>
<p align="center">A self-hosted workbench for office agents. Join typed blocks for tables, texts, dates, people and language models, test them, release them, and look into every run.<br>Full source code: public site, user panel, team roles, billing, support desk and admin.</p>

![A finished run with its results, the drawing of the blocks and what one block received](docs/screenshots/run.jpg)

## What it does

You put blocks on a bench and draw wires between them. Each end of a wire has a kind: **text, number, yes or no, date, row, table** or **file**. If two ends do not fit, the wire is not made. The bench says why, and names the block that belongs in between.

> “File” gives a file, but “Table” of “Total” takes a table. Put “Read a table” between them.

The finished agent runs from a form, a list of rows, a schedule, a signed event or the API. Afterwards you open the run, choose a block in the drawing and read what came in and what went out.

- **41 blocks**: read, filter, join, group, sort and look up in tables; formulas with exact decimals; dates and working days with your own holidays; templates; conditions; loops with a limit; documents, tables and files as results
- **Model blocks** that ask for a text, for fixed fields or for one of your answers. An answer in the wrong form is asked for once more and then stops the run
- **One block that decides for itself**, only among the blocks that you offer it, with a limit on steps and money. Every choice is written down, also the refused ones
- **Ask a person**: the run stands still until the right person has answered, also over a restart
- **Whole lists**: up to 5,000 rows from a CSV file, each with its own run and result. Stop, go on, and repeat only the rows that failed
- **Tests before release**: a small example with expected results. A version is released only when all tests pass. Any good run can be kept as a test
- **Versions**: a run stays with the version it began with, whatever happens on the bench. Two versions can be compared in plain sentences
- **Limits for cost** per run, list and month, with an estimate before the start
- **Gallery, export and import**. An imported agent stays off until a manager has read what it can reach
- **Seven examples** to begin with, from supplier invoices to payment reminders

## Files as they really are

| What is in the file | What Tenon does |
| --- | --- |
| Commas, semicolons, tabs or vertical bars | Finds the separator, or takes the one you set |
| UTF-8, UTF-16 or Windows letters | Finds the character set |
| `1.234,50` or `1,234.50` | Reads the columns that you name, in the form that you choose |
| A line with a missing cell | Names the line and stops, puts it aside or fills it up, as you choose |
| Up to 100,000 rows in a table and 5 MB in a file | Works through them |
| `=SUM(A1)` in a cell | Is only text, and is made harmless when a CSV file is written |

## When something goes wrong

| What happened | What Tenon does |
| --- | --- |
| The server stops in the middle of a run | The run goes on after the restart. Finished blocks are not done again |
| A paid question or a request went out and no answer came | The run stops as “unsure” and waits for a person. It never sends again by itself |
| One row of a loop or list fails | The others go on. Only the failed row is repeated |
| A limit for cost is reached | The next question is not asked. The run can go on after the limit was raised |
| Two people change the same agent | The second change is refused, and the latest state is shown |

## What keeps it safe

- Texts, files, web pages and model answers are data. They cannot start a block, change the drawing or reach a secret
- Secrets are stored encrypted and belong to one host. A new address needs the secret again. They never appear in agents, runs, exports, errors or model questions
- Web pages are read only from the sites named in the block, and never from private addresses. Requests to other systems do not follow redirects
- Events are accepted only with a valid signature, for five minutes, and once per event name
- Runs of an agent can be private to the person who started them and to managers

## Screenshots

| The bench | A block that decides, step by step |
| --- | --- |
| ![Bench](docs/screenshots/bench.jpg) | ![Decisions](docs/screenshots/picks.jpg) |
| **A whole list** | **Questions for a person** |
| ![List](docs/screenshots/lst.jpg) | ![Questions](docs/screenshots/asks.jpg) |
| **A test** | **Versions** |
| ![Test](docs/screenshots/case.jpg) | ![Versions](docs/screenshots/vers.jpg) |
| **Triggers** | **Costs** |
| ![Triggers](docs/screenshots/trig.jpg) | ![Costs](docs/screenshots/costs.jpg) |
| **Agents** | **Public site** |
| ![Agents](docs/screenshots/agents.jpg) | ![Home](docs/screenshots/home.jpg) |
| **Billing** | **Administration** |
| ![Billing](docs/screenshots/billing.jpg) | ![Administration](docs/screenshots/admin.jpg) |

The bench works with the mouse and with the keyboard. The same agent can be read and changed as a list, which suits phones and needs no script:

<img src="docs/screenshots/phone.jpg" width="300" alt="An agent as a list on a phone">

## From a script

```bash
curl -X POST http://127.0.0.1:8080/api/v1/agents/1/runs \
  -H "Authorization: Bearer $API_KEY" \
  -H "Content-Type: application/json" \
  -d '{"inputs": {"Orders": {"name": "orders.csv", "text": "Order,Supplier,Agreed\nA-1,Marlow Timber,100\n"}, "Invoices": {"name": "invoices.csv", "text": "Invoice,Order,Amount\nMT-1,A-1,120\n"}}}'
```

The answer has the number of the run, and `/api/v1/runs/{number}` has its results. This example fits the first agent of the demo. The page `/docs` of your installation has more.


## Business features in every workspace

| Area | What is included |
| --- | --- |
| Public site | Home, features, pricing, about, FAQ, blog, contact, status, API docs, terms, privacy, sitemap |
| Accounts | Sign-up, sign-in, password reset, device list, rate limits |
| Teams | Several workspaces per user, email invitations, seat limits |
| Billing | Plans with enforced limits, invoices, manual payment approval, Stripe Checkout with signed webhooks |
| Support | Ticket threads between customers and staff |
| API | REST API, scoped keys (read-only or read and write), 120 requests a minute per key |
| Data | Search, filters and CSV export in every module |
| Administration | Users, workspaces, invoices, support desk, messages, blog, email log, audit log, settings |
| Live updates | Notifications over server-sent events |

## Roles

| Role | Access |
| --- | --- |
| Owner | Everything in the workspace, including plan and payments |
| Manager | Release and switch on agents, schedules, public forms and events, connections, limits, review of imported agents, all runs, team, API keys, model connection |
| Editor | Build and test agents, start runs and lists, answer questions, standard texts, holidays |
| Viewer | Look at agents, runs, results and costs |
| Support (platform) | Users and workspaces (read), tickets, contact messages |
| Administrator (platform) | The whole installation |

## Quick start

You need Go 1.27 or newer, or Docker.

```bash
git clone https://github.com/imranbru99/auto-gpt-alternative-source-code.git
cd auto-gpt-alternative-source-code
go run . -demo
```

Open http://127.0.0.1:8080 and sign in with `owner@demo.test` and `demo-pass-2026`. The same password works for `admin@`, `support@`, `manager@`, `editor@` and `viewer@demo.test`. The `-demo` flag is for local testing only.

### Production

```bash
cp .env.example .env
# set BASE_URL, ADMIN_EMAIL and ADMIN_PASSWORD in .env
docker compose up -d --build
```

Put a reverse proxy with HTTPS in front of port 8080 and set `TRUST_PROXY=true` in `.env`, so that limits count each visitor and not the proxy. The proxy has to add the visitor's address to `X-Forwarded-For`, and port 8080 should be reachable only through it. Back up the `data` volume: it holds the database and the encryption key.

## Connecting a language model

Only the blocks of the group “Model” need a language model. They work with any service that offers an OpenAI-compatible chat interface, including Ollama and similar programs on your own hardware. Without one, all other blocks work, and the bench names the blocks that would stop.

Tenon counts tokens and multiplies them with the price that you enter. It is an estimate for your limits, and the bill of the provider is what counts. Tests ran against a stand-in, not against a real model, so try how well yours answers.

Set it for the whole server with `LLM_BASE_URL`, `LLM_API_KEY` and `LLM_MODEL`, or per workspace under **Settings**. Keys are stored encrypted with AES-GCM.

To let workspaces use a model, a web page or another system on a private address, set `ALLOW_PRIVATE_NETWORK=true`. It is off by default so that users cannot reach your internal network.

## Technology

- Go with the standard library HTTP server, router and templates
- SQLite in WAL mode through a pure Go driver, so there is no CGO and no separate database
- Server-rendered pages with a small amount of plain JavaScript, no front-end build step
- One binary with every template and asset embedded
- PBKDF2 password hashing, cross-origin request protection, content security policy, private-address blocking for outgoing requests

```
main.go              start-up and shutdown
internal/platform    accounts, roles, billing, support, administration, module engine
internal/agent       model client and network safety
internal/flow        kinds, blocks, formulas, CSV, the engine that runs a drawing
internal/app         agents, queue, runs, lists, tests, versions, triggers, gallery
web                  templates, styles, scripts
```

Run the checks with `go vet ./... && go test ./...`.

## Known limits

- **Not tested against a real language model or any named outside service.** The tests use stand-ins made for the purpose. There are no ready connections to named services, only signed web requests.
- Files are CSV and plain text. Excel, Word, PDF and pictures cannot be read or written.
- Web pages are read as text without running their scripts, so pages that build themselves in the browser stay empty.
- An agent has up to 80 blocks. A loop cannot stand inside another loop, and one agent cannot start another.
- “Decide yourself” is one bounded block, not an agent that plans freely over days.
- When a service honors no repeat key, a request that a person sends again can arrive twice. Tenon asks first and says so.

- One server process per database. SQLite suits small and medium teams, not multi-server clusters.
- Paid plans last one month and are renewed by a new payment. There is no automatic card renewal.
- The Docker files are provided as a starting point and were not run in the release checks.
- Stripe and email need your own accounts and keys. Test them with your credentials before launch.
- The terms and privacy pages are templates and need legal review.

## License

[MIT](LICENSE)

Tenon is an independent project. It is not connected to AutoGPT or Significant Gravitas, and the name is used only to describe what kind of product this is an alternative to. No code, texts or images of AutoGPT were used, and its agent files cannot be imported.

## Contact

Built and maintained by **Imran Ahmed**. For custom development, installation, integrations or a tailored version of this project:

- Contact: https://imrandev.bd/contact
- Website: https://imrandev.bd
- GitHub: https://github.com/imranbru99
