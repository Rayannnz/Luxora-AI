# Architecture

This document is for a developer who joins the project and must change it soon. It says what the parts are, how they work together, and where each thing is in the code.

- What the product must do: [`PRD.md`](PRD.md).
- Why things are as they are: [`DECISIONS.md`](DECISIONS.md).
- Rules for writing code: [`backend/AGENTS.md`](backend/AGENTS.md) and [`web/AGENTS.md`](web/AGENTS.md).

**State of the build.** Gmail, Clio, sign-in with Google and the AI providers were built and tested against stand-in servers. A stand-in is a small server of our own that answers like the real service. No real account has been connected yet.

Contents: [1 Overview](#1-overview) · [2 Parts](#2-the-parts) · [3 Packages](#3-the-backends-packages) · [4 Database](#4-the-database) · [5 Job queue](#5-the-job-queue) · [6 Time](#6-time) · [7 Three paths](#7-three-paths) · [8 Outside actions](#8-actions-outside-the-database) · [9 Connectors](#9-the-connectors-and-their-stand-ins) · [10 API](#10-the-api) · [11 Web app](#11-the-web-app) · [12 Deployment](#12-deployment) · [13 Adding a feature](#13-adding-a-feature)

## 1. Overview

```text
  Browser
     |  HTML, forms
     v
  Web app (Next.js server)
     |  JSON, with the session token
     v
  API (luxora api) ------------------------------+
     |                                           |
     v                                           |
  PostgreSQL                                     |
    data, one firm kept apart from another       |
    job queue (River)                            |
     ^                                           |
     |  takes jobs, reads and writes data        |
     v                                           |
  Worker (luxora worker), one or more            |
     |                                           |
     |  sync_tick, every minute, for each firm:  |
     |    Gmail check      at any hour           |
     |    follow-up check  business hours        |
     |    Clio copy        business hours        |
     |  a new email starts:                      |
     |    an answer draft  business hours        |
     |    a new look at its follow-up            |
     |                                           |
     v                                           v
  Connectors: Gmail | Clio | AI provider chosen by the firm
     |
     +-- Gmail: drafts and labels. One call sends, and only a draft the system made.
     +-- Clio: a new task, only after a person approved it.
```

The product watches a law firm's Clio tasks and Gmail mailboxes. It has two main features. The follow-up monitor drafts reminders for tasks that wait for an answer. The reply workflow drafts answers to incoming email. Staff read each draft and send it from Gmail. When the product is not sure, it puts an item in the review queue for a person. Go code makes the decisions. The AI only judges whether a reply is about the request, and writes one or two sentences.

## 2. The parts

| Part | It does | It does not |
|---|---|---|
| **API**: `luxora api` | Answers the web app. Checks who is asking. Reads and writes the firm's data. Adds jobs to the queue. Reads a conversation from Gmail for the review screen. Creates a missing Gmail label when an administrator asks. | Work any job. Answer a browser directly. Keep state between requests, except open connections. |
| **Worker**: `luxora worker` | Runs every background job: Gmail checks, the Clio copy, the follow-up monitor, email answers, approved changes, the AI evaluation, alerts. | Answer requests. Send email. |
| **Web app**: [`web/`](web/) | Shows the screens. Sends each action to the API. Keeps the session token in a cookie. | Decide business rules. Call Gmail, Clio or the AI. Read the database. |
| **PostgreSQL** | Holds all data and the job queue. Keeps firms apart. | Hold message bodies of incoming email. They are read from Gmail when needed. |

The API and the worker are one Go program. Its commands are in [`backend/cmd/luxora/main.go`](backend/cmd/luxora/main.go):

| Command | Purpose | Database role |
|---|---|---|
| `migrate` | Brings the database up to date. | owner |
| `api` | Serves the API. | `luxora_app` |
| `worker` | Works the jobs. | `luxora_app` |
| `add-firm` | Adds a firm and its first administrator. | owner |
| `seed-dev` | Adds one sample firm. Refused when `LUXORA_ENV` is `prod`. | owner |
| `standins` | Serves stand-in Gmail, Clio and AI for the demo. For a trial with a real mailbox, it serves Clio and the AI only. Refused in `prod`. | owner, for the sample or the trial firm only |
| `eval` | Runs the AI evaluation set against the provider named in the environment. | none |

The settings come from environment variables. [`backend/internal/config/config.go`](backend/internal/config/config.go) reads most of them. The Google and Clio client ids are read in [`backend/internal/auth/auth.go`](backend/internal/auth/auth.go).

## 3. The backend's packages

All paths are under [`backend/internal/`](backend/internal/) unless they say otherwise. Most packages explain themselves in the comment at the top. Read it with `scripts/go doc ./internal/<package>`.

**Shared core**

| Package | Holds |
|---|---|
| `core` | Plain types: `Date`, `Clock`, `Secret`, `Firm`, `Task`, `Matter`, `Thread`, the daily report. |
| `config` | The program's settings. |
| `db` | `WithFirm`, `LoadFirm`, and the lookups that cross firms. `db/dbtest` gives each test its own database. |
| `queue` | River, the job queue: the two queues, `Insert`, the rules for jobs. |
| `audit` | `audit.Record` writes one line of the audit log. |
| `secrets` | Encrypts tokens and keys. |
| `ledger` | `ledger.Do` does an action outside the database once. |
| `store` | Rows that several features share: the copy of Clio, email matches, the review queue. |
| `../migrations` | The SQL files and the code that applies them. |
| `../contract` | One JSON file for each kind of API answer, and `SameShape` to compare an answer with it. |

**Connectors**

| Package | Holds |
|---|---|
| `gmail`, `clio`, `ai` | One outside service each. Each has a stand-in: `gmail/gmailfake`, `clio/cliofake`, `ai/aifake`. |
| `connect` | `Connectors`: the only way for a feature to open a connection. |
| `auth` | Sessions, sign-in with Google or with a password, the stored access to Gmail and Clio, adding a firm. Stand-in: `auth/authfake`. |

**Rules**

| Package | Holds |
|---|---|
| `rules` | Every business rule as a pure function. It reads no database, no network and no clock. [`rules/doc.go`](backend/internal/rules/doc.go) lists the functions by topic. |

**Features**

| Package | Holds |
|---|---|
| `sync` | The tick, the Gmail check, the copy of Clio. |
| `followup` | The follow-up monitor. |
| `replies` | Answers to incoming email. |
| `review` | A person's decision on a review item, and carrying it out. |
| `evaluation` | The AI evaluation that an administrator starts in Settings. |
| `alerts` | Alerts for administrators. |
| `conversations` | Which email conversations belong to each matter, and who is in them (PRD FR-17). |
| `inbox` | What the email dashboard and the email replies show (PRD FR-18, FR-19): for each conversation of a mailbox, who wrote last, whether it is unread, and what the firm did after it. Fed by the Gmail check. It only reads. |
| `drafts` | Creates one labelled reply draft. `followup` and `replies` both use it. |

**API and wiring**

| Package | Holds |
|---|---|
| `api` | The HTTP API. |
| `app` | Puts the features together: which workers run, and what each is given. |
| `../cmd/luxora` | The program. |

**Tests and demo**

| Package | Holds |
|---|---|
| `testkit` | A whole firm for a test, with stand-ins. |
| `seed` | The sample firm. |
| `standins` | The demo's stand-in servers and its daily scenario. `trial.go`: the stand-in Clio and AI of a trial with a real mailbox. |

`deps` holds no logic. It only keeps modules in `go.mod`.

**Who may import whom.** The compiler does not enforce these rules, except that it refuses import cycles. Keep to them.

| Package | May import |
|---|---|
| `core` | Nothing from this module. |
| `rules` | `core` only. |
| `gmail`, `clio` | `core` only. |
| `ai` | `core`, and `db` for the AI slots. |
| `connect` | The three connectors, `core`, `db`, `secrets`. |
| `store`, `ledger`, `drafts` | The core packages. `store` also uses `rules`. `drafts` also uses `gmail`. |
| A feature | Core, rules, connectors, `connect`, `store`, `ledger`, `drafts`. Not another feature. |
| `api` | Core, rules, connectors, `auth`, and the features `review` and `evaluation`. |
| `app` | Every feature. |

Two features have no package of their own, because they are screens over one table or over Clio and run no job: the bank closing files (`api/bankfiles.go`, PRD FR-20) and the Matters and Tasks screens (`api/clioviews.go` with `clio/lists.go`, PRD FR-21). `api` also imports `inbox` for its two numbers, the response time and the window.

There is one exception today: `replies` imports `review` for the type `review.Match`. When a feature must start another feature's job, it takes a function in its `Deps`. `app.go` fills that function in. `OnNewMessage` in [`sync/sync.go`](backend/internal/sync/sync.go) is an example.

## 4. The database

The schema is in [`backend/migrations/`](backend/migrations/). The files run in the order of their names, each in one transaction. They only go forward. A file that exists is never edited.

**Firm and people**

| Table | Holds |
|---|---|
| `firms` | One row for each firm: hours, timezone, email format, Clio field names, AI settings. |
| `users` | The people of a firm, with their role. A removed person keeps the row, with the role `none`. |
| `user_mailboxes` | The mailboxes a staff member sees the work of, when an administrator limited them (`users.all_mailboxes` is then false). |
| `sessions` | Sign-in sessions. Only a hash of the token is stored. |
| `instruction_versions` | The firm's instructions for the AI. One version is active. |

**Connections**

| Table | Holds |
|---|---|
| `integrations` | One row for each Gmail mailbox and one for Clio: state, encrypted access, last position read. For a mailbox also whether it is the firm's default mailbox (`is_default`) and the Clio matter fields it handles (`handles_fields`): together they say which mailbox a matter is followed up from. Its two switches of automatic sending are here too (`send_reminders`, `send_answers`). |
| `gmail_labels` | Whether each mailbox has the two labels. |

**Our copy of Clio**

| Table | Holds |
|---|---|
| `matters` | Matters. |
| `matter_custom_fields` | The custom fields of a matter. |
| `matter_contacts` | The contacts related to a matter. |
| `clio_tasks` | Tasks, with their due status. |

**Email**

| Table | Holds |
|---|---|
| `email_messages` | One row for each incoming message: ids, sender, subject, state. No body. |
| `email_task_matches` | Which matter and task an email belongs to, and why. |
| `matter_threads` | One row for each conversation in a mailbox that belongs to a matter: how we know, who is in it and when. No email text. |
| `email_threads` | One row for each conversation that the check of a mailbox has read: the last email the firm did not send, whether it is unread, the firm's last email and who sent it, whether a draft waits. No email text. The email dashboard and the email replies read it. |
| `watched_contacts` | The firm's three lists of contacts: priority contacts, VIP clients, and the addresses new client leads come from. A priority contact and a VIP client are contacts of Clio's address book, with a row for each email address Clio has for one; every client of Clio with an address is a priority contact by itself (`automatic`). A lead source is typed ([DECISIONS.md](DECISIONS.md) 16.6). |
| `matter_conversations` | What a person decided about a matter's conversations: reviewed, kept separate, and since when. Also the context the AI wrote about them (the one summary of email text in the database), and the one new conversation a person asked for: mailbox, subject, recipients, and Gmail's ids of its draft. |

**Follow-ups**

| Table | Holds |
|---|---|
| `daily_runs` | One row for each firm and day. It holds the daily report. |
| `follow_up_groups` | One person on one matter on one day: state, conversation, draft, part of the report. |
| `reminder_events` | The history of requests, reminders, replies and call tasks. |
| `off_topic_replies` | Replies that were judged not to be about the request. |

**Kept by hand**

| Table | Holds |
|---|---|
| `bank_files` | The firm's bank closing files, which staff type in and change: status, addresses, names, dates, notes, and a version that counts the saves. Nothing ties a row to Clio or Gmail. A reset of the firm's data keeps them. |
| `task_reminders` | The custom reminder of one follow-up task: Clio's id of the task, the day staff chose, who set it, and the day its reminder was written. Until that day the follow-up monitor leaves the task alone ([DECISIONS.md](DECISIONS.md) 2.17). A reset of the firm's data clears it. |
| `new_thread_files` | The files a person attached to the one new conversation of a matter, encrypted, from the request until its draft exists in Gmail or the request ends. A trigger on `matter_conversations` deletes them ([DECISIONS.md](DECISIONS.md) 15.8). The only content of an email that is kept, and never for long. |

**People's decisions and actions**

| Table | Holds |
|---|---|
| `review_items` | Everything that waits for a person. People see the number as `R-1042`. |
| `approvals` | What a person decided, and when it was carried out. |
| `action_executions` | The ledger: every action outside the database, by its key. |
| `audit_events` | The audit log. The program can add and read rows, not change or delete them. The one exception is a reset of the firm's data, which empties the firm's own log through the database function `clear_audit_events()` (migration `0800`, `DECISIONS.md` 8.6). |

**AI**

| Table | Holds |
|---|---|
| `ai_calls` | One row for each call: tokens, time, outcome. No text. |
| `ai_leases` | The AI slots in use now. |
| `ai_evaluations` | Runs of the evaluation set. |

**Technical**

| Table | Holds |
|---|---|
| `schema_migrations` | Which migration files were applied. |
| schema `river` | River's own tables. `river.river_job` holds the jobs. |

### How firms are kept apart

1. **Two roles.** The owner of the tables runs `migrate` and adds firms. The API and the worker connect as `luxora_app`, which owns nothing. `db.CheckApplicationRole` stops the program at the start when its role could bypass the separation.
2. **One policy.** Every table with a `firm_id` column has row-level security with the policy `firm_isolation`. It allows only rows where `firm_id = current_firm()`. `firms` has the same policy on its `id`. A new table gets it with `select secure_firm_table('name');`. A test in [`db/db_test.go`](backend/internal/db/db_test.go) checks the tables.
3. **One way in.** `db.WithFirm(ctx, pool, firmID, fn)` opens a transaction and sets `app.firm_id` for that transaction only. Outside it, `luxora_app` sees no firm rows.
4. **References carry the firm.** A reference between firm tables uses `(firm_id, id)`. So a row cannot point at another firm's row.

Three database functions cross firms. They run with the owner's rights and return only a few columns:

| Function | Used by | Why |
|---|---|---|
| `system_firms()` | `db.SystemFirms`: the tick and the alerts | To know every firm's schedule. |
| `auth_find_user(email)` | `db.FindUserByEmail` | To find the firm at sign-in. |
| `auth_use_session(...)` | `auth.UseSession` | To find the user of a session token. |

**Be careful with River's tables.** They have no row-level security. Code that reads `river.river_job` must add the condition `args->>'firm_id' = ...` itself. See `failedJobs` in [`api/read.go`](backend/internal/api/read.go).

## 5. The job queue

The queue is River. It lives in the same PostgreSQL. A job is added in the same transaction as the data it belongs to, so one never exists without the other. [`queue/queue.go`](backend/internal/queue/queue.go) starts with the rules for every job kind.

| Job kind | Queue | What queues it | What it does |
|---|---|---|---|
| `sync_tick` | default | River, at start and every minute | Looks at every firm and queues what is due. |
| `gmail_check` | default | The tick, at any hour, when the mailbox's interval has passed | Records new messages of one mailbox. Checks the two labels once an hour. |
| `clio_refresh` | default | The tick, in business hours, every 15 minutes | Updates our copy of open tasks and their matters. |
| `clio_contacts` | default | `clio_refresh` | Updates the contacts of matters with open tasks, ten matters at a time, once a day for each matter. |
| `clio_clients` | default | `clio_refresh` | Reads Clio's address book: makes the priority contacts equal to Clio's clients with an email address, and has a contact that staff took from Clio say what Clio says now ([DECISIONS.md](DECISIONS.md) 16.6). All or nothing. |
| `followup_collect` | default | The tick through `followup.Check`, in business hours, every 15 minutes | Compares the due follow-up tasks with Clio. Queues each follow-up that needs a look. |
| `followup_group` | ai | `followup_collect`, a new email in the conversation, an approved call task that was created, or the tick for a follow-up that waits without a job | Looks at one follow-up: drafts, proposes, reports or asks a person. A look that arriving mail asks for keeps two minutes from the last one. |
| `email_reply` | ai | A new email, or a person's choice of its matter | Answers one incoming email with a draft, or asks a person. |
| `carry_out_approval` | default | `review.Decide`, when the decision needs an action | Checks everything again and does what was approved. |
| `ai_evaluation` | ai | An administrator, in Settings | Asks the AI one case, then returns to the queue for the next. |
| `alerts_check` | default | River, every five minutes | Looks for problems and writes alerts. |
| `conversations_sweep` | default | River, every two minutes | Reads from Gmail the conversations that became a matter's but were never read, 20 for each firm at a time. Looks at each draft of a new conversation that waits in Gmail: sent by a person, deleted, or still waiting. |
| `conversation_context` | ai | The API, when a person asks for the context | Has the firm's AI write what the chosen conversations of a matter say. |
| `conversation_new_thread` | default | The API, when a person asks for one new conversation | Creates the draft in Gmail, once, inside business hours. Sends nothing. |
| `alert_webhook` | default | `alerts_check`, when a webhook address is set | Posts one alert. |
| `ping` | default | Tests only | Nothing. It proves that the queue works. |

**The two queues.** `default` runs up to 20 jobs at once in each worker process. `ai` runs 4, or the number in `LUXORA_AI_WORKERS`. A slow AI model can therefore not hold up the Gmail checks. Each firm also has a limit on its AI work: `ai.AcquireSlot` takes a slot, and a job that gets none waits 15 seconds.

**Why a job is safe to run twice.** A worker can stop at any moment, and River then runs the job again.

- A job reads the current state first and writes its result in one transaction.
- Actions outside the database go through the ledger ([section 8](#8-actions-outside-the-database)).
- The scheduled jobs of the tick, the monitor and the alerts are unique. A second equal job is not added while the first is waiting or running.
- An email has a state in `email_messages.processing_status`. A job that finds it handled does nothing.
- A follow-up has a number, `wanted`. It goes up when something new happens. A job that ends with an older number starts again.

**Waiting and failing.** A job that is only too early returns `river.JobSnooze`. This uses no attempt. A job that fails is tried again. When it gives up, it stays on the Failed jobs screen for 30 days, and an administrator can replay it. A failed tool in the follow-up monitor is written in the daily report instead, and the next check tries again.

**Time limits.** A job is stopped after 5 minutes unless its worker has its own `Timeout` method.

## 6. Time

- **The clock.** Logic takes a `core.Clock`. The program uses `core.SystemClock`. Tests set the time. River and the AI slots use real time.
- **A date is not a time.** A date without a time is a `core.Date`. "Today" is `core.On(clock.Now(), location)`, in the firm's timezone.
- **Business hours.** `rules.NewBusinessHours(firm)` gives `IsOpen`, `NextOpening` and `NextBusinessDay`. The default is 9:00 to 19:00, Monday to Friday, New York time. The opening time counts as open. The closing time counts as closed. Holidays are not known.

| Runs at any hour | Waits for business hours |
|---|---|
| Gmail checks. Every 60 seconds by default; a firm can set a longer interval. | The follow-up monitor. |
| Alerts. | The copy of Clio. |
| The AI evaluation. | Answers to email. The job is queued at once and waits until the firm opens. |
| Everything a person does in the web app, including creating a Gmail label. | Carrying out an approval. The decision itself is saved at once. |

A job that waits for business hours sleeps until the opening time it computed when it went to sleep. When an administrator saves new business hours, `saveBusinessHours` wakes every sleeping job of the firm in the same transaction. Each one checks the new hours and goes back to sleep if it is still too early.

## 7. Three paths

### (a) A follow-up task becomes a reminder draft

1. `sync_tick` runs. `tickWorker.firm` in [`sync/tick.go`](backend/internal/sync/tick.go) sees that the firm is open and calls `checkFollowUps`.
2. `Deps.Check` in [`followup/followup.go`](backend/internal/followup/followup.go) finds or adds today's row in `daily_runs`. It gives every follow-up that waits without a job its job back. When the last check is 15 minutes old, it queues `followup_collect`.
3. `collectWorker.collect` in [`followup/collect.go`](backend/internal/followup/collect.go) reads the due tasks from Clio. `rules.IsFollowUpTask` keeps the follow-ups. `rules.FollowUpMailbox` leaves out closed and dead matters, and bank-closing matters that no mailbox handles, and says which mailbox each other matter is followed up from (DECISIONS.md, 2.14). `rules.IdentifyPerson` finds who must answer. `rules.GroupFollowUps` makes one group for each person and matter. A matter's related contacts are asked for once a day and otherwise taken from our copy, with two exceptions that ask Clio again at every check: a task whose person is unclear, and a follow-up for which no conversation was found. Both wait for staff to correct a contact in Clio.
4. `collectWorker.save` calls `queueGroup` for each group. It queues `followup_group` when the group is new, when Clio says something else about it, or when the last look failed.
5. `groupWorker.Work` in [`followup/group.go`](backend/internal/followup/group.go) loads the group and calls `process`. `reread` reads the matter and tasks again, because staff may have changed them.
6. `findThread` in [`followup/thread.go`](backend/internal/followup/thread.go) finds the one Gmail conversation. When none or several fit, a person gets a review item.
7. `rules.FindResponse` looks for replies. `rules.CheckEngagement` looks for contact by staff today. `rules.CountReminderDays` counts the days on which reminders were really sent.
8. `rules.Decide` says that a reminder is due. `process` checks that the sign-off line and the Gmail label exist.
9. `askAI` takes a slot and calls `ai.AnalyzeFollowUp`. The answer is checked against a schema and text rules. `ai.RecordCalls` writes to `ai_calls`.
10. `remind` builds the email with `rules.ComposeEmail`. It checks the business hours and the conversation again. When something changed, it starts over.
11. `drafts.Create` in [`drafts/drafts.go`](backend/internal/drafts/drafts.go) puts the label **Task Draft (Clio)** on the firm's last message and creates the draft through `ledger.Do`. The key allows one reminder draft for each conversation and day.
12. `remind` writes down the draft's id and a mark of its words and recipients at once. `group.save` writes `reminder_events` and the result. It first checks the group's `wanted` number: when another look was asked for meanwhile, nothing is saved and the job runs again. `refresh` in [`followup/report.go`](backend/internal/followup/report.go) writes today's report again.

13. Where the firm switched the sending of reminders on, `remind` decides when it writes the draft whether it is written to be sent (`mayBeSent`): the conversation names the matter or the client, and the AI had no doubt. That is saved with the draft (`draft_to_send`). `group.send` then reads the tasks in Clio, the hours and the conversation once more, and makes sure that the one waiting draft still carries the mark that `remind` wrote down. `drafts.Send` reads the firm's switch, the hours and the exact draft itself, has Gmail send that draft through `ledger.Do`, and labels the sent message. The report's reminder says `sent`. A draft that was written for staff is never sent later. At the start of each look, `group.settle` puts on record a reminder that Gmail sent without the system hearing of it (`drafts.Confirm`), and the rules read the conversation without the answers the system sent itself (`withoutOwnAnswers`).

Otherwise staff send the draft from Gmail. A draft that was not sent does not count as a reminder day. After three reminder days without a reply, `callTask` proposes a call task in Clio as a review item instead of a fourth reminder. When a person approves it, `worker.createTask` in [`review/carryout.go`](backend/internal/review/carryout.go) creates the task through `ledger.Do` and calls `OnTaskCreated` in the transaction that closes the approval. `followup.Deps.OnTaskCreated` has that follow-up looked at again, and the report then says that the task was created.

### (b) The reply arrives before the reminder is sent

1. `sync_tick` queues `gmail_check`.
2. `mailboxWorker.checkMail` in [`sync/mailbox.go`](backend/internal/sync/mailbox.go) asks Gmail for changes since the saved position and reads the conversation.
3. `mailboxWorker.save` adds the message to `email_messages` and calls `OnNewMessage` in the same transaction.
4. The function in [`app/app.go`](backend/internal/app/app.go) tells both features. `replies.OnNewMessage` queues `email_reply`. `followup.Deps.OnNewMessage` finds today's group with this conversation, and `again` queues `followup_group`.
5. `group.process` runs again, at the earliest two minutes after the last look. `claim` has written down the conversation before it was read, so a message that arrives during a look brings the group back too. `rules.FindResponse` now finds the reply, and `askAI` judges whether it is about the request. Each message is judged once.
6. `rules.Decide` returns `ActionResponded`. `responded` adds the reply to the report. When staff must act, it adds a review item.
7. `takeBack` withdraws a call task that is still only proposed. It then reads the conversation again and looks for a draft that answers the firm's last message: that is what a reminder does. The answer that the reply workflow drafts to the person's email is not such a draft. When the draft is ours, with the same words and recipients and no attachment, and no other follow-up of the day shares the conversation, it is deleted through `ledger.Do`. In every other case it stays, and staff are told.
8. `carry` keeps the day's earlier lines that this look did not find again. `group.save` writes the event `response_received`, marks a withdrawn proposal `superseded`, and writes the report again.
9. The `email_reply` job drafts an answer to the reply, as in path (c). `store.FollowUpMatter` knows which matter the firm follows up on in this conversation. The reply workflow uses that only for a sender whose address Clio holds for the matter.

Three limits:

- Step 4 works for the mailbox of the follow-up (`follow_up_groups.integration_id`), and in business hours only. After a reply at night, the first check of the next working day finds it.
- When the reply's sender cannot be verified, the AI does not see it. The report asks staff to check the conversation, and the draft stays.
- When the AI judges that the message is not about the request, the draft stays too.

### (c) An unrelated email becomes an answer draft

1. The Gmail check records the message, as in path (b), steps 1 to 3.
2. `replies.OnNewMessage` in [`replies/replies.go`](backend/internal/replies/replies.go) sets the message to `queued` and queues `email_reply`.
3. `worker.Work` calls `load` and then `process` in [`replies/reply.go`](backend/internal/replies/reply.go). When the firm is closed, the job waits until it opens.
4. `read` reads the conversation again. `current` stops when the firm has already answered, or when a newer email is there.
5. `match` in [`replies/match.go`](backend/internal/replies/match.go) calls `rules.MatchEmail` and `rules.DecideMatch`. There are three results:
   - One matter clearly fits. Go on with step 6.
   - No matter fits. The message is marked `skipped`. Most mail ends here.
   - It is unclear. See below.
6. `unreliable` stops when a sender could not be verified or a text could not be read safely. A person then gets a review item.
7. The method `reread` reads the matter and the task from Clio again.
8. `answer` calls `askAI`, which calls `ai.DraftReply`. The AI gets only messages that this sender wrote or received. When the AI is unsure or asks for a person, nothing is drafted and a person gets the email.
9. `answer` checks the conversation and the hours again. `drafts.Create` puts the label **Email Replies** on the incoming message and creates the draft, addressed to the sender only.
10. Where the firm switched the sending of answers on and there is no doubt about the draft, `held` asks what a person would have noticed when reading it: was the email written by a program, is it old, has it attachments, was it addressed to the firm, was the matter found by more than the sender's address, is anything about payments, and how many answers the system already sent (DECISIONS.md, 14.4). When nothing holds, `reply.send` checks the hours and calls `drafts.Send`, under a key built from the email's own Message-ID header. A reason from `held` becomes a doubt like any other. Before any of this, `reply.settle` puts on record an answer that Gmail sent without the system hearing of it.
11. `finish` saves the match, the new state and an audit event in one transaction. When there is a doubt about the draft, it also adds a review item of the kind `draft_check`. For a firm that sends answers, approving that item sends the draft: `review.Decide` saves what the person was asked and the newest message they saw, and queues the job. `worker.approveDraft` in [`review/carryout.go`](backend/internal/review/carryout.go) reads the exact draft, returns the item when a newer message arrived, writes an edit back, and calls `drafts.Send`.

**When the matter is unclear:**

1. `match` returns a review item of the kind `unclear_match` with the possible matters. The message is marked `needs_review`.
2. A person chooses a matter on the Review screen. The web app calls `POST /v1/review-items/{id}/decision`.
3. `review.Decide` in [`review/review.go`](backend/internal/review/review.go) saves the decision in `approvals` and queues `carry_out_approval`.
4. `worker.match` in [`review/carryout.go`](backend/internal/review/carryout.go) closes the approval and calls `OnMatchChosen` in the same transaction.
5. `replies.OnMatchChosen` saves the chosen matter and queues `email_reply` again.
6. The job runs from step 3 above. `match` now takes the chosen matter without asking.

When the person says that no matter fits, the decision is saved and nothing more happens. An email whose sender could not be verified gets a `manual` item instead. Choosing a matter would not make it safe to answer.

## 8. Actions outside the database

A database transaction cannot undo a Gmail draft or a Clio task. So these actions go through `ledger.Do` in [`ledger/ledger.go`](backend/internal/ledger/ledger.go).

1. The caller builds a key with the `rules` package. The same action always has the same key.
2. `Do` adds or finds the row in `action_executions` and marks it `running`.
3. When the row says `succeeded`, `Do` returns the saved result and does nothing.
4. When another worker is at it, `Do` returns `ledger.ErrInProgress`. The job waits and tries again. A claim ends after 10 minutes, in case that worker died.
5. When an earlier attempt may have reached the provider, `Do` first asks `find` whether the result exists there.
6. `Do` runs the action. It then writes the result and the audit event in one transaction.

| Action | Where | Has `find` |
|---|---|---|
| Create a draft and label its conversation | `drafts.Create` | yes |
| Remove a reminder draft after a reply | `group.takeBack` | no |
| Change or delete a draft after a decision | `review/carryout.go` | no |
| Create a Clio task after approval | `review/carryout.go` | yes |
| Create a Gmail label | `createLabel` in [`api/connections.go`](backend/internal/api/connections.go) | yes |

An action without `find` can be repeated without harm.

**The label.** Gmail cannot label a draft. The label goes on the message that the draft answers. The label is added first and the draft second, so a draft without a label cannot exist. The label is therefore part of the draft's ledger entry and has no entry of its own.

**A change in Clio.** Creating a task is the only change that the product makes in Clio today.

1. The follow-up monitor adds a review item of the kind `clio_change`.
2. A person approves it. `review.Decide` saves this and queues `carry_out_approval`.
3. `carryOut` checks the approver's role and the business hours.
4. `createTask` reads the original task and the matter again. When something changed, the item is marked `superseded` and nothing is done.
5. `act` checks the business hours once more and calls `ledger.Do`.

The Clio connector can also add a note to a matter. No feature uses that yet.

**Business hours.** `ledger.Do` does not check them. The caller must do so right before the write, as `openHours`, `reply.open` and `act` do.

**Not in the ledger:** posting an alert to a webhook, and withdrawing access at Google or Clio when an administrator disconnects an account.

## 9. The connectors and their stand-ins

| Contract | Real adapter | Stand-in |
|---|---|---|
| `gmail.Client` in [`gmail/gmail.go`](backend/internal/gmail/gmail.go) | `gmail.Adapter` | `gmailfake` |
| `clio.Client` in [`clio/clio.go`](backend/internal/clio/clio.go) | `clio.API` | `cliofake` |
| `ai.Client` in [`ai/ai.go`](backend/internal/ai/ai.go) | one HTTP client for Ollama, AWS Bedrock, OpenAI and OpenRouter | `aifake` |

The Gmail contract has no method that sends. It must never get one. There is no automatic change from one AI provider to another.

**Opening a connection.** A feature gets a `connect.Connectors` at the start. It has three functions: `Gmail(ctx, firmID, integrationID)`, `Clio(ctx, firmID)` and `AI(ctx, firmID)`. A feature never builds a client itself.

`connectors` in [`main.go`](backend/cmd/luxora/main.go) puts them together:

1. Gmail and Clio come from `auth.Service.Connectors()`. It reads the stored tokens and renews them.
2. `connect.StandIns` replaces Gmail when `LUXORA_STANDIN_GMAIL_URL` is set and Clio when `LUXORA_STANDIN_CLIO_URL` is set. The demo sets both. A trial sets Clio's only and keeps the real mailboxes. Both are refused in `prod`.
3. The AI comes from `connect.AIFromSettings`, which reads the firm's saved settings.
4. `connect.FormerStaff` wraps Gmail. Later mail from a removed user's address stops counting as the firm's own.

**Stand-ins are HTTP servers.** Tests and the demo use the real adapters and change only the address. So the tests also cover our requests and how we read the answers. They cannot prove that the real services answer in the same way.

`testkit.New(t, now)` in [`testkit/testkit.go`](backend/internal/testkit/testkit.go) gives a test a database, a firm, the stand-ins and a clock.

**Which messages can be relied on.** Read this section in [`rules/doc.go`](backend/internal/rules/doc.go) before you write code that reads a conversation.

- A message is the firm's own only when it has Gmail's SENT label, or when Gmail verified the sender and the address is a known one of the firm.
- An outside message with an unverified sender, or with text that a reader may not see, is never acted on automatically. The AI never sees it.
- Do not write your own test for who sent a message. Use the functions of the `rules` package.

## 10. The API

Every endpoint is in [`backend/internal/api/routes.go`](backend/internal/api/routes.go), with its body and its errors. That list is the agreement with the web app.

**What happens to a request** ([`server.go`](backend/internal/api/server.go), [`guard.go`](backend/internal/api/guard.go)):

1. `recoverAndLog` logs the method, path, status and time. It logs no body and no query.
2. `guard` refuses requests that another website caused, and bodies that are not JSON.
3. `identify` finds the user from `Authorization: Bearer <session token>`.
4. A person who has not yet accepted their firm gets 403 `confirm_firm`.
5. An endpoint marked `adminOnly` refuses staff with 403 `administrators_only`.
6. The handler runs. `inFirm` opens a `db.WithFirm` transaction for the user's firm.

**Development login.** When `LUXORA_DEV_LOGIN` is set and there is no Google client id, every request counts as that user. This is refused in `prod`. The API then answers only under `localhost`, `127.0.0.1` and the names in `LUXORA_DEV_LOGIN_HOSTS`.

**Three kinds of handler** ([`request.go`](backend/internal/api/request.go)):

| Helper | For | Answer |
|---|---|---|
| `s.get` | Reading | 200 with JSON |
| `s.act` | An action | 204, no body |
| `s.answer` | A POST that returns something | 200 with JSON |

**Two actions delete on purpose** ([`forget.go`](backend/internal/api/forget.go), PRD 1.7). `DELETE /v1/connections/{id}` deletes a mailbox that is not connected with everything that is kept about it. `POST /v1/settings/reset-data` deletes the firm's work and its audit log, and keeps users, settings and connections. Each runs in one transaction of the firm and changes nothing in Gmail or Clio. The reset lists every table with firm data as cleared or kept, and a test fails for a table that is in neither list.

**Contract files.** [`backend/contract/`](backend/contract/) holds one JSON file for each kind of answer. The stub API answers with these files. The backend's tests compare real answers with them. The web app's tests compare them with its own schemas.

**Errors** always have this shape:

```json
{"error": {"code": "invalid", "message": "Some fields need to be corrected.", "fields": {"email": "This address is already in use."}}}
```

`message` is written for the person who uses the web app. `fields` is there only when form fields are wrong. `routes.go` lists the statuses.

Outside the list are `GET /healthz` (the program runs) and `GET /readyz` (the database answers too).

## 11. The web app

The web app is Next.js with React. **The browser never calls the API.** Every request to it is made on the web app's server. The screens use `src/lib/api.ts`. `src/proxy.ts` makes one request of its own, to ask whether a session is needed.

**Reading**

1. `page.tsx` calls a function such as `getFailedJobs()` in the screen's `data.ts`.
2. `apiGet` in [`web/src/lib/api.ts`](web/src/lib/api.ts) adds the session token and calls the API.
3. The answer is checked against a zod schema.
4. When the API refuses, `apiGet` sends the visitor to sign-in, to the page that confirms the firm, or to `unauthorized`.

**Acting**

1. A Client Component calls a Server Action from the screen's `actions.ts`, through `useAction` or, for settings forms, `useSave`.
2. The Server Action calls `runAction`. It sends the request and refreshes the screen.
3. The component shows the result as a short message.

**The files of one screen.** Example: `web/src/app/(main)/dashboard/failed-jobs/`

| File | Holds |
|---|---|
| `page.tsx` | The page, a Server Component. |
| `loading.tsx` | What shows while it loads. |
| `_components/data.ts` | The schemas, the types and the function that reads. Server only. |
| `_components/actions.ts` | The Server Actions. |
| `_components/failed-jobs-table.tsx` | The table, a Client Component. |

**The screens** are in four groups of the menu. Workspace: Dashboard (`overview/`, the first screen), Matters, Email Replies, Tasks, Bank Closing Status. Email operations: Staff Responders, Priority Contacts, VIP Clients, New Client Leads, which are one page with another list (`_components/email/email-category-page.tsx`). Automation: Daily report, Review, Conversations. Administration: Connections, Settings, Users, Audit log, Failed jobs.

- The email screens read `GET /v1/email-alerts` again every 15 seconds. The worker asks Gmail about once a minute.
- Matters and Tasks are rendered on the server from what Clio answers for the address's search, filter, sorting and page.
- Bank Closing Status gets every file in one answer and filters, sorts and pages in the browser.

The navigation is in [`web/src/navigation/sidebar/sidebar-items.ts`](web/src/navigation/sidebar/sidebar-items.ts). Hiding a screen there is only for convenience. The API decides what a person may see.

**Sign-in**

1. [`web/src/proxy.ts`](web/src/proxy.ts) sends a visitor without a session cookie to `/auth/sign-in`. It first asks the API whether a session is needed at all.
2. The button posts to `auth/start`. The API returns Google's address and an encrypted `flow`. The web app keeps the `flow` in a cookie for a short time.
3. Google sends the browser back to `auth/callback`. The API checks Google's answer against the `flow` and returns a session token.
4. The web app puts the token in the session cookie. Page scripts cannot read this cookie. In a production build its name is `__Host-luxora_session`, and it needs HTTPS or `localhost`.
5. `/auth/confirm` asks a new person to accept the firm. Until then the API refuses everything else.

A session ends after 12 hours without use, and after 7 days in any case. Connecting Gmail or Clio works in the same way, through `connect/start` and `connect/callback`.

## 12. Deployment

[`compose.yaml`](compose.yaml) runs everything on one machine. Only `web` can be reached from outside. The API and the worker use the same image.

| Container | Runs | Needs |
|---|---|---|
| `db` | PostgreSQL 17, with a volume | `LUXORA_DB_OWNER_PASSWORD` |
| `migrate` | `luxora migrate`, then exits | A healthy `db`. The owner's password and the password of `luxora_app`. |
| `api` | `luxora api`, port 8080 inside | A finished `migrate`. Its database address and `LUXORA_SECRET_KEY`. The Google and Clio client ids, for sign-in and connecting. |
| `worker` | `luxora worker` | The same as `api`. Optional: `LUXORA_ALERT_WEBHOOK_URL`. |
| `web` | The Next.js server, port 3100 | A healthy `api`, and its address in `LUXORA_API_URL`. |
| `standins` | `luxora standins`. Profile `demo` only, which a trial uses too. | A finished `migrate`, `LUXORA_ENV=dev`, and the stand-in addresses. A trial also needs its two email addresses. |
| `ollama` | A local AI model. Profile `ollama` only. | `LUXORA_AI_ALLOW_PRIVATE_ADDRESSES=1`, and a downloaded model. |

[`deploy/make-env`](deploy/make-env) creates `.env` with new secrets. [`.env.example`](.env.example) explains each setting.

For many firms, add [`deploy/hosted.yaml`](deploy/hosted.yaml). It leaves out `db`, uses a managed PostgreSQL, and limits the AI jobs of each firm. Start more workers with `--scale worker=3`. Do not use a connection pooler in transaction mode. It breaks the queue and the migration lock.

The web app speaks plain HTTP. A real installation needs an HTTPS proxy in front of it. [`deploy/README.md`](deploy/README.md) covers this, and also backups, upgrades and alerts.

## 13. Adding a feature

The package [`evaluation`](backend/internal/evaluation/evaluation.go) is a small, complete example. An administrator starts it, a job does the work, and a screen shows the result.

1. **Read the PRD section** for the feature.
2. **Table.** Add a new numbered file in `backend/migrations/`. Give the table a `firm_id` and call `secure_firm_table`. Example: [`0410_settings.sql`](backend/migrations/0410_settings.sql).
3. **Rules.** Put decisions in `backend/internal/rules/` as pure functions, with table tests.
4. **Package.** Create `backend/internal/<feature>/`. It holds:
   - `Args`, the job's arguments: `firm_id` and other ids only.
   - `Deps`, what it needs from the program.
   - `Register(workers, deps)`, which adds its workers.
5. **Queue the job** with `queue.Insert`, in the transaction that saves the data. See `evaluation.Start`.
6. **Work.** Follow this order, as `replies` does:
   1. Read the state in `db.WithFirm`.
   2. Open connections through `Connectors`.
   3. Decide with `rules`.
   4. Check the hours, then act through `ledger.Do` or `drafts.Create`.
   5. Save the result and the audit event in one transaction.
   6. When a check cannot be made, call `store.AddReviewItem`.
7. **Wire it.** Call `Register` in [`app/app.go`](backend/internal/app/app.go). A job on a fixed interval is added to the list that `Workers` returns.
   - To react to new email, add a call in `OnNewMessage` there.
   - To run on the firm's schedule, look at the tick in `sync/tick.go`.
8. **Endpoint.** Add a line to `routes.go` and a handler. Add or change the contract file.
9. **Screen.** Copy the files of the closest screen in `web/src/app/(main)/dashboard/`. Add the screen to `sidebar-items.ts`.
10. **Test.** Use `testkit.New` for the feature and the contract files for the endpoint. See [`replies/replies_test.go`](backend/internal/replies/replies_test.go).
11. **Check everything:**

    ```bash
    scripts/go vet ./...
    scripts/go test ./...
    cd web && npm run check && npm test && npm run build
    ```
