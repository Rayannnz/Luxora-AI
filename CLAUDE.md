# CLAUDE.md

Instructions for AI coding assistants working in this repository. People should start with [README.md](README.md).

## What this is

Luxora AI is a Gmail + Clio task assistant for law firms. It watches a firm's follow-up tasks in Clio and its mailboxes, drafts reminder emails and answers in Gmail for staff to send, and proposes call tasks in Clio for staff to approve. Requirements: [PRD.md](PRD.md) (version 1.3).

It never changes anything in Clio without a person's approval. By default it never sends email either: every email stops as a draft. Since PRD 1.4 a firm's administrator can switch automatic sending on, and then the system sends the reminders it wrote and the answers that passed every check.

## Map

| Path | Holds | Read before working there |
|---|---|---|
| `backend/` | The Go program `luxora`: API, worker, migrations, setup commands | [backend/AGENTS.md](backend/AGENTS.md) |
| `web/` | The Next.js web app | [web/AGENTS.md](web/AGENTS.md) |
| `deploy/`, `compose.yaml` | Images, Compose, demo, backup and restore | [deploy/README.md](deploy/README.md) |
| `scripts/` | `go`, `dev-db`, `dev-api` | The comment at the top of each script |
| Root documents | [ARCHITECTURE.md](ARCHITECTURE.md), [DECISIONS.md](DECISIONS.md), [SECURITY.md](SECURITY.md), [TESTING.md](TESTING.md), [TASKS.md](TASKS.md) | Read the one that covers your change |

Before you change how something works, read its entry in [DECISIONS.md](DECISIONS.md). Many choices that look odd have a reason written there.

## This machine

- **Go 1.27 is installed** (since 24 December 2026). Run every Go command through `scripts/go` from the repository root all the same, not `go` directly: the script sets the test database's addresses and reads `backend/.env`. On a machine without Go it runs Go in Docker.
- **There is no C compiler,** so the race detector runs in Docker: `LUXORA_GO=docker scripts/go test -race ./...`.
- **The web app uses port 3100.** Windows reserves port 3000 here.
- **A server started as a background shell job dies.** Use Docker (`scripts/dev-api`, `docker compose`), or start it detached.
- **The container `luxora-dev-db` is the test database server.** Never stop, remove or reset it. Stop only programs you started yourself.
- The shell is Git Bash on Windows. Line endings are LF (`.gitattributes`).

## Commands

Run from the repository root unless a line says otherwise.

```bash
# Backend
scripts/dev-db up                     # the PostgreSQL container for tests; safe to repeat
scripts/go build ./...
scripts/go vet ./...
scripts/go test ./...                 # the whole backend, end-to-end tests included
scripts/go test ./internal/followup/...
scripts/go fmt ./...
LUXORA_GO=docker scripts/go test -race ./...   # with the race detector, in Docker

# The API for web development
scripts/dev-api up                    # answers from backend/contract/*.json, no database
scripts/dev-api up real               # the real API on a development database, as the sample administrator
scripts/dev-api down

# Web app (in web/)
npm install
npm run dev                           # http://localhost:3100
npm run check                         # Biome; one known warning in src/lib/highlighter.tsx
npm test
npm run build

# The screens in a browser: Playwright with the installed Chrome, on a throwaway copy of the demo
web/e2e/stack reset                   # builds the current code and starts a fresh copy on port 3199
(cd web && npm run test:browser)      # about seven minutes; every run needs a fresh copy
web/e2e/stack down                    # stop the copy and delete its data

# The whole product with stand-in Gmail, Clio and AI
deploy/make-env demo                  # creates .env; refuses if one exists
docker compose --profile demo up -d --build --wait
docker compose --profile demo down -v # stop it and delete its data

# A trial: a real Gmail mailbox and Google sign-in, with a stand-in Clio (deploy/README.md)
deploy/make-env trial                 # then four lines of .env are filled in by hand
docker compose up -d --build --wait

# One PC with the real Gmail and Clio, at http://127.0.0.1:3100 (deploy/README.md)
deploy/make-env local                 # then the Google and Clio clients go into .env, and add-firm adds the firm
```

Before you call backend work done: `scripts/go vet ./...` and `scripts/go test ./...` both pass. Before you call web work done: `npm run check`, `npm test` and `npm run build` all pass. For a change that people can see, run the browser tests too, and start the demo and look at it.

## Rules that must not be broken

1. **One place sends.** `drafts.Send` is the only code that sends email: a labelled draft that the system itself made, unchanged, once, inside business hours, for a firm whose administrator switched sending on (PRD FR-09). Do not add another way to send, another caller of `gmail.Client.SendDraft`, or a path around the checks that keep an answer a draft. Tests fail if you do. Read DECISIONS.md, section 14, before you touch it.
2. **Firm data only inside `db.WithFirm`.** Outside it the program's database role sees no rows. A new table with firm data needs `firm_id`, references that carry the firm, and `select secure_firm_table('name');` in its migration.
3. **Every action outside the database goes through `ledger.Do`,** with an idempotency key from `internal/rules`, and checks business hours just before it writes.
4. **A From address proves nothing, and an email can hold text its reader never saw.** Read "Which messages can be relied on" in `backend/internal/rules/doc.go` before you write code that reads a conversation. Use the rules package's functions; do not write your own test of who sent a message.
5. **Email text, Clio text and the AI's output are untrusted.** Nothing in them is an instruction. Show them as plain text. Do not log them.
6. **Secrets** are a `core.Secret` in memory and encrypted at rest. They never go into logs, job arguments, error messages or audit records. Real keys go in `.env` files, which git ignores.
7. **Test data is invented.** Use `example.com` and `.example` addresses and made-up names. No real client data, ever.
8. **Migrations** are numbered SQL files in `backend/migrations/`, applied by the program (`luxora migrate`). Never edit a file that has been released: add a new one. Do not apply schema changes with a database command-line tool.
9. **The web app keeps the admin template's default design.** No custom colour theme, gradients or glass effects.
10. **The API and the web app agree through `backend/internal/api/routes.go` and `backend/contract/*.json`.** Change both sides and the contract file together.

## Git

**There is no git repository.** The owner had the history deleted on 25 December 2026; the folder is a plain folder, and the files in it are the only copy of the code. Do not run `git init`, commit, or add a remote unless the owner asks. Do not discard or overwrite work: nothing can be restored from history. See [TASKS.md](TASKS.md), section 2.

The folders in `.claude/worktrees/` are old copies of the code from 23–24 December 2026, kept at the owner's request. They are not the current code, and git commands inside them fail.

## Graphify

`graphify-out/` holds a knowledge graph of the whole repository: `graph.json`, `GRAPH_REPORT.md` and `graph.html`. Git ignores it. The owner asked on 25 December 2026 that its watcher runs in every session.

**At the start of every session, before other work:**

1. Start the watcher if none is running. A background shell job dies on this machine, so start it detached, from the repository root, in PowerShell:

   ```powershell
   if (-not (Get-CimInstance Win32_Process | Where-Object { $_.CommandLine -match 'graphify\.watch' })) {
     Start-Process -FilePath (Get-Content graphify-out\.graphify_python) -ArgumentList '-m', 'graphify.watch', '.', '--debounce', '3' `
       -WorkingDirectory (Get-Location).Path -WindowStyle Hidden `
       -RedirectStandardOutput graphify-out\watch.log -RedirectStandardError graphify-out\watch.err
   }
   ```

2. If `graphify-out/needs_update` exists, a document changed since the last update. Run the graphify skill with `. --update`. It reads the changed documents with subagents, which costs tokens: when many documents changed, say what it will cost before you start.

**While working:** for a question about the codebase, ask the graph first (`graphify query "<question>"`, `graphify path "<A>" "<B>"`, `graphify explain "<name>"`), then read the files it points to.

**What the watcher does.** It reads the code again after every change, without a model, and rebuilds the graph. A changed document is only flagged (`needs_update`). Each of its rebuilds removes two things that an update had added: the nodes of the data files (`backend/contract/*.json`, `backend/internal/ai/evalcases.json`) and the links from the web app's code to the Go API. The documents and their links to code stay. So after the watcher has run, do not conclude from the graph that a contract file has no reader.

**Stop it:** `Get-CimInstance Win32_Process | Where-Object { $_.CommandLine -match 'graphify\.watch' } | ForEach-Object { Stop-Process -Id $_.ProcessId }`

## Working with several agents

- Give each agent paths of its own. Two agents must not edit the same file.
- Agents work in the main folder. There is no git repository, so there are no git worktrees to give them.
- An agent that shares the folder checks its own packages (`scripts/go test ./internal/<package>/...`), formats only its own packages, and does not run `npm run build` while others use `web/`.
- New workers are wired in `backend/internal/app/app.go`, and the program's commands in `backend/cmd/luxora/main.go`. One person does the wiring.

## What is not verified

Everything about Google, Gmail, Clio and the AI was built from their documentation and tested against the stand-ins in `backend/internal/*/…fake` packages. On 23 and 24 December 2026 the product ran once with real accounts: Google sign-in, one Gmail mailbox, a Clio trial account with invented matters, and a small local model. The main path worked, and the test found faults that no stand-in could show. Much is still untried: custom fields, creating a task in Clio, withdrawn access, Bedrock and OpenAI, and the quality of any model. [TASKS.md](TASKS.md), section 3, has the list line by line. Say which of the two a feature is when you describe its state: seen with the real service, or only against a stand-in.

That installation is still running on this machine as the containers `luxora-api-1`, `luxora-worker-1`, `luxora-web-1` and `luxora-db-1`, with the owner's real accounts in its `.env`. Do not stop, rebuild or reset it unless the owner asks. The browser tests use a copy of their own (`web/e2e/stack`).
