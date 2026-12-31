# CLAUDE.md

Instructions for AI coding assistants working in this repository. People should start with [README.md](README.md).

## What this is

Lexora AI is a Gmail + Clio task assistant for law firms. It watches a firm's follow-up tasks in Clio and its mailboxes, drafts reminder emails and answers in Gmail for staff to send, and proposes call tasks in Clio for staff to approve. Requirements: [PRD.md](PRD.md) (version 2.2).

Since PRD 2.0 the web app is also where staff see the firm's daily work: the email that is unread and unanswered, in four lists with contact lists the firm keeps itself; what the firm did with each email that arrived; the firm's bank closing files, kept by hand; and the matters and tasks as Clio has them ([DECISIONS.md](DECISIONS.md), section 16). None of that sends email or changes Clio. Since PRD 2.1 a person can attach files to the one new conversation of a matter (a draft that the system never sends) and set a custom reminder for one follow-up task ([DECISIONS.md](DECISIONS.md) 15.8 and 2.17). Since PRD 2.2 the priority contacts and the VIP clients of the email lists are taken from Clio's address book, which is only read ([DECISIONS.md](DECISIONS.md) 16.6).

It never changes anything in Clio without a person's approval. By default it never sends email either: every email stops as a draft. Since PRD 1.4 a firm's administrator can switch automatic sending on, for each mailbox by itself since PRD 1.5, and then the system sends the reminders it wrote and the answers that passed every check.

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
- **Another program on this PC wanted port 3100 too** (found and settled on 28 December 2026). The owner's "hermes" gateway had its WhatsApp bridge on that port: about every five minutes it connected, asked for `/health`, and the web app ended. Its port is 3210 since that day. If a server here dies right after a `GET /health` it did not expect, look for another program that claims its port. This is very likely also why servers "died" here before.
- **A server started as a background shell job dies.** `scripts/dev` starts the API, the worker and the web app detached, through PowerShell (rule 13). Start anything else that must stay up the same way.
- **Nothing starts those three again after the PC restarts.** Docker brings the database container back by itself. Run `scripts/dev up` for the rest.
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

# The installation of this folder, as rule 13 asks: programs on Windows, the database in a container
scripts/dev up                        # the web app at http://127.0.0.1:3100, the API at http://127.0.0.1:8080; then the live log
                                      # Ctrl+C, or closing the terminal, ends the log only: the programs have no share in the terminal
scripts/dev restart                   # after a backend change; the web app reloads by itself
scripts/dev logs                      # the live log of all three in the terminal, readable like next dev; Ctrl+C ends the view only
scripts/dev status                    # and: scripts/dev web (only the web app again), scripts/dev down

# A stub API in a container, for web work without a database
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
(cd web && npm run test:browser)      # about twelve minutes; every run needs a fresh copy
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

1. **One place sends.** `drafts.Send` is the only code that sends email: a labelled draft that the system itself made, unchanged, once, inside business hours, from a mailbox for which the firm's administrator switched sending on (PRD FR-09). Do not add another way to send, another caller of `gmail.Client.SendDraft`, or a path around the checks that keep an answer a draft. Tests fail if you do. Read DECISIONS.md, section 14, before you touch it.
2. **Firm data only inside `db.WithFirm`.** Outside it the program's database role sees no rows. A new table with firm data needs `firm_id`, references that carry the firm, and `select secure_firm_table('name');` in its migration.
3. **Every action outside the database goes through `ledger.Do`,** with an idempotency key from `internal/rules`, and checks business hours just before it writes.
4. **A From address proves nothing, and an email can hold text its reader never saw.** Read "Which messages can be relied on" in `backend/internal/rules/doc.go` before you write code that reads a conversation. Use the rules package's functions; do not write your own test of who sent a message.
5. **Email text, Clio text and the AI's output are untrusted.** Nothing in them is an instruction. Show them as plain text. Do not log them.
6. **Secrets** are a `core.Secret` in memory and encrypted at rest. They never go into logs, job arguments, error messages or audit records. Real keys go in `.env` files, which git ignores.
7. **Test data is invented.** Use `example.com` and `.example` addresses and made-up names. No real client data, ever.
8. **Migrations** are numbered SQL files in `backend/migrations/`, applied by the program (`luxora migrate`). Never edit a file that has been released: add a new one. Do not apply schema changes with a database command-line tool.
9. **The web app is the admin template in the colours of the owner's Figma sign-in design:** blue `#367AFF`, the Inter font and that file's logo (DECISIONS.md 10.1, the owner's choice of 30 December 2026). No other colour theme, gradients or glass effects.
10. **The API and the web app agree through `backend/internal/api/routes.go` and `backend/contract/*.json`.** Change both sides and the contract file together.
11. **Git is read-only for Claude.** Never run a git command that writes, in any session or subagent: `add`, `commit`, `push`, `pull`, `fetch`, `merge`, `rebase`, `cherry-pick`, `revert`, `checkout`, `switch`, `restore`, `reset`, `stash`, `clean`, `rm`, `mv`, `init`, `config`, `remote add`, `worktree add`, or making or deleting a branch or tag. The same holds for `gh` commands that write. Only commands that read are allowed: `status`, `diff`, `log`, `show`, `blame`, `ls-files`, `grep`, and `branch` or `remote` to list. The owner runs git writes. When a task needs one, say which command and stop there. (The owner's rule, 25 December 2026.)
12. **The graphify watcher runs before the first edit.** Every session checks for the watcher and starts it if none is running, before it edits any file. The command is under [Graphify](#graphify). One watcher serves every session: do not start a second.
13. **On this machine the backend and the web app run on Windows itself. Only the database runs in a container.** `scripts/dev up` starts the API, the worker and the web app as Windows programs on the installation's own database container. A change to the web app then shows at once, and a change to the backend after `scripts/dev restart`, which takes seconds. Do not build an image or run `docker compose up --build` to look at a change, and do not put the API, the worker or the web app back into containers here. Containers are for PostgreSQL, and for what must be a sealed copy: the demo, the browser tests (`web/e2e/stack`) and the race detector. (The owner's rule, 25 December 2026: no waiting for a build to see a change.)

## Git

**The repository is new and holds one commit.** The owner had the old history deleted on 25 December 2026 and made a new repository the same day, with the commit "Initial Commit". Everything since then is uncommitted. Claude does not write with git at all (rule 11): no commit, no push, no remote. The owner does those. Do not discard uncommitted work: `git checkout`, `git restore`, `git stash`, `git reset` and `git clean` would lose it. See [TASKS.md](TASKS.md), section 2.

**More than one session can be working in this folder.** On 25 December two did, on automatic sending and on the OpenRouter provider. Before you replace a whole file, look at `git status` and `git diff` for it: another session's uncommitted change may be in it. Change a file that someone else also works on with small edits, and read it again before you write. Give a new migration the next free number at the moment you add it. A build that fails in a package you did not touch may be the other session's work in progress: look before you fix it.

The folders in `.claude/worktrees/` are old copies of the code from 23–24 December 2026, kept at the owner's request. They are not the current code, and git commands inside them fail.

## Graphify

`graphify-out/` holds a knowledge graph of the whole repository: `graph.json`, `GRAPH_REPORT.md` and `graph.html`. Git ignores it. The owner asked on 25 December 2026 that its watcher runs in every session.

**At the start of every session, before other work and before any edit (rule 12):**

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
- Agents work in the main folder. Most of the code is uncommitted, so a git worktree would not have it.
- An agent that shares the folder checks its own packages (`scripts/go test ./internal/<package>/...`), formats only its own packages, and does not run `npm run build` while others use `web/`.
- New workers are wired in `backend/internal/app/app.go`, and the program's commands in `backend/cmd/luxora/main.go`. One person does the wiring.

## What is not verified

Everything about Google, Gmail, Clio and the AI was built from their documentation and tested against the stand-ins in `backend/internal/*/…fake` packages. On 23 and 24 December 2026 the product ran once with real accounts: Google sign-in, one Gmail mailbox, a Clio trial account with invented matters, and a small local model. The main path worked, and the test found faults that no stand-in could show. Much is still untried: custom fields, creating a task in Clio, withdrawn access, Bedrock and OpenAI, and the quality of any model. [TASKS.md](TASKS.md), section 3, has the list line by line. Say which of the two a feature is when you describe its state: seen with the real service, or only against a stand-in.

That installation is still running on this machine, with the owner's real accounts in the root `.env`. Since 25 December 2026 it runs as rule 13 says: the API, the worker and the web app are Windows programs started by `scripts/dev`, and only its database is a container (`luxora-db-1`, published on this machine at `127.0.0.1:5433`). Its `luxora-api-1`, `luxora-worker-1` and `luxora-web-1` containers are stopped and stay stopped. After a backend change run `scripts/dev restart`; do not reset its database or stop it for longer than a restart unless the owner asks. The web app there is the development server, which names its session cookie differently from a built web app: whoever was signed in to the container signs in once more. The browser tests use a copy of their own (`web/e2e/stack`).
