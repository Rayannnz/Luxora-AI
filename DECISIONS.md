# Decisions

Each entry says what was decided, why, and what would change it. Entries are grouped by subject, not by date. Where a decision was made by the project's owner, the entry says so. All other decisions were made during the build and can be reopened.

The requirements are in [PRD.md](PRD.md). How the code is put together is in [ARCHITECTURE.md](ARCHITECTURE.md). What is still open is in [TASKS.md](TASKS.md).

## Contents

1. [What the product does](#1-what-the-product-does)
2. [Follow-up monitor](#2-follow-up-monitor)
3. [Email replies and matching](#3-email-replies-and-matching)
4. [Which email is relied on](#4-which-email-is-relied-on)
5. [Gmail](#5-gmail)
6. [Clio](#6-clio)
7. [AI providers](#7-ai-providers)
8. [Database and firms](#8-database-and-firms)
9. [Job queue](#9-job-queue)
10. [API and web app](#10-api-and-web-app)
11. [Sign-in](#11-sign-in)
12. [Running it](#12-running-it)
13. [How the project is built](#13-how-the-project-is-built)
14. [Automatic sending](#14-automatic-sending)

---

## 1. What the product does

### 1.1 By default the system does not send email

- **Decision:** by default the system only creates drafts, and staff send each one from Gmail. Since 25 December 2026 a firm's administrator can switch automatic sending on. Section 14 has what is sent then, and what never is.
- **Why:** a wrong email from a law firm cannot be taken back. So sending is a firm's own decision and never a default.
- **History:** until PRD 1.4 the code had no send call at all, and a test (`TestNothingCanSend`) kept it so. The owner asked for sending on 25 December 2026 ("currently the progress is till drafts we want till it should send them as well"). The test is now `gmail.TestOnlyAnExistingDraftCanBeSent`, with `drafts.TestOnlyThisPackageSends` beside it.

### 1.2 Nothing changes in Clio without a person

- **Decision:** the only change the system makes in Clio is creating a call task, and only after a person approved the proposal in the review screen.
- **Why:** PRD FR-09. The approval job reads the task and the matter again before it writes, and writes once.
- **What would change it:** the firm naming other changes it wants (PRD question 4). Adding a matter note is already supported by the Clio connector and not used by any feature.

### 1.3 Only doubtful drafts go to the review screen

- **Decision:** a draft that passed every check is in Gmail, labelled, and is not listed in the review screen. The review screen holds drafts with a doubt, unclear matches, things the system could not handle, and proposed Clio changes.
- **Why:** staff already work in Gmail, and the PRD names the labelled draft as the review step. Listing every draft twice would make the review queue a second inbox.
- **What would change it:** the firm wanting one list of everything the system wrote.

---

## 2. Follow-up monitor

### 2.1 Follow-ups are monitored all day, not checked once at 9:00 AM

- **Decided by the project's owner on 24 December 2026.**
- **Decision:** during business hours the monitor compares the follow-up tasks that are due with Clio every 15 minutes. When an email arrives in the conversation of a follow-up, that follow-up is looked at again at once.
- **Why:** a reply that arrives at 10:00 must stop the reminder at 10:00, not the next morning. A task that staff create or correct during the day must not wait a day.
- **Why 15 minutes:** it is the pace at which our copy of Clio is refreshed (PRD Workflow D), and it stays well inside Clio's limit of 50 requests a minute. Clio offers no way to be told of a change without a public address.
- **What would change it:** Clio webhooks (the hosted version can use them). Then a change in Clio would be acted on at once, like an email is now.

### 2.2 A follow-up that has not changed is not analysed again

- **Decision:** each look stores a fingerprint of what Clio says about a follow-up: its tasks, its matter with the custom fields, and its person. A finished follow-up is looked at again only when the fingerprint changes, when an email arrives in its conversation, or when its last look failed.
- **Why:** every look can cost an AI call and several Clio and Gmail requests. Without this, 100 follow-ups looked at 40 times a day could cost up to 4,000 AI calls a day.
- **What would change it:** nothing foreseen. Matter notes are not part of the fingerprint, because Clio lists them separately. A note written after the reminder was drafted is therefore not noticed that day.

### 2.3 The daily report is the state of the day so far

- **Decision:** there is one report per firm per day. It is written again after every change. It says when the first look began, when it was last updated, and how many follow-ups are being looked at at that moment. The web screen reads it again every minute.
- **Why:** with a monitor there is no moment at which a day's run is finished.
- **What the numbers mean:** "tasks retrieved" is the number of tasks due at the last look. A follow-up that was handled and then moved to tomorrow by staff keeps its line in the report.

### 2.4 What was done earlier in the day stays in the report

- **Decision:** each look keeps the lines of the day's earlier looks that it did not find again: a reminder that was drafted, an answer that came, a call task that is still proposed. A look that only finds "staff engaged" does not replace them. A reminder that the monitor removed is not kept.
- **Why:** otherwise the 9:00 line "reminder drafted" would turn into "held back: staff engaged" as soon as staff sent that very reminder, and an answer would vanish from the report when staff replied to it.
- **Consequence:** one follow-up can have two lines on one day, for example a reminder that was sent and the answer to it.

### 2.5 A reply before sending takes the reminder back

- **Decision:** when the person replies while the reminder draft is still unsent, the monitor deletes that draft and withdraws a call task that is only proposed. It looks only at a draft that answers the firm's last message, because that is what a reminder does: the answer that the reply feature drafts to the person's email is never touched. It deletes the draft only when it wrote it itself, when the words and the recipients are unchanged and nothing is attached, and when no other follow-up of the day shares the conversation. In every other case the draft stays, and staff get an item telling them to check it.
- **Why:** staff send reminders from the "Task Draft (Clio)" label. A draft left there after the answer has arrived would be sent by mistake.
- **What would change it:** the firm preferring to decide each case itself. Then the monitor would only raise the item.
- **Limit:** the label stays on the answered message, because the Gmail connector has no call to remove a label. A sent reminder leaves the same trace.

### 2.6 A failed tool is in the report, not in the failed jobs

- **Decision:** when Gmail, Clio or the AI fails, or a setting is missing, the report says so and the next look tries again by itself. Such a failure leaves no failed job. A failure inside the program still does.
- **Why:** with a look every 15 minutes, a one-day outage would put thousands of identical rows in the failed jobs list. The PRD only requires that a failure is never reported as "no reminders needed".
- **Consequence:** the alert for jobs that keep failing does not fire for a tool outage in the monitor. The report's error line and the alerts for connections are what show it.

### 2.7 What staff have dealt with does not come back the same day

- **Decision:** a review item raised by the monitor is not raised again on the same day once a person marked it. A problem that persists is raised again the next day.
- **Why:** the monitor looks many times a day. Without this, an item that staff closed would return 15 minutes later.

### 2.8 A look that is unfinished at closing does nothing after it

- **Decision:** every look belongs to a day. A job that wakes up on a later day writes nothing. If its follow-up had no result yet, that day's report says it was not processed. The new day has its own look.
- **Why:** a reminder drafted for Tuesday's state must not be written on Wednesday morning.

### 2.9 A reply to a follow-up that is not due yet

- **Decision:** the monitor looks only at follow-ups that are due today or overdue. A reply to a follow-up whose task is due later is handled by the reply feature at once (an answer is drafted), and by the monitor on the day the task falls due.
- **Why:** looking at every open follow-up, due or not, would need a Gmail search and possibly an AI call for hundreds of tasks.
- **What would change it:** the firm wanting to be told early that an awaited document has arrived.

### 2.10 Reminder rules that wait for the firm

- **Decision:** a reminder is possible on every working day on which the task is due or overdue. Bank-closing matters get no reminders. Holidays are not excluded. 7:00 PM counts as closed.
- **Why:** these are PRD questions 23, 25, 17 and 18, which the firm has not answered. Each choice is the careful one or the PRD's own default.

### 2.12 Arriving mail has a follow-up looked at no more than every two minutes, and each message is judged once

- **Decision:** a look that arriving mail asks for within two minutes of the last one waits. A look that staff caused, by a change in Clio or by approving a call task, does not wait. A message that the AI found to be an answer stays one at every later look, and a message it found to be beside the point is not sent to the AI again.
- **Why:** found by a review of the monitor on 24 December 2026. Someone who writes into a conversation every few seconds could otherwise have the AI asked each time, and the AI could judge the same message differently on a later look.
- **What would change it:** nothing foreseen. Two minutes is short enough that a real reply is still handled at once.

### 2.13 No request for a look is lost

- **Decision:** the conversation of a follow-up is written down before it is read for the decision. A message that arrives during a look raises a counter on the follow-up; a look that ends with an older counter saves nothing and starts over. The scheduler's tick gives every follow-up that waits without a job its job back.
- **Why:** the job queue allows one job per follow-up, and a request that arrives while that job is ending adds none. Without these three steps a reply could arrive unnoticed until the next change in Clio.

### 2.11 The call task is proposed, not created

- **Decision:** after three reminder days with no reply, the monitor proposes a high-priority call task in the review screen. A person approves or rejects it. A rejected proposal is not made again for the same round of reminders.
- **Why:** PRD section 6A step 9 allows "create, or in the first release propose".
- **As built:** when the approved task exists in Clio, the review job tells the monitor in the same transaction (`OnTaskCreated`), and the day's report says "created" at once. Found by the end-to-end tests on 24 December 2026: before, the report went on saying "proposed".

---

## 3. Email replies and matching

### 3.1 A match needs strong evidence

- **Decision:** an email is placed on a matter without a person only when the conversation is already linked to the matter, or when the sender's address is one Clio holds for the matter, and Gmail verified the sender. A matter number alone, a matching email domain, or anything from an unverified sender is weak and goes to a person.
- **Why:** anyone can write any From address and quote a matter number. A wrong match would put one client's matter in front of another party.

### 3.2 The conversation or the matter's number settles which matter is meant

- **Decision:** when the best match rests on a linked conversation or on the matter's own number, other matters that only share the sender or the subject do not make it ambiguous. Another matter that is named still does: by its number, by a conversation linked to it, or by its client's name in the email.
- **Why:** found on 24 December 2026 in the demo. An attorney is on many of a firm's matters, and they often wait for the same kind of document. Without this rule nearly every reply from an attorney went to "choose the matter".

### 3.3 The follow-up conversation counts as linked

- **Decision:** the conversation in which the firm follows up on a matter counts as linked to that matter for the reply feature, under three conditions: the firm's own words in it name the matter's number or its client, every follow-up that uses the conversation is on the same matter, and the sender's address is one Clio holds for that matter.
- **Why:** the monitor found that conversation by what the firm itself wrote in it. An answer in it from a known person belongs to that matter.
- **Why the conditions:** anyone who has one message of a conversation can write into it. Without the third condition a stranger's first email in that conversation would be matched, and answered with a draft, with no person choosing the matter.

### 3.4 The matching threshold is fixed at 0.8

- **Decision:** the threshold is a constant. The best match must also be 0.1 ahead of the second, except in the case of 3.2.
- **Why:** the PRD speaks of a firm-approved threshold (FR-05), but no firm has asked for another value.
- **What would change it:** a firm wanting it stricter. Then it becomes a setting.

### 3.5 An answer goes to the sender only

- **Decision:** an answer draft is addressed to the person who wrote, with no Cc. A reminder goes to the recipients of the firm's last message, as the PRD says.
- **Why:** the answer is written from what that sender has seen. Messages of the conversation that the sender did not receive are kept from the AI, so nothing from them can reach the answer.

### 3.6 Only an address Clio holds counts as known

- **Decision:** a sender who shares the email domain of the attorney's office gets the greeting for counsel, but the draft goes to a person for a check.
- **Why:** a domain is not a person.

### 3.7 An email about a matter the system does not know is skipped

- **Decision:** our copy of Clio holds the matters that have an open task due within 60 days. An email that fits none of them gets no draft and no review item.
- **Why:** most mail in a firm's mailbox has nothing to do with an open task, and a review item for each would bury the real ones.
- **Known cost:** an email about a real matter with no near task is not answered. See [TASKS.md](TASKS.md).

---

## 4. Which email is relied on

### 4.1 A message is the firm's own only on proof

- **Decision:** a message counts as written by the firm only when Gmail marks it as sent from the connected mailbox (the SENT label), or when Gmail verified the sender and the address is one of the firm's own. A message that claims the firm's address without proof stops the automation for that conversation, and a person looks.
- **Why:** reminders are addressed to the recipients of the firm's last message. A forged "firm" message could otherwise add a recipient.

### 4.2 Unverified or unreadable mail is held for a person

- **Decision:** an email from outside whose sender Gmail could not verify, or that holds text a reader would not see, is never acted on automatically and never shown to the AI.
- **Why:** hidden text is the usual way to give an AI instructions that the firm's staff never see.
- **How a sender is verified:** from the `Authentication-Results` header that Google's own mail server writes: a DMARC pass for the From domain, or, where the domain publishes no DMARC policy, an aligned DKIM or SPF pass.
- **Not verified on a real mailbox:** the exact form of that header, and how much genuine mail this rule holds back. It may be a lot for senders with poorly set up mail. This is the first thing to measure in a pilot.

### 4.3 A former employee's address stops counting when they leave

- **Decision:** a removed user keeps their row, so that the mail they wrote while employed still counts as the firm's. Mail from that address that Gmail received after the removal is treated as unverified.
- **Why:** an address the person still controls, such as a personal Gmail account, could otherwise write as the firm.
- **Limit:** the time used is Gmail's own time of receipt, not the Date header.

### 4.4 Hidden text is judged by an allowlist

- **Decision:** the mail reader accepts styles it knows to be harmless and marks the message uncertain for anything else that could hide text.
- **Why:** a false alarm costs one person reading one email. A miss puts hidden text in front of the AI.
- **Limits:** see [SECURITY.md](SECURITY.md) for what still gets through.

---

## 5. Gmail

### 5.1 The label goes on the message the draft answers

- **Decision:** the "Task Draft (Clio)" or "Email Replies" label is put on the message that the draft replies to. The label is applied first, the draft second.
- **Why:** Google's Gmail API does not allow a label on a draft. With label first, a draft without its label cannot exist, whatever fails in between.
- **To confirm with the firm:** that seeing the conversation under the label is what they need (PRD FR-08, question 10). The sent message itself is not labelled.

### 5.2 Gmail is polled every 60 seconds

- **Decision:** each mailbox is checked from its saved history position. When Google no longer accepts the position, the mailbox is read again from an hour before the last check.
- **Why:** PRD 1.2. Polling needs no public address, so it also works inside a firm's own network.

### 5.3 One Gmail permission

- **Decision:** the product asks for `gmail.modify`.
- **Why:** labelling a message needs it. It also allows sending, which is why what may be sent is decided in code (section 14). Sending a draft needs no further permission. Narrower permissions for drafts appear in Google's API description and not on its permissions page. They are to be tried once a Google project exists.

### 5.4 Older mail is not imported

- **Decision:** the first check of a mailbox only saves the position. Mail that was already there is not treated as new.
- **Why:** connecting a mailbox must not produce a draft for every old email.

### 5.5 The same email in two connected mailboxes gets two drafts

- **Decision:** not prevented.
- **Why:** each mailbox has its own conversation ids. It is rare, and each draft is in its own mailbox.

---

## 6. Clio

### 6.1 Clio is polled, and only during business hours

- **Decision:** our copy of the open tasks and their matters is refreshed every 15 minutes while the firm is open.
- **Why:** polling works in both ways of running the product. Outside business hours nothing may act on Clio data, so nothing reads it. The PRD's diagram said "around the clock"; version 1.3 says what is built.

### 6.2 Roles and field names are settings

- **Decision:** the role names that mark the other side's attorney, and the names of the custom fields, are per-firm settings, compared without regard to case. An administrator edits them in Settings.
- **Why:** in Clio a contact's role is free text, and every firm names its fields itself.
- **Risk:** a mistyped name for the "dead" or "bank closing" field means those matters are not left out. Nothing checks the names against Clio yet.

### 6.3 The sync paces itself

- **Decision:** matters are read in batches, related contacts for ten matters every 20 seconds and once a day per matter, and our copy stands aside while the monitor is at work.
- **Why:** Clio allows 50 requests a minute, and people's own actions in Clio count too.

### 6.4 Tasks with no due date are not read

- **Decision:** the task list asks Clio for tasks that have a due date.
- **Why:** an oversight of the first design that has not been corrected. The PRD lists "tasks with no due date" among the cases to handle. See [TASKS.md](TASKS.md).

---

## 7. AI providers

### 7.1 One HTTP client for every provider

- **Decision:** a local model through Ollama, AWS Bedrock, OpenAI and OpenRouter are all called with the same OpenAI-style chat request. Only the address, the model name and the key differ.
- **Why:** PRD FR-14. All four accept that request.
- **Limits:** Ollama's context size cannot be set per request, so it is set on the Ollama server. For Bedrock the product uses a long-lived key, which AWS describes as for exploration only. Proper AWS sign-in is a later task. No HTTP proxy is supported.

### 7.2 The AI writes two sentences, the code writes the email

- **Decision:** the greeting, "Regards,", the sign-off line and the footer are put together by code. The AI writes only the sentences in between, and its answer is checked: valid structure, no greeting or closing of its own, and no address or link.
- **Why:** PRD FR-12 fixes the format. One retry on an invalid answer, then a person (FR-07, FR-14).

### 7.3 The AI address may not point into the server's network

- **Decision:** the connection refuses private, loopback and link-local addresses at the moment it connects, follows no redirect, and requires HTTPS. An installer can allow private addresses with one setting, which a local model needs.
- **Why:** a firm's administrator types the address. On a hosted installation it would otherwise reach the operator's network.

### 7.4 A saved key does not follow a changed address

- **Decision:** leaving the key field empty keeps the saved key only while the provider and the address stay the same.
- **Why:** otherwise changing the address would send the old provider's key to the new one.

### 7.5 The per-firm limit is our own table

- **Decision:** each AI call takes one of the firm's slots from a small table. The installer can cap what one firm may use (`LUXORA_AI_JOBS_PER_FIRM`) and set how many AI jobs run at once (`LUXORA_AI_WORKERS`).
- **Why:** the job queue's own per-tenant limit is a paid feature. The cap keeps one firm from holding every AI worker of a shared installation.

### 7.7 A local model is asked not to think first

- **Decision:** for the provider "local", every request carries `reasoning_effort: "none"`. Cloud providers are not sent the field.
- **Why:** on 24 December 2026 the first local model that was tried, a small thinking model on a machine without a large graphics card, did not finish one short question in the time before the owner stopped it. The answers here are a judgement and two sentences. Ollama reads the value as "do not think" and accepts it for a model that cannot think.
- **Not verified:** the field has not been tried against a real Ollama yet.
- **What would change it:** a firm with the hardware that wants the thinking. Then it becomes a setting of the firm.

### 7.8 A request to OpenRouter asks for a provider that keeps the schema

- **Decision:** OpenRouter is a provider of its own, "OpenRouter", whose standard address is `https://openrouter.ai/api/v1`. A firm that set it up earlier as "OpenAI API" with that address typed in keeps working unchanged. For an address at `openrouter.ai`, whichever of the two providers it is saved under, and for no other address, each request carries `provider: {"require_parameters": true}`.
- **Why:** OpenRouter passes a request on to one of several providers, and some drop the answer's schema without saying so. With the field, OpenRouter uses only a provider that takes every parameter, or refuses. OpenAI itself refuses a request with a field it does not know, so the field is sent to OpenRouter only.
- **Detail:** the checks of `ai/check.go` hold either way. This only saves answers that would be refused. Written from OpenRouter's documentation on 25 December 2026. The provider of its own came the same day, with migration `0720_openrouter.sql`, because nobody should have to know the address. Choosing a provider in the form puts its standard address into the address field (`AI_ENDPOINTS` in the web app's `schema.ts`, kept the same as `ai/client.go` by a test), since the first try on the real installation kept the local model's address under "OpenRouter" and was refused. An empty address still means the standard one in the API.

### 7.9 The provider's own list of models, and a check before saving

- **Decision:** beside the model's name, the AI provider form has "Choose a model". It asks the provider in the form for its models (`GET <address>/models`, which OpenAI, OpenRouter and Ollama all answer) and shows them grouped by maker. "Check model" sends the model one small question with the address, key and model that are in the form, before anything is saved. The name can still be typed by hand, which Bedrock needs.
- **What is sent:** no firm data, in either. The typed key goes with the request. An empty key field means the saved key, but only while the provider and the address are as saved (7.4), so neither button can carry a saved key to a new address. The address is checked as for any AI request (7.3). Neither is written to the audit log: nothing changes.
- **Which models are listed:** a model that OpenRouter says does not support structured outputs is left out, because every request of ours asks for an answer in a fixed form. OpenAI's list says nothing about what a model can do, so its speech, image and embedding models are left out by their names. That is a guess from the name: a model can be listed that still fails the check, and a new kind of name can be missing until `ai/models.go` is changed.
- **What the check proves:** that the key is accepted, the model exists and it answers with the JSON that was asked for. It says nothing about how well the model writes: that is the evaluation (7.6). It waits 20 seconds at most, so a slow local model can fail it and still pass the evaluation.
- **Not done:** choosing a model does not change the firm's "context size". A model that reads a million tokens would otherwise be sent whole conversations at its price.
- **Verified:** against the stand-in, and OpenRouter's public list was read once through the product on 25 December 2026, without a key. No check has run against a real key, and OpenAI's list has not been read.

### 7.6 The evaluation warns, it does not block

- **Decision:** an administrator can run the built-in evaluation cases against the firm's provider. The result is saved and shown. Saving a provider without one is allowed.
- **Why:** PRD FR-14 says "before a firm turns it on". Whether a failed or missing evaluation must block is the firm's call.
- **Limit:** the cases are invented by us. No firm has reviewed them.

---

## 8. Database and firms

### 8.1 Two database roles and row-level security

- **Decision:** one role owns the tables and runs migrations. The program connects as another role, which owns nothing. Every firm table has a policy that shows only the rows of the firm set for the current transaction (`db.WithFirm`).
- **Why:** PRD FR-13 asks for the separation inside the database, not only in code.
- **Detail:** row-level security is enabled without `FORCE`, and the program refuses to start when its role owns tables, is a superuser or can bypass row-level security. That gives the same protection and keeps migrations simple.

### 8.2 References carry the firm

- **Decision:** a firm table references another firm table with `(firm_id, id)`.
- **Why:** a row can then never point at another firm's row, even by a programming mistake.
- **Detail:** a test lists every column that names a row of another table without such a reference (`db.TestNoRowCanPointAtAnotherFirmsRow`). On 24 December 2026 it found three, which migration 0700 closed. One exception remains on purpose: `audit_events.actor_id`, because an audit record must outlive the user it names.

### 8.3 A few lookups cross firms on purpose

- **Decision:** finding a user by email at sign-in, finding a session, and listing the firms for the scheduler are database functions that run with the owner's rights and return only what is needed.
- **Why:** these questions are asked before the firm is known.

### 8.4 Secrets

- **Decision:** OAuth tokens and AI keys are encrypted with a key from the installation's settings, bound to the firm and the record. In memory a secret is a `core.Secret`, a struct around a pointer.
- **Why a struct:** a plain string type printed its value when it sat in an unexported field of a logged struct.
- **Limit:** other data is stored as plain text. Disk encryption is the installer's job.

### 8.5 Migrations are forward-only files run by the program

- **Decision:** numbered SQL files in `backend/migrations/`, embedded in the program, applied by `luxora migrate` in one transaction each. An existing file is never edited.
- **Why:** one program, no extra tool, and the same migrations in tests and in production.

---

## 9. Job queue

### 9.1 The queue is River, inside PostgreSQL

- **Decision:** a job is inserted in the same transaction as the data it belongs to.
- **Why:** PRD 1.2. A restart cannot leave one without the other, and there is no second service to run.

### 9.2 The scheduler decides from saved state, not from a clock time

- **Decision:** a tick runs every minute and starts what is due according to what is saved: when a mailbox was last checked, when Clio was last read, when the monitor last looked.
- **Why:** the open-source River skips a scheduled run that was missed while the program was down. A tick that is late, repeated or run by two workers starts the same work once.

### 9.3 Every action outside the database goes through a ledger

- **Decision:** creating a draft, adding a label, creating a Clio task and deleting a draft each claim an idempotency key first, ask the provider whether the result already exists when that is possible, act, and write the audit record.
- **Why:** PRD FR-09. A job can be run again at any point without doing the action twice.
- **A claim lasts ten minutes.** A worker that is still at it after that can be overtaken by another. When the first one comes back, it may still record a success, because the action did happen. It may not record a failure over the other worker's success: the next attempt would then act a second time. A test found this on 24 December 2026 (`ledger.TestALateFailureDoesNotUndoASuccess`).

### 9.4 Failed jobs are kept 30 days

- **Decision:** discarded and cancelled jobs stay listed for a month and can be replayed from the web app.
- **Why:** River's default of 7 days is short for a small firm that looks at the list rarely.

### 9.5 River's tables have no row-level security

- **Decision:** the API and the alerts filter jobs by the `firm_id` in their arguments.
- **Why:** River owns its tables. Every job carries `firm_id` and ids only, never content.

---

## 10. API and web app

### 10.1 The web app keeps the template's default design

- **Decided by the project's owner on 23 December 2026.**
- **Decision:** the neutral theme of the admin template, with no custom colours, gradients or glass effects.
- **Why:** a custom purple glass theme was built and rejected.

### 10.2 The browser never calls the API

- **Decision:** every request to the API is made by the web app's server. The session cookie cannot be read by page scripts.
- **Why:** the API can then stay off the public network, and no token is exposed to a script.

### 10.3 One JSON file per answer is the contract

- **Decision:** `backend/contract/*.json` holds the exact shape of each answer. The API's tests and the web app's tests both check against it. The web app rejects an answer of another shape.
- **Why:** the two sides were built by different people at the same time.
- **Consequence:** the API and the web app must be deployed together.

### 10.4 Port 3100

- **Decision:** the web app listens on 3100.
- **Why:** on the development machine Windows reserves ports 2959 to 3058, so 3000 cannot be used.

### 10.5 Times are shown as New York time

- **Decision:** the screens print times in `America/New_York`.
- **Why:** the first firm is in New York, and the API does not yet give the web app the firm's timezone. The backend itself uses each firm's own timezone.

---

## 11. Sign-in

### 11.1 Google only

- **Decision:** people sign in with Google. The product never handles a password. Signing in does not connect a mailbox.
- **Why:** PRD FR-15. The firm's staff already have Google accounts.

### 11.2 Sessions

- **Decision:** a session ends after 12 hours without use or after 7 days. Its token is stored only as a hash. The cookie is `HttpOnly`, `Secure` and `SameSite=Lax`.
- **Why:** staff work a day at a time. A stolen database does not give working sessions.

### 11.3 A person accepts the firm first

- **Decision:** at the first sign-in the person sees which firm they were added to and by whom, and must accept. Until then the API refuses everything else.
- **Why:** on an installation with several firms, an administrator could otherwise enrol another firm's employee without their knowledge.

### 11.4 A development login for the demo and for development

- **Decision:** when no Google client is set, one setting makes everyone the named sample user. The program refuses it in production, and with it the API and the web app answer only at localhost.
- **Why:** the demo must work with no account.

### 11.5 Each installation brings its own Google and Clio app

- **Decision:** the client ids and secrets are settings of the installation.
- **Why:** PRD question 28 is open, and this choice works in both cases.

---

## 12. Running it

### 12.1 One program, one Compose file

- **Decision:** the backend is one program with commands for the API, the worker, migrations and setup. `compose.yaml` runs PostgreSQL, a one-time migration, the API, the worker and the web app. Only the web app is reachable from outside.
- **Why:** a law firm's own machine must be simple to install and to back up.

### 12.2 The demo uses stand-in servers

- **Decision:** the stand-in Gmail, Clio and AI used by the tests are also served by the program (`luxora standins`) with an invented scenario.
- **Why:** there is no Google client, no Clio developer account and no chosen AI provider yet. The whole product can still be shown and tested.
- **Consequence:** no automated test shows how a real service behaves. The product ran once with real accounts, on 23 and 24 December 2026; what that showed and what is still untried is in [TASKS.md](TASKS.md), section 3.
- **Consequence:** a stand-in cannot be connected or disconnected on the Connections page. Both answer that the service is a stand-in. Before 24 December 2026 a stand-in could be disconnected and then never connected again, which stopped the demo for good.

### 12.4 The first real test uses a real mailbox and a stand-in Clio

- **Decision:** a trial (`deploy/make-env trial`) signs in with Google and connects a real Gmail mailbox, while Clio stays a stand-in with one invented matter. The person the firm waits for there has the address of a second mailbox of whoever runs the trial.
- **Why:** on 24 December 2026 the owner had a test mailbox and a local model, and no Clio developer account. Gmail holds most of what is unverified: sign-in, the sender check, hidden text, drafts and labels. It can be tried without waiting for Clio.
- **Why one matter:** with a single matter, any conversation the firm has with that address is the one that is followed up. A second matter with the same person would demand that every test email names its matter.
- **Consequence:** the trial firm starts with the sample firm's instructions and the stand-in AI, and is open around the clock, so that it works at once. Its administrator chooses a real AI provider in Settings.
- **What would change it:** a Clio developer account. Then the trial firm connects a real Clio too, and the stand-in is not needed.

### 12.5 An installation without HTTPS is opened at 127.0.0.1, not at localhost

- **Decision:** `deploy/make-env local` and `trial` set the web app's address to `http://127.0.0.1:3100`. People open it at that address, and the Google client and the Clio application name it as their return address.
- **Why:** Clio's form for an application accepts "only HTTPS URIs (and http://127.0.0.1)", as the owner found on 24 December 2026. Google accepts both forms. The program has one address for both services, and the browser keeps the sign-in cookies for the exact host that set them.
- **Checked:** in Chrome the web app works at that address: a secure cookie is kept, and forms and buttons are accepted.

### 12.3 Alerts

- **Decision:** a connection that needs reconnecting, a mailbox that is no longer checked, a queue that backs up and jobs that keep failing are written to the audit log and the program's log, once per condition per day, and posted to an address the installer can set.
- **Why:** PRD FR-11. Who receives alerts is PRD question 19.

### 12.4 HTTPS is the installer's job

- **Decision:** the product listens on plain HTTP on the machine itself. A proxy in front of the web app provides HTTPS.
- **Why:** every site has its own certificates and proxy.

---

## 13. How the project is built

### 13.1 Every Go command goes through one script

- **Decision:** `scripts/go` runs the Go toolchain. It uses the Go that is installed on the machine, and a container (`golang:1.27`) on a machine without it. `LUXORA_GO=docker` forces the container.
- **Why:** the script sets the addresses of the test database and reads `backend/.env`, so a command works the same on every machine.
- **History:** until 24 December 2026 Go was not installed on the development machine, and every command ran in the container. The owner installed Go 1.27.5 that day.
- **Why the container stays:** for a machine without Go, and for the race detector, which needs a C compiler that the development machine does not have.

### 13.2 Tests use stand-ins behind the real connectors

- **Decision:** tests run the real Gmail, Clio and AI connector code against stand-in HTTP servers, on a real PostgreSQL, with a clock the test sets. There is no mocking library.
- **Why:** a test then covers what will run, up to the provider's own behaviour.

### 13.3 Parallel agents for the build

- **Decided by the project's owner.**
- **Decision:** the build was done by several AI agents at once, each owning a folder, with one integrator.
- **Why:** time. The cost is in [TASKS.md](TASKS.md).

### 13.4 Git

- **Decided by the project's owner.**
- **Decision:** no git repository. The build began in a local repository that was never pushed. On 23 December 2026 the owner asked to stop committing and only build, and on 25 December 2026 had the history deleted: the folder is a plain folder, and its files are the only copy of the code.
- **What would change it:** the owner asking for a repository again.

---

## 14. Automatic sending

Added on 25 December 2026 with PRD 1.4. An independent review of the first version found twelve faults the same day, and the rules below are the version after them (TESTING.md lists the review). Read this before you change anything that sends.

### 14.1 Sending is a firm's own setting, and it is off

- **Decision:** each firm has two switches, "Send reminders" and "Send answers" (`firms.send_reminders`, `firms.send_answers`). Both are off for every firm, old and new. Only an administrator can change them (`PUT /v1/settings/sending`), the screen asks before a switch is turned on, and the audit log records who set what.
- **Why:** PRD 1.3 named explicit firm authorization as the condition for sending. A firm that has not decided gets exactly the product of before: with both switches off, every earlier test passes unchanged.
- **Detail:** each switch is saved by itself. A request names the switch it changes, and the other keeps its value. So a page that has been open since a colleague switched the answers off cannot switch them on again. A body that names no switch, or does not say true or false, is refused.

### 14.2 One function sends, and what it sends is a draft

- **Decision:** `drafts.Send` sends an existing Gmail draft with Gmail's own "send this draft" call. It is the only caller of `gmail.Client.SendDraft`, and the adapter has no other send, insert or import call. Two tests keep both true.
- **Why:** every check that guards a draft then guards a sent email, because the email is the draft. Nothing is composed and sent in one step, so there is no second path to keep as safe as the first. The Gmail permission the product already has covers it.
- **What it checks itself, at the moment of sending:** whatever its caller checked, `drafts.Send` reads the firm again and looks at the draft again, immediately before it asks Gmail.
  - The firm's switch for this kind of email is on now (`ErrSwitchedOff`), and the firm is open now (`ErrClosed`). The job that asks read the firm when it started, which can be many minutes earlier.
  - The draft with this id (`gmail.Client.Draft`) is what the system wrote: the same words, the same recipients, no blind copy, no attachment, in the same conversation and answering the same message (`ErrNotOurs`). A conversation shows a draft's message but not which draft it is, so the draft is read by its id and no other is looked at.
- **Once:** the sending goes through the ledger under a key of its own. For a reminder it is `rules.SendKey`, built from the key of the draft. For an answer it is `rules.AnswerSendKey`, built from the incoming email's own Message-ID header. That header is the same in every mailbox the email reached, so an email that two connected mailboxes received is answered once. It is also the same for the job that wrote the answer and for the person who approves it. The ledger types are `gmail.send_reminder` and `gmail.send_answer`.
- **When Gmail's answer is lost:** just before the send call, the ledger entry gets a mark of the text and of the message it answers (`action_executions.send_mark`). If the answer to the send call never arrives, the label call fails or the worker dies, the email may be out without the system knowing. The next attempt finds the sent message by that mark, records it, labels it and sends nothing. `drafts.Confirm` does the same without ever sending, and every job that may send calls it before it reads the conversation. An entry without a mark is one for which Gmail was never asked. An answer that a person wrote in the firm's usual form is not taken for the sending, because the mark is of the exact text.
- **Limit:** between the look at the draft and the send call, a person could still save a change in Gmail, and the change would be sent. The gap is one request long. Gmail has no "send only if unchanged".

### 14.3 Only what the system wrote to be sent is sent, and only as it wrote it

- **Decision:** a draft is sent only when the system wrote it in order to send it, and it still is exactly what the system wrote. A reminder draft that was written while sending was off, or that was held back because of a doubt, is never sent later (`follow_up_groups.draft_to_send`), and neither is an answer draft that was already waiting. A draft that a person changed, sent or deleted is not touched (`drafts.ErrNotOurs`). Changed means its words, its recipients, a blind copy or an attachment.
- **Why:** what a person touched is theirs, and so is what was written for a person. Switching sending on must not send a pile of old drafts that staff had decided to leave.

### 14.4 An answer is sent only without a doubt, and approval sends the rest

- **Decision:** the system sends an answer to an incoming email by itself only when no check raised a doubt. An answer with a doubt stays a draft with an item in the review queue, and the person who approves that item sends it.
- **The doubts of every draft:** the AI was not confident or noted missing or conflicting information, the sender's address is not one Clio holds for the matter, the matter is closed or dead, the work was interrupted.
- **What holds an answer back only where answers are sent** (`replies.held`). Each is something a person would have noticed when reading the draft before pressing send, and each is a sentence on the item.
  - The email looks automatic, or the system already sent an answer in this conversation today (14.5).
  - A message arrived in the conversation while the answer was written.
  - The matter was found by the sender's address alone. The address says who wrote, not what about. Needed is one of: a conversation the firm already tied to the matter, the matter's number in the email, the client's name in an email that somebody other than the client wrote, or a person's choice. A client's own name under their own email says nothing more than the address did.
  - The matter is a bank closing, or its DEAD or BANK CLOSING field is not clear.
  - The email is more than 48 hours old, has attachments, or was not addressed to the firm itself.
  - The email or the answer is about payments or bank details (wire, bank, account, routing, IBAN, SWIFT, payment), or the answer holds an amount of money or a number of seven or more digits. Dates and the matter's own number do not count as such a number.
  - Three answers went to this address in the last 24 hours, or fifty went out for the whole firm.
  - An earlier sending in this conversation is not settled yet.
- **What the AI is given:** where nobody reads an answer before it leaves, the task's name and dates and the matter's description and status are left out of the request (`ai.ReplyInput.Unread`). They are the firm's own words about its work, and the other side could simply ask for them.
- **An approval sends only what the person was asked and saw.** The decision carries `sends` (whether the screen said that approving sends the email) and `seenMessageId` (the newest message of the conversation on that screen). Both are saved with the approval.
  - The firm's switch differs from what the screen said: the decision is refused, and the person opens the item again.
  - A message arrived after the one the person saw: nothing is sent and the item comes back to the queue.
  - The draft is no longer as the item showed it: nothing is sent and the item is closed as overtaken.
  - Sending was switched off after the approval: nothing is sent and the item comes back.
  - An approval given while sending was off never sends, whatever the setting is later.
- **Why:** in the run with real accounts the answers were weak. The checks are what stands between a weak answer and the other side, and a person's approval is the look that such a draft was waiting for.
- **Detail:** the API marks an item with `approvalSends`, so the screen can say that approving sends an email before the person approves. An answer still goes to the sender only (3.5).
- **Limit:** the list of payment words is short and in English, and it holds back many harmless emails. That is the side to err on for a firm that handles closings.

### 14.5 No exchange with a program

- **Decision:** the system never sends an answer by itself to automatic mail. It sends at most one answer a day by itself in one conversation, three in 24 hours to one address, and fifty in 24 hours for a firm. A further answer stays a draft with an item that says why.
- **Why:** an out-of-office answer to our answer would otherwise get an answer, and so on for ever. Automatic mail is recognised by its headers and by no-reply senders (`gmail.automatic`), which a program can leave out. The limits hold against a program that does, also one that opens a new conversation each time.
- **Detail:** all of these err towards not sending. The limits count the answers that the ledger recorded as sent. Reminders are not counted, so a reply to today's reminder can still be answered. The numbers are fixed in `replies/reply.go`.
- **Not done:** the system's own email carries no `Auto-Submitted` header. It would tell other programs not to answer, and it would also stop the out-of-office replies to reminders that staff want to see. TASKS.md has it as an open decision.

### 14.6 A reminder is sent at once, when nothing speaks against it

- **Decision:** with reminders switched on, a reminder is sent as soon as its draft exists, when two things hold. The conversation names the matter or the client, and the AI had no doubt about its reading of the conversation (confidence of at least 0.7, nothing missing, no review asked). Otherwise the reminder stays a draft and the report says why. For an AI doubt there is also an item in the review queue.
- **Why the conversation must name the matter:** the reminder rules accept the only conversation with a person even when it names nothing. That is enough for a draft that staff read. It is not enough to send by: the conversation may be about something else.
- **Read again before sending:** the tasks in Clio, the business hours and the conversation. A task that staff completed while the reminder was written stops it.
- **A reminder that was to be sent and was not,** because the firm closed or the job died, is sent at the next look, unchanged, under the key of the day it was written.
- **The system's own answers are not the firm asking.** The reminder rules read every message of the firm as the firm asking again. The follow-up monitor therefore reads the conversation without the answers that the system sent itself (`withoutOwnAnswers`). Left in, an automatic "thank you for your email" would hide the reply it answers, and the person who replied would be reminded.
- **A sent reminder counts as that day's reminder day,** by the counting that already existed: it reads the sent messages in the conversation.
- **What would change it:** the firm wanting a waiting period between draft and sending, as a chance to stop a reminder. It was not asked for and is not built.

### 14.7 What sending does not do

- It never starts a conversation. Everything sent is a reply inside an existing one.
- It never sends a draft that was already waiting when the switch was turned on. Staff send it, or a person approves its item.
- It adds no recipients. A reminder goes to the recipients of the firm's last message, an answer to the sender.
- It does not know public holidays. The firm's business hours are days of the week and hours, so an email can go out on a holiday that is a working day in Settings.
- It changes nothing about Clio: a call task is still proposed and created only after approval (1.2).
