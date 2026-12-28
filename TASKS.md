# Tasks

What is done, what waits for someone, and what is still open. Last updated 25 December 2026.

Related documents: [PRD.md](PRD.md) (requirements), [DECISIONS.md](DECISIONS.md) (why things are as they are), [TESTING.md](TESTING.md) (what is tested and how), [SECURITY.md](SECURITY.md) (protections and their limits).

## Contents

1. [Where the project stands](#1-where-the-project-stands)
2. [Needed from the project's owner](#2-needed-from-the-projects-owner)
3. [Tried with real accounts, and still untried](#3-tried-with-real-accounts-and-still-untried)
4. [Waiting for the firm](#4-waiting-for-the-firm)
5. [Open against the PRD](#5-open-against-the-prd)
6. [Open in the follow-up monitor](#6-open-in-the-follow-up-monitor)
7. [Open in security](#7-open-in-security)
8. [Smaller things](#8-smaller-things)
9. [The order to go live](#9-the-order-to-go-live)
10. [Cost of the build](#10-cost-of-the-build)

---

## 1. Where the project stands

Everything in the PRD's first release is built. It runs end to end against stand-in Gmail, Clio and AI servers.

**On 23 and 24 December 2026 it ran for the first time with real accounts,** on one PC: Google sign-in, one real Gmail mailbox, a Clio trial account and a local model (Ollama, `qwen3.5:4b`). The whole chain worked: a task in Clio, the firm's email found in Gmail, a reminder drafted in the conversation with its label, the other party's reply noticed, and an answer drafted. Nothing was sent. The test found faults that no stand-in could show. They are fixed and have tests; section 3 lists what was tried and what is still untried. The local model is too slow on that PC and too weak for this work: which AI to use is open (section 2).

**On 24 and 25 December the rest of the product was tested, the AI's quality apart.** Seven AI agents wrote tests for every backend package, for flows through the whole product, for the web app's logic and for every screen in a browser. An eighth, which had written none of them, broke the backend on purpose 324 times to see whether the tests notice: they noticed 271 breaks at once, and the 43 holes that showed are closed. The tests found ten faults in the product, all fixed. [TESTING.md](TESTING.md), sections 9 and 10, has the numbers and the faults.

**On 25 December automatic sending was built (PRD 1.4).** A firm's administrator can switch on the sending of reminders and of answers that passed every check. It is off for every firm. Its first version was read by an independent reviewer the same day, who found twelve faults that had to be fixed before any firm switched it on. They are fixed, each with a test ([DECISIONS.md](DECISIONS.md), section 14). **Sending has only run against the stand-in Gmail.** No email has been sent from a real mailbox yet (section 3).

| Part | State |
|---|---|
| Web app, every screen of FR-15 | Done. Reads and acts through the API. |
| Automatic sending (PRD 1.4, FR-09) | Built, off by default. Seen only against a stand-in. |
| Go backend: database, firm separation, job queue | Done. |
| Gmail, Clio and AI connectors | Done. Each was used once with a real service (section 3). Bedrock and OpenAI were not. |
| Follow-up monitor (PRD section 6A) | Done. Changed on 24 December from a run at 9:00 AM to a monitor that works all day. |
| Email replies (Workflows A and B) | Done. |
| Review and approval (Workflow E) | Done. |
| Sign-in with Google, users, roles | Done. Sign-in worked with a real Google account. |
| Connecting Gmail and Clio | Done. Both were connected for real. |
| Settings: AI provider, hours, email format, instructions, Clio fields, mailboxes | Done. |
| AI evaluation from the Settings screen | Done. The cases are invented by us. |
| Alerts | Done. The webhook was only run in tests. |
| Deployment: images, Compose, demo, backup and restore | Done on one machine. |
| Tests | 795 backend test functions (52 of them end to end through the real wiring), 96 unit tests of the web app and 60 browser tests of its screens, all passing. See [TESTING.md](TESTING.md). |
| The eight documents | Done. |
| A trial with a real Gmail mailbox and a stand-in Clio | Its setup was run once with invented addresses. The owner went straight to the next row instead. |
| An installation on one PC with the real Gmail and Clio (`deploy/make-env local`) | Running since 23 December at `http://127.0.0.1:3100`, on the code with automatic sending since 25 December. Since then the API, the worker and the web app run as Windows programs (`scripts/dev`) and only the database is a container, so that a change shows without a build ([CLAUDE.md](CLAUDE.md), rule 13). As containers it came back by itself after the PC was switched off overnight. As programs it does not: run `scripts/dev up` after a restart. |

**Git:** the repository is new. The old one was local and never pushed; the owner asked on 23 December to stop committing, and on 25 December had the history deleted (49 commits). The owner made a new repository the same day with one commit, "Initial Commit". The work after it is uncommitted: the fixes to automatic sending, their tests and screens, and the OpenRouter provider. The folders in `.claude/worktrees/` are old copies from 23–24 December, kept at the owner's request; they are not the current code.

**See it working:** [README.md](README.md) has the demo commands.

---

## 2. Needed from the project's owner

| # | What | Why |
|---|---|---|
| 1 | **Which AI writes the drafts.** | The local model on this PC is not it. `qwen3.5:4b` needs about 130 seconds of full processor load for one answer, and the owner had it stopped three times. Its answers have the right form since the fixes of 24 December, but it called a real reply "no reply" twice and wrote an answer that ignored what the reply said (section 3, AI). The choices: a cloud provider (OpenAI or AWS Bedrock, with the key typed into Settings), or a stronger local model on a machine with a suitable graphics card. Whatever is chosen, run "Run evaluation" in Settings first. The owner said on 24 December that the AI comes later. |
| 2 | **Whether to commit again.** | The owner's commit of 25 December holds the first version of automatic sending. The fixes after the safety review, their tests and the OpenRouter provider exist only in the working folder. One commit would protect them. |
| 3 | **Google's review for a hosted version.** | The Google Cloud project, its OAuth client and a test mailbox exist since 23 December. The app is in Google's "Testing" state, where saved access ends after 7 days and the mailbox must be connected again. Google's review takes weeks and should start early. |
| 4 | **Clio's review of the trial account.** | The Clio account is a 7-day trial from 23 December with one Clio application in it. To keep it, apply at Clio's developer intake ([deploy/README.md](deploy/README.md), "With the real Clio too"). |
| 5 | **Whether a missing or failed AI evaluation must block a provider.** | Today it only warns ([DECISIONS.md](DECISIONS.md) 7.6). |
| 6 | **An address for security reports.** | [SECURITY.md](SECURITY.md) has a line waiting for it. |

---

## 3. Tried with real accounts, and still untried

Everything about Google, Gmail, Clio and the AI was built from the providers' documentation and tested against stand-ins. On 23 and 24 December 2026 it met the real services for the first time: one Gmail mailbox, a second mailbox playing the other attorney, a Clio trial account (United States) with invented matters, and a local model. A ticked line was seen to work then. An open line was not tried, or not enough.

**Gmail and Google**

- [x] Google sign-in with a real account, and confirming the firm at the first sign-in.
- [x] Connecting a mailbox with `gmail.modify`, and creating the two labels from the Connections screen.
- [x] The mailbox check: every minute for a day, and again after the PC was off for 16 hours.
- [x] A draft created through the API appears inside the conversation with the right recipient: a reminder to the recipient of the firm's message, an answer to the sender.
- [x] A label on the message a draft answers: the conversation shows under "Task Draft (Clio)" and under "Email Replies" in Gmail.
- [ ] **How much genuine mail is held back as "sender not verified".** One genuine reply from another Gmail account passed the check. That is one message. Measure it on a week of real mail. On 28 December 2026 one of seven genuine replies from the second mailbox was held back: Gmail had put the start of its DKIM signature in quotes (`header.b="..."`), which it does when that start holds a `/`, a `+` or an `=`, and the check refused every quoted string. Fixed with tests (`gmailVouchesFor`). The week of real mail is still to be measured.
- [ ] **How often real mail is marked as holding hidden text.** Newsletters and some Gmail features are expected to be marked. The 19 unrelated messages that arrived in the test mailbox were skipped; why each was skipped was not looked at.
- [x] The label stays where it is after the draft is sent: on 28 December 2026 the conversation still showed under "Email Replies" after two answers were sent from it.
- [x] **Sending a draft through the API** (PRD 1.4). Seen on 28 December 2026 between the two test mailboxes: `gmail.modify` covers Gmail's "send this draft" call, the sent message stays in the conversation, and the label was put on it. One answer was sent by the system itself and one after "Approve and send"; each has one ledger entry and one audit record. A second answer in the same conversation on the same day was held, as designed.
- [x] An answer held for a payment word, and one held because three answers had gone to the same address in 24 hours: both seen on 28 December 2026, each approved on its screen and sent once.
- [ ] **A reminder being sent with the real Gmail.** The product never reminds on a day the firm wrote in the conversation, so none could be due on the test day. A request on the Lindqvist test matter was sent from the firm's mailbox on 28 December; reminder day 1 is due at the first check of 29 December, with "Send reminders" left on.
- [ ] **Reading one draft by its id.** The check before a sending relies on Gmail returning a draft's blind copies and attachments the way the stand-in does. If Gmail left the Bcc header out, a blind copy that a person added to the system's draft would be sent. Try it with the test mailbox before a firm switches sending on. On 28 December 2026 a blind copy was added by hand in Gmail to a waiting answer draft, and the item was approved: nothing was sent, and the item closed with "The draft was changed in Gmail after this item was raised". The item does not say which difference stopped it. So the check holds on a real draft; that Gmail returns the Bcc header is likely, not proven.
- [ ] The full resynchronisation after Google refuses a saved position.
- [ ] Whether the narrower Gmail permissions for drafts can be used instead of `gmail.modify`.
- [ ] What Google returns when access is withdrawn, and the reconnect after Google ends the access of an app in its "Testing" state (after 7 days).

**Clio**

- [x] Connecting: Clio accepts the extra sign-in protection (PKCE) the code sends, and the return address `http://127.0.0.1:3100/connect/callback`. It accepts no other address without HTTPS.
- [x] Reading tasks, matters, related contacts with their relationship ("Seller Attorney") and notes. Clio's "Matters" permission covers notes.
- [x] A missing permission. Clio answers 403, which the first connection ran into: editing the Clio application's address had cleared its permissions. Connecting now asks Clio for one record of each kind and names what it refuses (`clio.MissingPermissions`).
- [x] A task that changes in Clio is picked up at the next check, and a new task too.
- [x] Custom fields, read from the real Clio on 28 December 2026. Eight matter fields with the names in Settings were created in the trial account: five one-line texts, a multi-line text, a checkbox and a picklist. The next look read them all. A ticked DEAD checkbox left its matter out ("Skipped: the matter's DEAD field is Yes"), the picklist came with its label, and TITLE COMPANY and LENDER ATTORNEY named the person of two new tasks that had been "unclear" while the fields were empty.
- [ ] A real firm's own field names. They must match the names in Settings; a wrong name for the "dead" field means dead matters are not left out.
- [ ] Picklist fields. A value without a label stops the refresh of our copy today. On 28 December 2026 a picklist value came from Clio with its label, so the fallback was not needed.
- [ ] **Creating a task in Clio after an approval.** A call task is proposed only after three reminder days, so the test never reached it.
- [ ] Token renewal, and Clio's answer for a withdrawn token. The code expects `invalid_grant`. A Clio token lasts 30 days.
- [ ] The rate limit under a real firm's number of tasks.
- [ ] One Clio application for every region. Only the United States was used.

**AI**

- [x] Ollama accepts `reasoning_effort: "none"` and the required answer format, and `qwen3.5:4b` then answers with JSON and without thinking.
- [x] How long an answer takes on this PC: about 130 seconds for a prompt of 1,250 tokens, and about 60 when Ollama can reuse the start of the last prompt. The PC's graphics card (Quadro K620) is too old for Ollama. Left to itself Ollama then read 2.5 tokens a second; started with `CUDA_VISIBLE_DEVICES=-1` it read 10 to 14.
- [x] Two faults of our own that only a real model could show, both fixed with tests: the model wrote a message's id as `id="..."`, which the check refused; and the sample instructions told it to write the greeting and "Regards,", which the program adds itself and refuses in an answer. The report now names the rule an answer broke.
- [ ] **Quality.** With `qwen3.5:4b` it is not good enough. Asked about a conversation that held a real reply, it said twice that nobody had replied (the backend knew better, refused the answer and passed the case to a person). Its answer to that reply asked when to expect the contract, although the reply said "by Monday". No stronger model was tried.
- [ ] AWS Bedrock and OpenAI were never called.
- [x] OpenRouter's public list of models, read through the product's "Choose a model" on 25 December 2026, without a key: it came grouped by maker, with only the models that support structured outputs.
- [x] OpenRouter with a key (28 December 2026, `openai/gpt-6.1-terra`, context 300,000 tokens): the evaluation passed 12 of 12, and 19 real calls on one conversation all gave a valid answer at the first attempt, in 2.6 to 10.1 seconds, for prompts of 1,400 to 8,800 tokens.
- [ ] **Quality of `openai/gpt-6.1-terra`.** Good on one conversation of 13 messages. Every reading was right (replied or not, what the reply said, whether staff must act), also for a reply of 29,000 characters with its point at the end. It wrote no answer to four of eight emails and passed them to a person, each time because the firm's records could not confirm what was asked. Weak point: each of its four answers ended by asking for news of a delivery that the other attorney had already reported, twice after they had written that it was signed for. Untried: answers that need matter data (the trial account has no custom fields), a week of real mail, and the cost per day. Later the same day, with custom fields on the matter: asked for the title company and for the lender attorney, it answered each from the matter's field, and asked for the staff's special instructions it wrote nothing and passed the email to a person. The weak point had a cause of ours: the firm's one set of instructions describes a reminder ("ask for an update") and was given to answers too. The answer prompt now says that an answer is not a reminder (`replyTask`); the next real answer was one sentence with no request in it.
- [ ] OpenAI's list of models. Which of its models are for chat is guessed from their names (`ai/models.go`).
- [ ] Ollama's context length is at least the firm's "context tokens". Ollama cuts a longer prompt without saying so, and its default is 4,096 tokens on a small graphics card. The prompts of the test were 1,250 to 1,530 tokens.
- [ ] Proper AWS sign-in for Bedrock. Today a long-lived key is used.

**Deployment**

- [ ] HTTPS through a real proxy.
- [ ] A managed PostgreSQL with TLS.
- [ ] Ollama with a real model in the Compose profile.
- [ ] The alert webhook against a real receiver.
- [ ] `deploy/restore --replace` over existing data, and `deploy/change-secret-key.sql` on a database that holds encrypted tokens.

---

## 4. Waiting for the firm

The build chose a careful default for each. The numbers are the PRD's questions (section 16).

| Question | Default in the build |
|---|---|
| 10: is a label on the answered message acceptable? | Yes, because Gmail cannot label a draft. |
| 23: reminders for bank-closing matters? | No reminders. Their emails are still answered. |
| 25: remind every working day, or every three to four days? | Every working day the task is due or overdue. |
| 16, 17, 18: days, holidays, 7:00 PM | Monday to Friday, adjustable. Holidays are not excluded. 7:00 PM is closed. |
| 14: thresholds | Match 0.8. An answer the AI is less than 0.7 sure of goes to a person. |
| 15: anything automatic after the pilot? | Since 25 December 2026 a firm can switch on the sending of reminders and of answers that passed every check (PRD 1.4, FR-09). Nothing changes in Clio without a person. |
| 19: who gets alerts? | The audit log, the program's log, and one address the installer sets. |
| 20, 22: how long is data kept? | Everything is kept. |
| 21: access per matter? | No. Two roles: administrator and staff. |
| New: should a reply to a follow-up that is not due yet be reported at once? | No. The reply feature answers it at once; the monitor reports it on the due day. |
| New: should the monitor delete its unsent reminder when the person replies? | Yes ([DECISIONS.md](DECISIONS.md) 2.5). |

---

## 5. Open against the PRD

Found by a line-by-line check of the build against PRD version 1.2 on 23 December 2026, and updated since.

**Closed on 24 December**

- [x] Clio field names, attorney roles and the Gmail interval have a screen (Settings, "Clio and Gmail").
- [x] Mailboxes can be added, renamed, removed and chosen for reminders on the Connections screen.
- [x] The AI evaluation can be started from the Settings screen, and its result is saved and shown.
- [x] The audit record of each reminder draft names the instructions version and the model.
- [x] A proposed call task is withdrawn when the person replies.

**Open in automatic sending (PRD 1.4)**

- [ ] **Not tried with a real mailbox.** Whether Google's `gmail.modify` permission really sends a draft, what Gmail does with the label, and how a hosted model's answers fare against the checks, is unknown until the test with the two test mailboxes (section 3).
- [ ] **The system's email is not marked as automatic.** An `Auto-Submitted` header would tell other programs not to answer it. It would also stop out-of-office replies to reminders, which staff want to see. The owner or the firm decides. Until then the system's own limits are what stops an exchange with a program ([DECISIONS.md](DECISIONS.md) 14.5).
- [ ] **No waiting period** between a draft and its sending, as a chance to stop it. Not asked for, not built.
- [ ] **Public holidays are unknown.** The business hours are days of the week and hours. An email can go out on a holiday that is a working day in Settings.
- [ ] **The words that hold an answer back are a short English list** (wire, bank, account, routing, IBAN, SWIFT, payment), and the limits are fixed numbers: one answer a day in a conversation, three a day to one address, fifty a day for a firm. They hold back many harmless answers. A firm cannot change them.
- [ ] **A conversation can end up with both labels.** An answer the system sent carries "Email Replies"; a later reminder in the same conversation labels it "Task Draft (Clio)" as well. FR-08 asks for exactly one.
- [ ] **A reminder draft whose job died before its draft was written down is not sent** and is not known as the system's. It stays in Gmail for staff. This errs on the safe side.
- [ ] **An answer whose sending fails** (Gmail refuses, or the firm closes at that moment) **is not tried again by itself.** It becomes a review item, and approving it sends it.
- [ ] **Clio is not read again between the AI's answer and the sending of an answer.** It is for a reminder.

**Still open, most important first**

- [ ] **An email about a matter the system does not know is skipped.** Our copy of Clio holds matters with an open task due within 60 days. An email about any other matter gets no draft and no review item (PRD FR-05). From the code, the same holds for a matter that was opened in Clio since our copy was last refreshed; no test covers that. Where: `backend/internal/sync/clio.go`, `backend/internal/replies/match.go`.
- [ ] **Tasks with no due date are never read.** A follow-up task without a date never reaches the report (PRD FR-03, section 11). Where: `TasksDueBy` in `backend/internal/clio/api.go`.
- [ ] **The AI's reason and evidence are checked and then dropped.** They are not stored and not shown on the review screen (PRD Workflow E step 2). The follow-up monitor also ignores the AI's "missing or conflicting" list.
- [ ] **No retention period and no deletion** (PRD section 8, question 22).
- [ ] **No access per matter** (PRD section 8, question 21).
- [ ] **A call task cannot be edited before approval,** only approved or rejected (PRD Workflow E step 3). Approving does not read Gmail again; the monitor withdraws the proposal within minutes of a reply, during business hours.
- [ ] **Matter notes and task updates** are named in FR-02. The Clio connector can add a note; no feature does. Task updates are not built.
- [ ] **The office-hours notice with dates** (FR-12) is not built. There is one fixed footer.
- [ ] **AI numbers have no screen.** Tokens, time and failures per call are stored in `ai_calls` and shown nowhere (PRD FR-11).
- [ ] **The matching threshold is not a firm setting** (FR-05).
- [ ] **The web app shows New York time** for every firm. The backend uses each firm's own timezone (FR-13).
- [ ] **The daily report screen shows the latest day only.** The API accepts a date.
- [ ] **Only tokens and keys are encrypted by the application** (PRD section 8).
- [ ] **A mistyped field name for "dead" or "bank closing" is not noticed.** Nothing compares the names with Clio.

**Different from the PRD on purpose** (recorded in PRD 1.3 and in [DECISIONS.md](DECISIONS.md))

- The label is on the answered message, and the sent message is not labelled.
- An answer goes to the sender only. A reminder goes to the recipients of the firm's last message.
- Clean drafts are only in Gmail, not in the review screen.
- Clio is read during business hours only.
- Only follow-up tasks are analysed, not every new or changed task.
- Two table names differ from PRD section 10: `matter_custom_fields` (the PRD has `task_custom_fields`) and `review_items` (`ai_recommendations`).

---

## 6. Open in the follow-up monitor

The monitor was reviewed on 24 December 2026 by a reader who had not written it. Ten findings were fixed the same day, each with a test. These remain:

- [ ] **A worker that is killed outright leaves its job marked as running for about an hour.** Until the queue rescues it, the follow-ups it was looking at wait. A normal stop has no such gap. A shorter rescue time in `backend/internal/queue/queue.go` would close it.
- [ ] **A note written in Clio after the reminder was drafted is not noticed that day.** Clio lists notes apart from the matter, so they are not part of what the monitor compares.
- [ ] **The label stays on a conversation after its reminder was taken back.** The Gmail connector has no call to remove a label.
- [ ] **A review item is not closed when its problem goes away.** After staff correct a task in Clio, the old item "it is unclear who a follow-up task is about" still waits until someone marks it.
- [ ] **A tool outage in the monitor raises no alert of its own.** The report shows the error, and the connection alerts cover lost access. An alert that reads the report's errors is missing.
- [ ] **One look can read up to 25 conversations** to find the right one for a person the firm writes to often. With mail arriving every two minutes in one follow-up's conversation, that is repeated each time.
- [ ] **The table is still called `daily_runs`.** It holds one row per firm per day: that day's report.
- [ ] **The firm's own sent messages do not bring a follow-up back.** Only incoming mail is recorded. A sent reminder is counted at the next look that happens for another reason, or the next day. For the same reason a follow-up whose first email the firm writes later in the day is reported as "no conversation found" until the next day.
- [ ] **A connected mailbox is not looked at until the next look at Clio,** up to 15 minutes later. Connecting it starts nothing by itself.

Found on 24 December 2026 in the test with real accounts and a real model:

- [ ] **A follow-up that was handed to a person is not looked at again that day,** unless its task changes in Clio or mail arrives in its conversation. After an administrator corrects the instructions, or the AI is reachable again, nothing tries it again, and the review item has no "try again". In the test the look came back only after the task's due date was changed in Clio.
- [ ] **A reminder draft stays in Gmail when the other party has replied and the AI could not judge the reply.** The backend knows that a message arrived after the firm's last one. Whether the reminder is then taken back without a judgement is for the owner to decide. In the test the report said "Check the conversation", and the reminder and the answer both sat in the conversation as drafts.
- [ ] **While a look waits for the AI, our copy of Clio is not refreshed,** because the day counts as running (`followUpsRunning` in `backend/internal/sync/tick.go`). With a fast AI that is seconds. With a slow or unreachable one it was 12 minutes at a time, and the Connections screen showed an old "last successful check" for Clio.
- [ ] **The firm has one instructions text for reminders and for answers.** The sample text speaks of reminders only, and the answer a real model drafted read like a reminder.
- [ ] **The Clio card has no "connect again" while Clio is connected.** To have the permissions checked again, an administrator must disconnect first.

---

## 7. Open in security

[SECURITY.md](SECURITY.md) has the full list with the code locations. The main open items:

- [ ] The sender check and the hidden-text check have met one genuine reply and 19 unrelated messages, no more (section 3 above). How much genuine mail they hold back is not measured.
- [ ] No outside security review and no penetration test. The reviews so far were done by reading the code.
- [ ] Dependencies were not checked for known vulnerabilities.
- [ ] No limit on sign-in attempts or on requests. No security headers are set by the web app.
- [ ] On an installation with several firms: another firm's unaccepted entry for an address stops the right firm from adding it.
- [ ] On an installation with several firms: several misbehaving firms together can still fill the AI workers.
- [ ] The failed jobs screen shows a job's raw error text to the firm's administrator.
- [ ] No key rotation procedure was run against real data.
- [ ] Google's verification of the app, required for a hosted version, has not been started.

---

## 8. Smaller things

- [ ] `firms.ai_evaluated_at`, `firms.ai_evaluation_passed` and `firms.last_daily_run_on` are leftovers. The first two are unused.
- [ ] `rules.LabelKey` has no caller outside tests.
- [ ] The review item screen has no loading state (on purpose: an unknown item must answer 404).
- [ ] The same email in two connected mailboxes gets two drafts.
- [ ] A failed sign-in returns to the daily report, not to the page the person wanted.
- [ ] Reconnecting Clio with a different Clio account is accepted. It would mix that account's tasks into our copy.
- [x] An item of the monitor that a later look no longer raises is withdrawn (`followup.withdraw`, 28 December 2026). Before, every reply in a conversation left its own "replied to a follow-up" item, and "it is unclear who the task is about" waited on after staff had corrected the task.
- [ ] The day's report keeps a follow-up's earlier line when its matter is set aside later the same day: "Skipped: the matter's DEAD field is Yes" stood beside "No email conversation was found" for the same task (28 December 2026).
- [ ] A firm has one set of instructions, used for reminders and for answers. The sample text describes a reminder only. Two texts, or one that covers both, would be clearer than the rule now in the answer prompt.
- [ ] An answer draft that was not used stays in the conversation beside a newer one. After the test of 28 December three drafts sat in one conversation.
- [ ] A skipped email leaves no record of why: 36 of the 37 messages skipped on 28 December 2026 have no audit record.
- [ ] Two `scripts/dev up` at the same moment both start a web app. The second fails on the port, and its process number is the one saved, so `scripts/dev status` says "not running" while the web app answers.
- [ ] Only a mailbox that was never connected can be removed.
- [ ] A firm added with `add-firm` has no instructions for the AI. Until an administrator saves a version in Settings and makes it active, the AI is not used and the daily report says so. Found on 24 December while setting up the trial.
- [ ] The browser tests (`web/e2e`) run on the demo, which has one connected mailbox, no sign-in and one administrator. So no browser test covers: choosing the mailbox that sends reminders, creating a missing label, checking a draft, choosing a matter for an unclear email, a real sign-in, and what staff see. The API under each of them is tested.
- [ ] The browser tests need a fresh copy for every run (`web/e2e/stack reset`), and a run that crosses midnight in New York fails. Rejecting a call task and the Failed jobs screen are in a second part that takes about eight minutes more (`second-copy.spec.ts`).
- [ ] The end-to-end tests stop the program in the normal way, never with a hard kill, and their Clio outage is a short one.
- [ ] Two helpers of the end-to-end tests belong in `internal/testkit`: holding a stand-in's answer back (`hold`, `loseAnswer`) and a second firm (`secondOffice`), both in `backend/e2e/setup_test.go`.
- [ ] No measurement against the PRD's performance targets (section 8).
- [ ] Unused dependencies of the admin template are still in `web/package.json`.
- [ ] The demo firm is closed for the last minute of each day, because business hours cannot end at 24:00.

Seen on 24 December 2026 by the engineers who wrote the new tests. No document settles them, so they are not counted as faults:

- [ ] `rules.DecideMatch` compares a difference of scores with 0.1 in floating point. 0.9 against 0.8 gives a little less than 0.1, so a match that is exactly 0.1 ahead goes to a person although DECISIONS 3.4 says it may be used. It errs on the careful side.
- [ ] `core.ParseDate` reads only the first ten characters, so "2026-12-24abc" is taken as a date.
- [ ] The message for a user's name says "Keep it under 100 characters", and the code accepts exactly 100.
- [ ] A Gmail client that a worker opened before a disconnect goes on working with the access token it holds in memory until that token expires, if Google did not confirm the withdrawal. It can never renew it.
- [ ] Creating a label can answer 409 `in_progress`, which `routes.go` does not list.
- [ ] The stand-in Clio cannot replace a related contact or delete a task, so tests of those cases wrap the connection instead.

Seen on 25 December 2026 in the second round of tests. Again no document settles them:

- [ ] A firm that `add-firm` put in a timezone outside the form's seven can open Settings, and the form shows its timezone. To save other business hours its administrator must choose one of the seven.
- [ ] Saving business hours wakes every sleeping job of the firm, also one that waits for a rate limit. Each makes one early request.
- [ ] The web app's `safePath` lets a path with an encoded double slash (`/a%2F%2Fb`) through, and the API then refuses it. The visitor sees the general sentence. It needs a broken or crafted link.
- [ ] Every error that Google or Clio returns when an account is connected is shown as "You did not agree to the access", not only a refusal.
- [ ] In the AI provider form, a fault in the address is not shown while a number field is empty or not a whole number. It appears once the number is corrected.
- [ ] A review item that is already decided still shows Approve and Reject when it is opened by its address. Pressing one is refused.
- [ ] Several buttons on one screen share a name ("Disconnect", "Remove"), so a screen reader gives no hint which row each belongs to.
- [ ] River's own daily reindexing is switched off (`queue.go`, `ReindexerSchedule`), and no test would notice if that line went.
- [ ] No test breaks the SQL of a migration on purpose. The database functions for sessions and the row-level security policies are tested by what they let through and refuse.

---

## 9. The order to go live

1. Commit the work (section 2, item 2).
2. Connect the AI provider and run the evaluation. Read ten drafts yourself.
3. Create the Google project and the Clio application. Fill in `.env`. Sign in, connect a test mailbox and the firm's Clio.
4. Work through section 3 on the test mailbox. Start with the two sender and hidden-text measurements.
5. Get the firm's answers (section 4) and set the Clio field names in Settings.
6. Close the first two items of section 5: unknown matters and tasks without a date.
7. Pilot with the firm, with a person checking every draft. Measure what the PRD's section 14 lists.
8. Before a hosted version for several firms: Google's verification, an outside security review, a retention policy, and the open items of section 7.

---

## 10. Cost of the build

Tokens used by the AI agents that built and reviewed the product. The integrating session's own use is not included.

| Round | Agents | Tokens |
|---|---|---|
| Research | 4 | 489,224 |
| 1: rules, Gmail, Clio, AI connectors | 4 | 659,710 |
| 2: sync, follow-up, API, web app | 4 | 1,113,167 |
| 3: email replies, sign-in, deployment | 3 | 1,020,828 |
| 4: security review, check against the PRD | 2 | 801,363 |
| 5: review fixes and missing settings screens | 3 | 731,959 |
| 6: monitor review, three documents | 3 | 964,088 |
| 7: end-to-end tests | 1 | 526,437 |
| 8: Google's and Clio's setup steps, read from their documentation | 2 | 136,840 |
| 9: tests of the backend, package by package | 4 | 1,550,249 |
| 10: whole-product, web and browser tests, and a checker that broke the code on purpose | 4 | 1,637,489 |
| 11: the knowledge graph (graphify) brought up to date: two readers of the changed documents | 2 | 418,144 |
| 12: automatic sending: a safety review (352,014), the screens with their tests (290,291), and tests with deliberate breaks, written against the first version (438,472) and brought in line with the fixed one (570,118) | 3 | 1,650,895 |
| **Total** | **39** | **11,700,393** |

A first attempt at the end-to-end tests was stopped on 24 December, when the daily run was replaced by the monitor. Its use was not reported and is not in the table.
