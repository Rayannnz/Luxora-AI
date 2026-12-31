# Lexora AI

Lexora AI is an assistant for law firms that use Gmail and Clio. It watches the firm's follow-up tasks in Clio and drafts a reminder when someone has not answered. It also drafts answers to incoming email, and it asks a person when it is not sure.

**What it never does:**

- It never sends email unless a firm's administrator switched that on. By default it only creates drafts in Gmail, and staff read each draft and send it themselves. With sending switched on for a mailbox, on the Connections screen, it sends the reminders it wrote and the answers that passed every check; an answer with a doubt still waits for a person.
- It never changes anything in Clio without a person's approval. Today the only change it can make is to create a task.

## State of the build

The product is built. It has not been used with a real account yet.

**These parts work from end to end against stand-ins.** A stand-in is a small server of our own that answers like Gmail, Clio or the AI.

- The follow-up monitor: reminder drafts, replies, call tasks for approval, and the daily report.
- Answers to incoming email, with a review queue for unclear cases.
- The web app: daily report, review, conversations, connections, settings, users, audit log and failed jobs.
- Since version 2.0 of the requirements, the firm's daily work in the same web app: a dashboard of the email that is unread and unanswered, with lists of priority contacts and VIP clients that are taken from Clio's address book, and lead sources; what the firm did with each email that arrived; the firm's bank closing files; and the matters and tasks as Clio has them.
- Sign-in with Google or with a password, and connecting Gmail and Clio.
- Alerts. Many firms in one installation, each kept apart.

**These parts wait for real accounts:**

| Needed | For |
|---|---|
| A Google Cloud OAuth client | Sign-in and the Gmail connection. Without it nobody can sign in to a real installation. |
| A Clio developer application | The Clio connection. |
| An AI provider: a local model with Ollama, AWS Bedrock, OpenAI or OpenRouter | Judging replies and writing the sentences in the drafts. |

The real services may answer differently from the stand-ins. A first test with real accounts was done on 23 and 24 December 2026: sign-in, a Gmail mailbox, a Clio trial account and a local model. The main path worked, and the test found faults that the stand-ins could not show. Much is still untried, so test with real accounts before a firm relies on the product. [`TASKS.md`](TASKS.md), section 3, lists what was seen to work and what is left.

[`deploy/README.md`](deploy/README.md) has the two ways to do such a test: "A trial with a real Gmail mailbox", in which Clio stays a stand-in, and "With the real Clio too".

## See it working

The demo shows the whole product with an invented firm. It needs no account. You need Docker with Compose 2.24 or later, about 4 GB of disk, and internet access for the first build. The first build takes extra time.

Run these commands in the folder that holds `compose.yaml`. On Windows, use Git Bash.

```bash
deploy/make-env demo
docker compose --profile demo up -d --build --wait
```

The first command creates a file named `.env`. If that file already exists, the command stops and changes nothing.

Open http://localhost:3100. Everyone who opens the demo is its administrator, without signing in. Within a minute you can see:

1. **Dashboard,** the first screen: two emails that nobody has read or answered, one of a VIP client and one from the address new client inquiries come from. They are listed for a day.
2. **Matters** and **Tasks:** the demo's seven matters and their tasks, read from the stand-in Clio. Beside a follow-up task that the monitor follows, **Set reminder** holds the everyday reminders back until a day you choose, by date or as a number of days. **Bank Closing Status** is empty until you add a file; it is shown a little bigger than the other screens, as the firm asked.

Under **Automation** in the menu:

1. **Daily report:** one reminder was drafted, one reply was received, and one call task was proposed. The report also shows the cases that were left out or need a person.
2. **Review:** a proposed call task for Helen Brandt. Approve it, and the task is created in the stand-in Clio. The daily report then shows it as created.
3. **Audit log:** what the product did, step by step.

Now let an email arrive. This command makes one of the attorneys answer:

```bash
docker compose --profile demo exec standins wget -qO- --post-data='' http://127.0.0.1:8080/demo/reply
```

Within a few minutes, the reminder draft is taken back. The daily report shows the answer under **Responses received**. The product also drafts a reply to it.

An email leaves the **Dashboard** when somebody reads or answers it. This command is a person opening the website's enquiry in Gmail; within a minute the Dashboard lists one email, not two:

```bash
docker compose --profile demo exec standins wget -qO- --post-data='' http://127.0.0.1:8080/demo/read-enquiry
```

**Conversations** lists the Ibarra sale, which has three conversations with the same attorney. Open it, have the AI write the context, and start one new conversation, with files attached if you like (up to 10, 20 MB in all): the product creates a draft in the stand-in Gmail and sends nothing. This command is a person pressing Send on that draft in Gmail:

```bash
docker compose --profile demo exec standins wget -qO- --post-data='' http://127.0.0.1:8080/demo/send-new-conversation
```

Within two minutes the matter says **Consolidation completed**.

The Connections page cannot connect anything in the demo, because its Gmail and Clio are stand-ins. A real mailbox is connected in the trial that [`deploy/README.md`](deploy/README.md) describes.

Stop the demo and delete its data:

```bash
docker compose --profile demo down -v
rm .env      # only if this .env was made for the demo
```

[`deploy/README.md`](deploy/README.md) says more about the demo. It also explains how to install the product for a firm.

## Work on it

**Install:** Docker, Node.js (the web app's image uses version 24) and, on Windows, Git Bash. Go 1.27 is optional: `scripts/go` uses it when it is installed, and runs Go in Docker when it is not.

**Test the backend,** from the repository root:

```bash
scripts/dev-db up            # the database for tests; safe to repeat
scripts/go vet ./...
scripts/go test ./...
```

**Check the web app:**

```bash
cd web
npm install
npm run check                # lint and format
npm test
npm run build
```

**Test the screens in a browser,** from the repository root. Chrome must be installed. The tests use a throwaway copy of the demo on port 3199:

```bash
web/e2e/stack reset          # builds the current code and starts a fresh copy
(cd web && npm run test:browser)
web/e2e/stack down
```

[`TESTING.md`](TESTING.md) says what the tests cover, what they do not, and how it was checked that they notice a fault.

**Run the API and the web app for development:**

```bash
scripts/dev-db up
scripts/dev-api up real      # the API on http://localhost:8080, with a sample firm
cd web
npm install
npm run dev                  # the web app on http://localhost:3100
```

- `scripts/dev-api up`, without `real`, starts a simpler API. It answers with fixed sample data and saves nothing.
- `scripts/dev-api` starts no worker and no stand-ins. To see background work, use the demo.
- The demo and `npm run dev` both use port 3100. Run one at a time.
- Stop the API with `scripts/dev-api down`.

Read [`backend/AGENTS.md`](backend/AGENTS.md) or [`web/AGENTS.md`](web/AGENTS.md) before you change code.

## Where things are

| Folder or file | Holds |
|---|---|
| [`backend/`](backend/) | The Go program: the API, the background worker and the database schema. |
| [`web/`](web/) | The web app, in Next.js. |
| [`deploy/`](deploy/) | Settings, backups and the installation guide. |
| [`scripts/`](scripts/) | Helpers for development. |
| [`compose.yaml`](compose.yaml) | The containers of an installation. |
| [`.env.example`](.env.example) | Every setting, with an explanation. |

## The other documents

| Document | Says |
|---|---|
| [`PRD.md`](PRD.md) | What the product must do. |
| [`ARCHITECTURE.md`](ARCHITECTURE.md) | How it is built. Start here to change the code. |
| [`DECISIONS.md`](DECISIONS.md) | Why things are as they are. |
| [`SECURITY.md`](SECURITY.md) | How data and access are protected. |
| [`TESTING.md`](TESTING.md) | How it is tested. |
| [`TASKS.md`](TASKS.md) | What is done and what is left. |
| [`CLAUDE.md`](CLAUDE.md) | Instructions for AI coding assistants. |
| [`deploy/README.md`](deploy/README.md) | How to install and run it. |
| [`backend/AGENTS.md`](backend/AGENTS.md), [`web/AGENTS.md`](web/AGENTS.md) | Conventions for the code. |
