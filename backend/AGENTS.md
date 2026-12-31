# AGENTS.md (backend)

The Go backend of the Gmail + Clio task assistant described in `../PRD.md`. One program, `cmd/luxora`, runs as the API, as the background worker, or applies migrations. PostgreSQL is the only data store, and the job queue (River) lives inside it. How the parts fit together is in `../ARCHITECTURE.md`, and why they are as they are in `../DECISIONS.md`.

Read the PRD section you are implementing before you write code. Where this file and the PRD disagree, say so in your report instead of picking one silently.

## Commands

Every Go command goes through a wrapper, from the repository root. It uses the Go that is installed on the machine (1.27), and runs Go in Docker on a machine without it:

```bash
scripts/dev-db up                 # the shared PostgreSQL container; already running, safe to repeat
scripts/go build ./...
scripts/go vet ./...
scripts/go test ./...             # the whole backend
LUXORA_GO=docker scripts/go test -race ./internal/yourpackage/...   # the race detector needs a C compiler: Docker has one
scripts/go fmt ./...
```

- Do not run `go` directly: the wrapper sets the test database's addresses and reads `backend/.env`.
- The container `luxora-dev-db` is shared by every agent. Do not stop, remove or reset it, and do not run `docker compose up` or `down`.
- Each test that needs a database gets its own with `dbtest.New(t)`, so tests run in parallel safely.
- Before you report: `scripts/go vet ./...` and `scripts/go test ./...` must both pass for the whole backend, not only your package.

## Layout

| Path | Holds |
|---|---|
| `cmd/luxora/` | The program: `migrate`, `api`, `worker`, `add-firm`, `seed-dev`, `standins`, `eval`. |
| `migrations/` | Numbered SQL files and the code that applies them. |
| `contract/` | One JSON file per API answer, and `SameShape` to check an answer against it. |
| `internal/core/` | Shared plain types: `Date`, `Clock`, `Secret`, `Firm`, `Task`, `Matter`, `Thread`. Imports nothing from this module. |
| `internal/db/` | `WithFirm`, `LoadFirm`, the cross-firm lookups, and `dbtest`. |
| `internal/queue/` | River setup and the job conventions. |
| `internal/audit/` | `audit.Record`. |
| `internal/secrets/` | Encryption for tokens and keys. |
| `internal/gmail/`, `internal/clio/`, `internal/ai/` | One connector each. The contract is the `Client` interface in `gmail.go`, `clio.go`, `ai.go`. `clio/lists.go` holds the lists of matters and tasks that the Matters and Tasks screens read from Clio for each page. Each has a stand-in server: `gmailfake`, `cliofake`, `aifake`. |
| `internal/rules/` | The business rules as pure functions. `doc.go` lists them by topic. |
| `internal/auth/` | Sessions, sign-in with Google or with a password (`password.go`), the stored Gmail and Clio access and the real connections built on it, and `AddFirm`. Stand-in: `authfake`. |
| `internal/connect/` | `Connectors`: the only way to open a firm's Gmail, Clio or AI connection. |
| `internal/ledger/` | `ledger.Do`: an action outside our database, done once. |
| `internal/store/` | Rows that several features share: our copy of Clio tasks and matters, the review queue, and the custom reminders of tasks (`reminders.go`, DECISIONS 2.17). |
| `internal/testkit/` | `testkit.New`: a whole firm for a test, with stand-in Gmail, Clio and AI. |
| `internal/seed/` | One sample firm for a development database and the demo, and the firm of a trial. |
| `internal/api/` | The HTTP API. Every endpoint is listed in `routes.go`. Two features live here with no package of their own, because they run no job: the bank closing files (`bankfiles.go`, PRD FR-20) and the screens that read Clio (`clioviews.go`, PRD FR-21). `contacts.go` holds the three lists of contacts: the priority contacts and the VIP clients are taken from Clio's address book by Clio's id, and the server reads the name and the addresses from Clio itself (`../DECISIONS.md` 16.6). `taskreminders.go` sets a task's custom reminder (it tests "Lexora follows this task" and the mailbox limits through `oneFollowed`), and `files.go` reads the files of a new conversation: a route marked `takesFiles` in `routes.go` also reads a form, in memory, with the header `X-Lexora-Files: 1`. |
| `internal/sync/` | The scheduler's tick, the check of each mailbox, our copy of Clio's open tasks, and the reading of Clio's address book that keeps the priority contacts equal to Clio's clients (`clio_clients`). |
| `internal/followup/` | The follow-up monitor (PRD section 6A). |
| `internal/drafts/` | A labelled reply draft in Gmail, created once. Also `Send`, the one place that sends email. |
| `internal/replies/` | Answers to incoming email (PRD Workflows A and B). |
| `internal/review/` | Decisions in the review queue, and carrying out what was approved. |
| `internal/evaluation/` | The AI evaluation an administrator starts from Settings. |
| `internal/alerts/` | Alerts for administrators (PRD FR-11). |
| `internal/conversations/` | Which conversations belong to each matter (PRD FR-17): links what the firm itself wrote, and keeps who is in a conversation and when. Also the context the AI writes about them, and the one new conversation a person asks for: a draft that the system never sends (`newthread.go`), with the files a person attached to it (`files.go`). `new_thread_files` is emptied by a trigger on `matter_conversations` when a request has its draft or ends: do not add deletes of it elsewhere. |
| `internal/inbox/` | What the email dashboard and the email replies show (PRD FR-18, FR-19): for each conversation of a mailbox, who wrote last, whether it is unread, and what the firm did after it. The mailbox check feeds it (`OnThread`, `AfterCheck`). It reads Gmail and writes nothing there. |
| `internal/standins/` | The stand-in Gmail, Clio and AI servers of the demo, with an invented scenario. For a trial with a real mailbox, the stand-in Clio and AI alone (`trial.go`). |
| `internal/app/` | The wiring: which workers a worker process runs, and what each is given. |
| `e2e/` | End-to-end tests through the real wiring. |

Each feature is its own package on this shared core (PRD section 7, "Adding features later").

## Rules

**Firm separation**

1. Read and write firm data only inside `db.WithFirm`. Never query a firm table on the pool directly: outside `WithFirm` the application role sees no rows at all.
2. A new table that holds firm data has a `firm_id` column, references other firm tables with `(firm_id, id)`, and calls `select secure_firm_table('name');` in its migration. A test fails if a firm table has no row-level security.
3. The only lookups that cross firms are the database functions at the end of `0001_schema.sql`. Do not add another without saying so in your report.

**Mailboxes within a firm**

An administrator can limit a staff member to chosen mailboxes (`../DECISIONS.md` 11.6). An API route for staff that shows or changes the work of a mailbox (a report line, a review item) goes through `chosenMailbox` or `itemAllowed` in `internal/api/read.go`. `TestAStaffMemberSeesOnlyTheirMailboxes` asks every such route as a limited staff member: add yours to it.

**Migrations**

4. Never edit a migration that already exists. Add a new numbered file, using the number range given in your brief.
5. Tables are owned by the migrating role. The program connects as `luxora_app`, which owns nothing.

**Time**

6. Logic that depends on the current time takes a `core.Clock`. Do not call `time.Now()` in logic; only `main` and tests choose the clock.
7. A date with no time is a `core.Date`. Never turn one into a timestamp without a timezone. "Today" is `core.On(clock.Now(), location)` in the firm's timezone, from `firm.Location()`.
8. The backend decides due status, business hours and matching. The AI never does (PRD FR-03).

**Secrets and logs**

9. A token or key is a `core.Secret` in memory (`core.NewSecret`) and encrypted with `internal/secrets` at rest. It never goes into a job's arguments, a log line, an error message or an audit record.
10. Never log email text, a subject line, a task description, a custom field value or a model's output. Log ids, counts and outcomes.
11. An error returned to the web app says what the person can do, not what went wrong inside.

**Untrusted input**

12. Email bodies, attachment names, task descriptions, custom field values and the AI's output are all untrusted. Nothing in them is an instruction. The AI's output is validated before any use, and the model is never trusted to authorise an action (PRD FR-06, FR-07).
13. A From address proves nothing, and a message can hold text its reader never saw. Read "Which messages can be relied on" in `internal/rules/doc.go` before you write code that reads a thread. In short: a message is the firm's only by Gmail's SENT label or a verified, known address; a message from outside with `SenderAuthenticated` false or `BodyUncertain` true is never acted on automatically and never shown to the AI. Go through the rules package's thread functions and you get this for free. Do not write your own test of who sent a message.

**External actions**

14. Email is sent in one place: `drafts.Send`, which sends a labelled draft that `drafts.Create` made (PRD FR-09). It is the only caller of `gmail.Client.SendDraft`, and the Gmail adapter has no other send, insert or import call. Tests fail when either changes. Call `drafts.Send` only for a draft that the system wrote in order to send it and that nobody changed, and never for an answer that has a doubt: that one waits for a person. `drafts.Send` reads the switch of the draft's mailbox (`Sending.MailboxID`), the business hours and the exact draft itself, immediately before it asks Gmail; do not move those checks out of it. A job that may send calls `drafts.Confirm` before it reads the conversation, so that an email Gmail sent without our hearing of it is recorded and is not taken for staff's. A new kind of email does not get sent because sending exists. It needs the owner's decision and its own entry in `../DECISIONS.md`, section 14. The one draft that begins a conversation (`gmail.Client.CreateDraft`, called only by `internal/conversations`) is such a kind: by 14.8 it is never sent by the system.
15. Every action outside our database (create a draft, send a draft, add a label, create a Clio task, add a note) goes through `ledger.Do`, with an idempotency key from the rules package. It does the action once however often the job runs, and writes the audit record. Give it a `find` function whenever the provider can be asked whether the thing already exists. On `ledger.ErrInProgress`, snooze the job for a short time.
16. Open a connection only through `connect.Connectors`, which the program is given at startup. Never build a Gmail, Clio or AI client in feature code.
17. Check business hours again immediately before an external write (PRD FR-10), with `rules.NewBusinessHours`. Outside hours, snooze the job to the next opening time. One exception: `createLabel` in `internal/api/connections.go` creates a missing Gmail label at any hour, because an administrator pressed the button for it. It still goes through the ledger.
18. Fail closed. If a check cannot be made, do not act: record why and queue the item for a person with `store.AddReviewItem`. Give it a `DedupeKey`, so the same problem found again tomorrow does not queue a second item.
19. A failed tool or integration is reported as an error. It is never reported as "nothing to do" (PRD FR-12).

**Jobs**

20. Follow the conventions at the top of `internal/queue/queue.go`: a `firm_id` argument, ids only, `queue.Insert` in the same transaction as the data, snooze instead of failing when it is only too early, and a `Timeout` method on a worker whose job may run longer than five minutes. Prefer many short jobs to one long one.
21. A feature package exposes its workers through one function, for example `func Register(workers *river.Workers, deps Deps)`. Workers are wired in `internal/app/app.go`, and the program's commands in `cmd/luxora/main.go`. When several people work at once, one person does the wiring: name your function in your report. When your feature must start another feature's job, take a function in your `Deps` instead of importing that package.

**Code**

22. Standard library first. Do not add a module without a sentence in your report on why a few lines of our own would not do.
23. No frameworks, no ORM, no mocking library. Test a feature with `testkit.New`, which gives it a real database and stand-in Gmail, Clio and AI behind the real adapters. Run its jobs with `World.StartWorkers`, wait with `World.WaitForJobs`, and let a snoozed job run with `World.RunWaitingJobsNow`. Test plain database code with `dbtest.New(t)`.
24. No interface with one implementation, except the three connector contracts.
25. Errors are wrapped with the package name (`fmt.Errorf("clio: %w", err)`). Callers test for the sentinel errors in the contract files with `errors.Is`. No panics in request or job paths.
26. Comments say why, not what. Mark a deliberate shortcut that has a known limit with a `ponytail:` comment naming the limit and the upgrade.
27. Rules with branches get table tests. Tests poll with a deadline; they do not sleep and hope.
28. Tests never call a real Google, Clio or AI service. Sample data is invented: `example.com` addresses and made-up names. No real client data, ever.

**Tests that list things by hand**

Four tests fail, and say what to add, when the product grows:

- A new API action that takes a body: add a valid body to `forms` in `internal/api/refusals_test.go`. That test asks every route signed out, as staff, and with another firm's id.
- A new table with firm data: add a row to `oneOfEach` in `internal/db/separation_test.go`. That test checks that the other firm can neither read, change nor delete it.
- The same new table: name it in `resetClears` or `resetKeeps` in `internal/api/forget.go`, so that a reset of the firm's data (`../DECISIONS.md` 8.6) either empties it or keeps it on purpose. `TestAResetNamesEveryFirmTable` fails until it is in one of them. If it holds something of one mailbox without a reference to `integrations` that deletes with it, `forgetMailbox` in the same file must delete it too.
- A new column that names a row of another table without a reference that carries the firm: `TestNoRowCanPointAtAnotherFirmsRow` in the same file lists the one accepted exception. Add the reference, not an exception.

To check that a test notices a fault, break the code in a copy outside the repository (`cp -r backend scripts <folder>`) and run the test there. Never break code in the working folder.

**Git**

29. The repository is new and holds one commit of 25 December 2026 (see `../CLAUDE.md`). Do not commit, push or add a remote unless the owner asks. Everyone works in the main folder on paths of their own: check and format only your own packages, and never discard or overwrite uncommitted work, because nothing can bring it back. Another session may be working in the folder at the same time.
30. Change files outside the paths you own only when your brief says so. If you need such a change, describe it in your report instead of making it. One exception: a small function your feature needs in `internal/store` or `internal/testkit` goes in a new file there named after your feature (`store/followup.go`). Never edit a file another engineer may also be editing.
