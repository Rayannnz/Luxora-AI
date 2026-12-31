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
15. [The conversations of a matter](#15-the-conversations-of-a-matter)
16. [One place for the firm's daily work](#16-one-place-for-the-firms-daily-work)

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

- **Decision:** a reminder is possible on every working day on which the task is due or overdue. Holidays are not excluded. 7:00 PM counts as closed.
- **Why:** these are PRD questions 25, 17 and 18, which the firm has not answered. Each choice is the careful one or the PRD's own default.
- **Changed on 29 December 2026:** question 23 is answered. Bank-closing matters get reminders: see 2.14.

### 2.12 Arriving mail has a follow-up looked at no more than every two minutes, and each message is judged once

- **Decision:** a look that arriving mail asks for within two minutes of the last one waits. A look that staff caused, by a change in Clio or by approving a call task, does not wait. A message that the AI found to be an answer stays one at every later look, and a message it found to be beside the point is not sent to the AI again.
- **Why:** found by a review of the monitor on 24 December 2026. Someone who writes into a conversation every few seconds could otherwise have the AI asked each time, and the AI could judge the same message differently on a later look.
- **What would change it:** nothing foreseen. Two minutes is short enough that a real reply is still handled at once.

### 2.13 No request for a look is lost

- **Decision:** the conversation of a follow-up is written down before it is read for the decision. A message that arrives during a look raises a counter on the follow-up; a look that ends with an older counter saves nothing and starts over. The scheduler's tick gives every follow-up that waits without a job its job back.
- **Why:** the job queue allows one job per follow-up, and a request that arrives while that job is ending adds none. Without these three steps a reply could arrive unnoticed until the next change in Clio.

### 2.14 A matter is followed up from one mailbox, chosen by a Clio field

- **Decision:** a firm has one default mailbox, and any mailbox can name Clio matter fields that it handles. A matter with Yes in such a field is followed up from that mailbox: its conversation is looked for there and its reminder is written there. Every other matter is followed up from the default mailbox. A bank-closing matter gets reminders once a mailbox claims it, and is skipped until then. `rules.FollowUpMailbox` decides, for the check of the tasks and again for each look.
- **Why:** the firm answered PRD question 23 on 29 December 2026: bank closings are to be reminded, from the mailbox that is responsible for them. Staff write about a matter from one mailbox, so the conversation is in that mailbox and nowhere else. A reminder from another mailbox would start a second conversation.
- **Why a field and not a list of matters:** the firm already marks bank closings with a matter field in Clio. Nothing is typed twice, and a new matter needs no setting. The field names are the administrator's own, so the rule also serves a firm that divides its work differently.
- **Two mailboxes claim one matter:** nothing is drafted and a person looks. The API refuses the same field on two mailboxes, so this needs two different fields with Yes on one matter.
- **No second reminder:** there is one follow-up for each person and matter on a day, so it has one mailbox. One that has its reminder draft for the day keeps its mailbox until the next day, whatever is changed in Settings or in Clio. One without a draft moves at the next check and forgets the conversation of the old mailbox.
- **What the monitor remembers about a conversation goes by mailbox and id.** Gmail's ids of conversations and messages are unique within one mailbox only. The reminder's key in the ledger, the reminder history and the replies judged to be beside the point all carry the mailbox since migration `0740`. Found by the tests with two stand-in mailboxes, whose first conversations have the same id: the reminder in one mailbox counted as the day's reminder for the other.
- **A mailbox that is not connected still claims its matters.** The report then names the mailbox to connect. Falling back to the default mailbox would start the second conversation that the rule exists to prevent.
- **Not changed:** an answer to an email about a bank-closing matter still stays a draft where answers are sent (14.4). The firm approved reminders.
- **Limit:** a mailbox claims matters by a yes/no field only. Another test, such as the practice area or the responsible attorney, needs a table of rules.
- **Not verified:** two connected mailboxes were never tried with real Gmail. The tests use two stand-in mailboxes.

### 2.15 An AI that cannot be reached is asked once a look, not five times

- **Decision:** when the AI provider cannot be reached (`ai.ErrUnavailable`: no connection, or a server error), the follow-up is reported as not processed after the first attempt, and the next look, a quarter of an hour later, tries again (2.6). Every other failure of a tool keeps its five attempts within minutes.
- **Why:** every attempt reads Clio and up to 25 of the person's conversations from Gmail before it comes to the AI. On 29 December 2026 the AI's address was wrong for a day on the installation with the first real mailbox. Nine follow-ups made about 180 attempts an hour, four at a time, and Gmail answered "too many requests" to the review screen: four of seventeen review items did not open.
- **What it costs:** after a short outage of the AI, that follow-up's reminder draft comes up to 15 minutes later. Answers to incoming email keep their five attempts: such a job reads one conversation.
- **The report says** "The AI provider could not be reached. The next check tries again. If this stays, an administrator checks the AI provider in Settings." It no longer says "also after trying again", which would not be true.
- **Not enough by itself:** this takes away four of five attempts during an outage of the AI. The first attempt of each look still reads as much, and nine follow-ups at one look already use more than Gmail's allowance for a minute (5.6).

### 2.16 The number of reminder days before a call is the firm's own

- **Decision (the owner's, 29 December 2026):** after how many reminder days a call task replaces the next reminder is a setting of each firm, from 1 to 10 (`firms.reminder_days`, migration `0820`). Every firm starts with three, the number it was fixed at. An administrator changes it in Settings, on the Email format tab, beside the rule for a follow-up task's name.
- **Why 1 to 10:** with none, staff would be told to call before anyone was reminded once. Ten reminder days are two working weeks; more than that is a firm that does not want call tasks, which is another setting nobody asked for.
- **One rule decides, with the firm's number.** `rules.Decide` takes it; a number below one counts as three, so that a firm that was not read cannot be called at once. A reminder's line in the daily report carries the number it was written under ("2 of 5"); a report saved before the number could be chosen is answered with three.
- **A change counts at the next check, not the next day.** The number is part of what the monitor compares for a follow-up, as a changed task in Clio is (`fingerprint`). So within 15 minutes every follow-up is looked at again with the new number. Three is left out of that comparison, so an upgrade to this version does not have every follow-up looked at again.
- **Lowered:** a follow-up that already has that many reminder days gets the proposal for a call task. A reminder draft that was written earlier the same day stays in Gmail, and the day's report keeps its line beside the call task.
- **Raised:** reminders go on. A proposal that still waits in Review is withdrawn, and the audit log says why: a person who approved it would have staff call somebody who is still being reminded. A call task that was already approved stays in Clio.
- **Seen with the real accounts the same day:** the number was set to one, and at the next check the follow-up with one reminder day got its proposal. It was approved, and the task stood in Clio once, with its priority, its due date and the assignee of the original task. That was also the first task this product created in a real Clio.

### 2.17 A custom reminder for one task holds the everyday reminders back until its day

- **Decision (the owner's, 31 December 2026):** "normally general everyday reminder runs but if staff has set a custom reminder the every day reminders disables until that date comes and reminder is sent for that". On the Tasks screen a person sets a day for one follow-up task, by a calendar date or as "in N days", which only fills the same date. Until that day the task gets no everyday reminder and no call task, and the daily report says "Waits for the custom reminder of Jan 5, set by <name>". On that day, or on the next working day when the firm is closed, the reminder is written as every reminder is. From the day after, the everyday rule goes on as before (`task_reminders`, migration `0880`).
- **One reminder, not a repeat.** Asked what the number of days means, the owner chose "once, N days from today".
- **Only the last step of the rule changes.** `rules.Decide` gets one more input, "this is the task's custom day": where the count of reminder days would lead to a call task, a reminder is written. Everything that stops a reminder on another day stops it on this one: the person has replied, staff wrote that day, a newer message cannot be relied on, a check could not be made. The custom reminder then stays open and is tried again on the next working day.
- **It is sent as every reminder is** (14.6): a draft, or sent when the mailbox's switch is on, through the one place that sends. No new way to send was added. A reminder that was to be sent and could not go out keeps the custom reminder open, so it goes on the next working day and no call task takes its place.
- **Only tasks that are due or overdue.** Those are the ones the monitor reads from Clio. A task that is not due yet is not reminded before its due date; the firm can move the due date in Clio.
- **"Lexora follows this task"** is tested with the monitor's own rules on our copy of Clio's tasks (`rules.IsFollowUpTask`, `rules.FollowUpMailbox`), so the Tasks screen asks Clio no more than before. A task Lexora does not follow has no button, and the API answers 409 with the reason. An unknown task and a task of a mailbox the person may not see get the same 404 (11.6).
- **What is already there stays.** A reminder draft written earlier the same day stays in Gmail and in that day's report, as when the firm lowers its number of days (2.16); the window says so. A draft that still waits on the custom day counts as the reminder, and no second one is written. A proposed call task that waits in Review is withdrawn, and the audit log says why; other items of the task, such as a reply that needs someone, stay.
- **Several tasks of one person on a matter:** a task that waits is left out, and the others are reminded without it. When its day comes, the follow-up gets one reminder.
- **The report on the custom day** has the ordinary line under Reminders with "Custom reminder of Jan 5, set by <name>". Past the firm's number it reads "4 of 4", never "4 of 3".
- **A change counts at the next check.** Setting, moving and removing a reminder clear the follow-up's stamp (2.2) and have the monitor look at its next tick. Each is one line in the audit log. Setting the same date again does nothing.
- **A reset clears the custom reminders (8.6). Deleting a mailbox keeps them:** they are about a Clio task, not about a mailbox.
- **Only against the stand-ins so far.**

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

### 4.5 Who sent one of the firm's emails is said only on proof

- **Decision (29 December 2026):** `rules.Attribution` names the person behind an email only for mail with Gmail's SENT label in a mailbox the firm connected, and only from these, strongest first: the ledger (the system sent it, after a named person approved it or by itself), Gmail's mark of a delegate, and a mailbox whose address is one user's own. Otherwise the answer is "unknown", with the address it was sent from. Nothing is stored: it is worked out from the message's headers, the firm's users and the ledger each time a conversation is shown (`api/messages.go`).
- **Why not the From line or the signature:** both hold what somebody typed (4.1). A name there is no proof, and a wrong name in a law firm's record is worse than none.
- **Delegation:** the client's staff sign in as themselves and send from the firm mailbox as delegates. Gmail then writes the delegate's address into the message (`X-Google-Sender-Delegation`, and the `Sender` header). The first header is not in Google's documentation: it is read as people report it, and one real delegated email must confirm it (TASKS.md, section 3). The firm or the mailbox's owner can switch this mark off in Gmail; then the person is unknown. With "send mail as", Gmail writes the mailbox's own address as `Sender`, which names no other person.
- **Mail that arrived names nobody,** whatever its headers say: anyone can write a header.
- **The people that can be named** are the firm's users. Google verified each address at sign-in (11.1). A delegate who is no user is shown by address, "not a user of this workspace". A removed user keeps their name on old email.
- **Not read:** the list of a mailbox's delegates (Gmail gives it only to a service account with domain-wide access), Google's audit log and the Workspace directory. All three need the firm's Workspace administrator.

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

### 5.6 A page waits a moment when Gmail says "too many requests", and the log names the limit

- **Decision:** a screen that reads a conversation from Gmail (a review item, a matter's conversations) asks again after one second and after two when Gmail refuses for too many requests. Only after the third refusal it shows "Gmail could not be reached". A job in the worker does not do this: it waits as long as Gmail asks, or a minute.
- **Why:** the worker reads the same mailbox as the screens, and Gmail refuses both when the mailbox's allowance is used up. A person who opened a page would rather wait three seconds than read an error (29 December 2026, see 2.15).
- **The log names the limit.** `gmail.RateLimitError` carries the status and Google's reason as code words, and "too many at once" for the limit on requests that run at the same time. Google's own sentence is looked at for that one word and never copied, because it can hold private text. Before, the log said only "rate limited", and which limit it was had to be guessed.
- **What the log then said:** in the first minute with the new line, the real mailbox refused three follow-ups in one second with `403 rateLimitExceeded`. That is the allowance of requests in a period of time, not the limit on requests at the same time.
- **Gmail's allowance, as Google documents it since 1 May 2026:** 6,000 quota units a minute for one mailbox in one Google project. Reading one conversation in full (`threads.get`, which is how `gmail.Client.Thread` reads) costs 120 units, a search 10, and a refused request still counts. So one mailbox can be read 50 conversations a minute, by the worker and the screens together. The code was written when a conversation cost 10 units.
- **Limit of this decision:** the allowance is counted by the minute, so three seconds help only when a little of it has come free. While the worker has used the minute up, the page still shows the error.
- **Open:** the monitor reads up to 25 conversations for one follow-up (`maxThreads` in `followup/thread.go`), which is half a minute's allowance, and four follow-ups run at a time. It must read less or pace itself under the allowance, and leave a share for the screens. See TASKS.md.

### 5.7 Deleting a mailbox deletes its data

- **Decision (the owner's, 29 December 2026):** an administrator can delete a Gmail mailbox that is not connected, and the system then keeps nothing about it. Its review items with their approvals, the emails it noted, its conversations with the AI's context and any request for a new conversation made from them, its follow-ups with their reminder history, its lines in the stored daily report of every day, the record of what was drafted, sent or labelled in it, its labels' ids and the staff limits to it all go in one transaction (`forgetMailbox` in `internal/api/forget.go`). Nothing is changed in Gmail: drafts and labels stay there.
- **What was decided before:** only a mailbox that was never connected could be removed, because the rules recognise the firm's own older messages by a mailbox's address and its emails hang on its row. That is now the administrator's choice, and the question on the screen says what goes.
- **The consequence that stays:** older emails sent from the deleted address are no longer recognised as the firm's own in the conversations of other mailboxes. They count as mail from outside there.
- **The default mailbox** can be deleted only while no other mailbox is connected. Otherwise that one is made the default first, so that the matters which no mailbox handles are not left without a mailbox by an oversight. A firm can end with no mailbox at all; the next one that is added is the default.
- **The record of what was done has no column for the mailbox.** A row of `action_executions` counts as the mailbox's when it names the mailbox (a label, a draft that began a conversation), one of its review items or their approvals, or one of Gmail's ids that the system knows from this mailbox and from no other. Gmail's ids are unique within one mailbox only, and the record is what keeps an action from being done twice, so a row that another mailbox could own stays. With real Gmail no two mailboxes share an id; the stand-ins do.
- **What stays until a reset (8.6):** the audit log, which gets one line with the counts, the system's copy of Clio, and review items that name no mailbox because they are about a Clio task only.
- **The stored daily reports are rewritten.** A report's lines name matters and people, and each line names its mailbox. `core.DailyReport.WithoutMailbox` takes the mailbox's lines and its share of the counts out of each day's report and out of the part that the day's check wrote.

### 5.8 Disconnecting can delete the mailbox in the same step, when the person chooses it

- **Decision (the owner's, 30 December 2026):** the question that Disconnect asks about a Gmail mailbox has a second answer, "Disconnect and delete data". Plain "Disconnect" stays the first answer and keeps everything: disconnecting is often temporary, because Google ends the access of an app in its Testing state every 7 days, and deleting cannot be undone.
- **It is the two requests that exist, one after the other:** `POST /v1/connections/{id}/disconnect`, then `DELETE /v1/connections/{id}`. There is no second way to delete (5.7), and the API has no request that does both. The web app's function for it (`disconnect-and-remove.ts`) is not a Server Action: each Server Action reaches one endpoint, and a test holds that.
- **The second answer is offered only where the delete would be allowed.** `canRemoveOnceDisconnected` in `GET /v1/connections` is the rule of 5.7 asked beforehand: any mailbox that is linked, except the default one while another mailbox is connected. Clio never has it. The API still decides at the delete.
- **When the disconnect works and the delete does not,** the mailbox stays disconnected with its data and its Delete button, and the person reads exactly that, with the API's reason. A refused disconnect deletes nothing.
- **The audit log gets both lines,** `integration.disconnected` and `mailbox.removed`, as for the two steps done by hand.
- **The question says** "Deleting the mailbox deletes its data", what goes, that nothing changes in Gmail and that it cannot be undone.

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

### 8.6 An administrator can reset the firm's data, and the reset empties the audit log

- **Decision (the owner's, 29 December 2026):** `POST /v1/settings/reset-data` deletes a firm's work: the daily reports, the follow-ups and their reminder history, the review items and approvals, the noted emails and their matches, the conversations of matters with the AI's contexts, the copy of Clio's tasks, matters, contacts and fields, the record of what was done, the AI call records, and the audit log. Users and sessions, the firm's settings, the instructions, the AI evaluation, the connections with their labels and the staff limits stay. Nothing is changed in Gmail or Clio.
- **Why:** an installation moves from one set of accounts to another, or from a trial to real work, and must start with an empty dashboard without a person at the database.
- **Why the audit log too:** its lines hold review titles and mailbox addresses of the data that is being removed. The owner chose an empty log over one that still shows the old data. Afterwards it holds one line: who reset the data, when, and how much went. This is the one exception to "nobody can erase the record of what was done", and it is why the reset is for administrators and asks first.
- **How the audit log is emptied:** the program's role may still neither change nor delete an audit line. Migration `0800` adds one function, `clear_audit_events()`, that runs with the owner's rights and removes the lines of the caller's firm only. Outside a firm's transaction it removes nothing (`db.TestAResetEmptiesOnlyTheOwnAuditLog`).
- **Sending is switched off for every mailbox.** After a reset the system no longer knows which reminders it wrote, on which day of the three, or what it sent, so it writes them again. As drafts they cannot reach a person a second time; an administrator switches sending on again when the firm is ready.
- **Every table is named.** `resetClears` and `resetKeeps` in `internal/api/forget.go` together list every table with firm data, and `api.TestAResetNamesEveryFirmTable` fails for a new table until someone has decided which list it belongs to. A table that was simply forgotten would keep its rows through every reset.
- **Jobs:** the firm's waiting and failed jobs that name a deleted row are deleted. The checks of the mailboxes, the alerts and an evaluation go on. A job that is running at that moment is left.
- **A job whose row is gone ends without an error** (since 29 December 2026). On that day two follow-up jobs that a restart had left marked as running came back twenty minutes after a reset, failed five times each with "no rows in result set", and raised an alert about failing jobs. Nothing was wrong: there was nothing left to do. The same holds for a job of a mailbox that was deleted with its data. The follow-up jobs (`errGone`), the approval job, the answer job and the two conversation jobs each have a test that runs a job for an id that does not exist: it completes at its first attempt and touches neither Gmail, Clio nor the AI.
- **Not undone by anything but a backup.** `deploy/backup` before a reset is the only way back.

---

## 9. Job queue
- **Since 31 December 2026 a reset also clears** the custom reminders of tasks (2.17) and the files that wait for a draft (15.8).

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

### 10.1 The web app is the admin template, in the colours of the owner's Figma sign-in design

- **Decided by the project's owner on 30 December 2026.** It replaces the decision of 23 December 2026, which kept the template's neutral theme after a custom purple glass theme was built and rejected.
- **Decision:** the template's layout and components stay. The default theme takes the colours of the Figma file the owner chose for the sign-in page: blue `#367AFF` for the primary colour, the focus ring and the sidebar's highlight, `#232323` for text, `#E6E8E7` and `#D9D9D9` for borders, and the Inter font. The sign-in page and the "Is this your firm?" page are that design's two columns with its picture, the light blue ribbons. The logo is the file's mark, beside the name Lexora AI. Dark mode keeps the template's dark greys with the same blue. No other colour theme, gradients or glass effects.
- **The surfaces of the dashboard (the owner's request of 30 December 2026: finish the look, do not redesign it):** the pages stand on a light grey canvas (`--canvas`, `#F4F6FA`), which only the dashboard's shell uses, so buttons, fields, dialogs and the sign-in pages stay on white. Cards and tables are white with the template's hairline and a soft shadow. The sidebar and the top bar are white. Muted grey (`#EEF1F6`) is for table header bands, hovers, card footers and grey badges. A blue tint is for what is selected: the page you are on in the sidebar, a chosen option, a menu item under the pointer. Borders are `#E2E6EC`, a little stronger than the Figma value, because they now separate greys. Status colours stay in one file (`status-badges.tsx`): "info" is the brand's blue, and each tone's text reads at 4.5 to 1 or better on its tint and on white. On the daily report each count's icon takes the colour of what the number means today, from the numbers the API already gives. The brand's own blue, the blue of the mailbox icon (`--brand-surface`, which follows `--primary`), fills two things on the daily report, with white text on it: the six cards of counts, and the head of each section with its title and description. The tables under them stay white, and the icon of each count sits in a white chip so that its status colour still reads. The owner chose the solid blue on 30 December 2026, after a pale tint of it (`#EFF4FF`) was tried first and was not what they meant. Known: small white text on this blue has a contrast of 3.9 to 1, as on the buttons. Chosen with the UI UX Pro Max skill: its surface roles for legal products and its rules for data-dense dashboards, without its navy, gold or fonts. Layout, order, text and data did not change.
- **Left out of the design, by the owner's choice:** "Keep me logged in" (sessions end as 11.2 says) and the sign-up page (11.7).
- **Known:** white text on this blue has a contrast of 3.9 to 1, under the 4.5 to 1 that is usual for small text. The logo's mark is the sample brand of a public Figma community file, so others can use it too. The picture is an Unsplash photograph, as its file says.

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

### 10.6 The mailbox switcher narrows the Work screens, by a cookie

- **Decision:** a firm with more than one mailbox has a switcher in the sidebar: every mailbox, or one. The Daily report and the Review queue then show that mailbox's share. The choice is kept in a cookie with a fixed name, and the web app's server sends it to the API as `?mailbox=<id>`. Connections, Settings, Users, the audit log and the failed jobs are always the whole firm's.
- **Why not a copy of the data for each mailbox:** Clio is one account, so the tasks and matters are the firm's. A matter gets its mailbox by a rule (2.14) and an email by where it arrived. One day's report holds every line with its mailbox and each mailbox's counts, and the API narrows it when asked. Nothing is stored twice, so nothing can disagree.
- **What has no mailbox:** the number of tasks read from Clio is the firm's in every view, because tasks are not read by mailbox. A failure of Clio or the AI is shown for every mailbox, a failure of Gmail for its own. A line or an item that names no mailbox, as everything did before migration `0740`, counts as the default mailbox's.
- **Why a cookie and not the address:** the choice must stay when a person goes from one screen to the next, and an address would have to be carried by every link. The cookie holds our id of a mailbox and nothing else.
- **A firm with one mailbox** sees no switcher and no mailbox column.
- **A staff member who is limited to chosen mailboxes** (11.6) has only those in the switcher, and "every mailbox" means all of theirs.

---

## 11. Sign-in

### 11.1 Google, or an email address and a password

- **Decision:** people sign in with Google, or with their email address and a password (11.7). Until 30 December 2026 it was Google only. Signing in does not connect a mailbox.
- **Why:** PRD FR-15. The firm's staff already have Google accounts. The password is for whoever cannot use one here, such as a person who is not on the test list of the installation's Google app.

### 11.2 Sessions

- **Decision:** a session ends after 12 hours without use or after 7 days. Its token is stored only as a hash. The cookie is `HttpOnly`, `Secure` and `SameSite=Lax`.
- **Why:** staff work a day at a time. A stolen database does not give working sessions.

### 11.3 A person accepts the firm first

- **Decision:** at the first sign-in the person sees which firm they were added to and by whom, and must accept. Until then the API refuses everything else.
- **Why:** on an installation with several firms, an administrator could otherwise enrol another firm's employee without their knowledge.
- **With a password (30 December 2026):** a password that an administrator set proves nobody's address, so an acceptance in a session that began with a password is as much the administrator's as the person's. It still counts for that session's kind: it is how a person without a Google account here gets to work at all. It does not count for the address's owner. At their first sign-in with Google they are asked again (`users.joined_with_password`, `sessions.with_password`, migration `0840`), and from then on a session that began with a password cannot answer (`409 confirm_with_google`). The first version of 11.7 let the administrator answer for good; the automated security review of that change found it the same day. Test: `api.TestAPasswordDoesNotAcceptAFirmForTheAddressesOwner`.

### 11.4 A development login for the demo and for development

- **Decision:** when no Google client is set, one setting makes everyone the named sample user. The program refuses it in production, and with it the API and the web app answer only at localhost.
- **Why:** the demo must work with no account.

### 11.5 Each installation brings its own Google and Clio app

- **Decision:** the client ids and secrets are settings of the installation.
- **Why:** PRD question 28 is open, and this choice works in both cases.

### 11.6 An administrator can limit a staff member to chosen mailboxes, and the API holds the rest back

- **Decision (the owner's, 29 December 2026):** on the Users screen an administrator says for each staff member: every mailbox, or a list of mailboxes (`users.all_mailboxes`, table `user_mailboxes`, migration `0760`; `PUT /v1/users/{id}/mailboxes`). A limited staff member gets the daily report and the review queue of those mailboxes only. A review item of another mailbox answers 404 to them, for reading and for deciding, exactly as an item that does not exist. Administrators always see every mailbox.
- **Why:** the work of two mailboxes is not everyone's. The staff of the bank closings need not read the email of the other closings.
- **Where it is enforced:** in the API, by one function (`mayUse` in `api/read.go`) that every staff route about a mailbox's work goes through: `GET /v1/mailboxes`, the daily report, the review list, one review item and a decision. The web app only shows what it is given. A new route that shows or changes a mailbox's work must go through `chosenMailbox` or `itemAllowed`.
- **Everyone keeps every mailbox until an administrator says otherwise,** so the change took nothing from anyone. "Every mailbox" is a flag of its own, not "no rows": a person whose last mailbox is taken away must see nothing, not everything. A mailbox that is added later is theirs only if they have every mailbox.
- **What a limited person still sees:** the number of tasks read from Clio, and a failure of Clio or the AI, because those concern every mailbox (10.6). What names no mailbox is the default mailbox's, so it is theirs only if the default mailbox is.
- **A mailbox connected to another Google account** stays the mailbox of whoever was given it: they see the old account's work and the new one's.
- **What it is not:** access per matter, or a limit on administrators. It does not limit the mailbox itself either: whoever can sign in to the Gmail account reads its mail there.

### 11.7 A password is given by an administrator, and a wrong one is counted

- **Decided by the project's owner on 30 December 2026.**
- **Decision:** an administrator gives a person a password on the Users screen (`PUT /v1/users/{id}/password`): the first one, or a new one for a forgotten one. The administrator tells the person. The person can change it after signing in, with the current one (`PUT /v1/me/password`). Nobody signs up, and no email about a password is sent.
- **Why no sign-up and no "forgot password" email:** the system cannot send a confirmation email of its own. It sends only what `drafts.Send` sends, from a firm's mailbox, for client work (section 14). Without a confirmation, whoever typed a staff member's address first would own that account.
- **What is stored:** bcrypt's hash (`users.password_hash`, migration `0830`), at the library's default cost. A password is 10 to 72 characters, because bcrypt reads no more. It is in no log, audit record, error or job.
- **One answer:** an unknown address, a person without a password, a wrong password and a locked address get the same refusal, `wrong_password`, after the same work. Anything else would tell a stranger which addresses exist.
- **The lock:** five wrong passwords in a row lock the password of that address for 15 minutes (`failed_sign_ins`, `locked_until`). While it is locked no password is looked at, not the right one either. A right password, or a new one from an administrator, starts the count again. The lock is in the audit log. Sign-in with Google is not locked by it. Whoever knows an address can lock its password: that is the price of the lock.
- **A password proves nobody's address.** An administrator who sets one can sign in as that person until the person changes it, and the audit log says who set it. What that means for accepting a firm is in 11.3.
- **Who is signed out:** a new password from an administrator ends that person's sessions, unless it is the administrator's own. Changing one's own ends the sessions in every other browser.
- **Only where sign-in is on:** sessions are read only where the Google client is set (11.4), so the API refuses a password sign-in elsewhere (`not_configured`). An administrator gets their own first password by signing in with Google once. An installation with no Google client has no way to a first password yet: a command for it is not built.
- **Not built:** a limit per caller. Each try costs one bcrypt comparison, and the lock is per address, so many tries against many addresses are not held back.
- **Tests:** `auth/password_test.go` and `api/passwords_test.go` in the backend, `auth/routes.test.mjs` in the web app.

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

### 14.1 Sending is a firm's own setting for each mailbox, and it is off

- **Decision:** each Gmail mailbox of a firm has two switches, "Send reminders" and "Send answers" (`integrations.send_reminders`, `integrations.send_answers`). Both are off for every mailbox, old and new. Only an administrator can change them (`PUT /v1/connections/{id}/sending`), the screen asks before a switch is turned on, and the audit log records who set what for which mailbox.
- **Changed on 29 December 2026 (the owner's decision):** until then a firm had one pair of switches (`firms.send_reminders`, `firms.send_answers`, set in Settings). A firm has several mailboxes with their own staff and their own kind of work, and may let one send while another keeps every email as a draft. Migration `0750` gave every mailbox what its firm had chosen and removed the firm's columns, so nothing began to send, or stopped, by the change. `drafts.Send` reads the switch of the mailbox the draft is in (`Sending.MailboxID`); a sending that names no mailbox is refused. Reminders go by the mailbox the matter is followed up from (2.14), answers by the mailbox the email arrived in. A mailbox that is disconnected and then connected to another Google account starts with both switches off: the firm switched sending on for the account it knew.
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

### 14.8 A new conversation is drafted and never sent by the system

Added on 29 December 2026 with PRD FR-17, as rule 14 of `backend/AGENTS.md` asks for a new kind of email.

- **Decision:** the email that begins one new conversation for a matter (15.8) is always a draft. `drafts.Send` is not called for it, with either switch on or off. A person sends it from Gmail.
- **Why:** it is the only email the product writes that begins a conversation, that goes to people a staff member picked, and whose text a person wrote. None of the checks in 14.3 to 14.6 were made for such an email: they ask whether a reply inside an existing conversation is safe to send unread.
- **What keeps it so:** the draft is created by `gmail.Client.CreateDraft`, which `internal/conversations` calls and nothing else. It is not created by `drafts.Create`, so it has no row that `drafts.Send` would accept. The tests of 14.2 still hold: one caller of `SendDraft`, one send call in the adapter.
- **To change this,** the owner decides, and this entry is rewritten first. Sending it from the product after the confirmation would be a second way to send.

---

## 15. The conversations of a matter

Added on 29 December 2026 (PRD 1.6, FR-17). The firm asked to see when a matter has several email conversations, and to say what they are.
- **Files may be attached to that draft** (the owner's wish, 31 December 2026; 15.8). It is still one draft, and the system still never sends it.

### 15.1 What makes a conversation a matter's

- **Decision:** a conversation in a mailbox becomes a matter's (`matter_threads`, migration `0780`) in four ways, all by rules that already existed or by a person:
  - the reply workflow matched an email of it to the matter, or a person chose the matter in Review (`store.SaveEmailMatch`);
  - the follow-up monitor read it while it looked for a follow-up's conversation, and the firm's own messages in it name the matter's number or its client, and no other matter as clearly (`noteConversations` in `followup/thread.go`). This is the same test that makes a follow-up's conversation count as the matter's (3.3), and it costs no request to Gmail: the conversations were just read;
  - the firm itself wrote in it, and its own words name exactly one matter by number, or its recipient is somebody Clio holds for one matter and no other (`rules.LinkSent`, called for each conversation the mailbox check reads).
- **A subject that looks alike links nothing,** and neither does a name or a domain alone. Such an email goes to Review as an unclear match, as before: that is where "unsorted" mail is.
- **Why a matter number counts in sent mail and not in mail that arrives:** anyone can write a number in an email they send us (3.1). In a message that lies in the firm's own Sent mail, the firm wrote it.
- **One conversation, one matter.** The rules never bring back a conversation that a person took off a matter, and never change a link that a person made or that came from the firm's own words. Only a person does.
- **One link the rules do change: a guess from an address** (31 December 2026, `store.LinkThread`). A conversation that was filed under a matter only because of an address in it moves when the firm's own words name another matter by number, or when it is the conversation of another matter's follow-up. The mailbox check also tries such a conversation again each time it reads it. Why: seen with real accounts that day. Staff made a matter in Clio and wrote to its attorney a few minutes before Lexora read the matter. The attorney was held for one other matter, a closed one, so the conversation was filed there. It stayed there when Lexora knew the new matter, and when the follow-up monitor sent a reminder in it for the new matter. The matter of a conversation must not depend on whether Clio was read before or after the email was sent. An email that arrives moves such a conversation only when the reply workflow itself accepted its match by the matter's number together with a verified sender whom Clio holds for that matter (3.1): the evidence it answers on. A number that a stranger writes moves nothing. What the reply workflow remembers about a conversation (`store.ThreadMatter`, the last accepted match of an email in it) is not changed by any of this.
- **Older mail:** nothing is searched for. A conversation is found when a message arrives or is sent in it, or when the follow-up monitor reads it. The first list of a firm is therefore short, and grows.

### 15.2 What is kept is who and when, never what was said

- **Decision:** for each such conversation the firm keeps its subject, the addresses in it, who of the firm sent in it (4.5), its Message-ID headers, a count and two times (`rules.Summarise`). No body. The Conversations screen reads the emails from Gmail when a person opens a matter, as the review screen does.
- **Why:** PRD section 8: the database holds no copy of the firm's correspondence. A copy could also disagree with Gmail.
- **No name from an email is kept or shown.** The name and the role beside an address come from Clio's contacts of the matter or from the firm's users.
- **An address the firm sent from is the firm's own,** also a send-as alias that no user has. The proof is the message's: Gmail's SENT label (`rules.SentByFirm`). Seen on 29 December 2026 with a real mailbox: an alias counted as somebody outside, so the dialog for one new conversation offered the firm's own alias as a person to write to, and the alias counted as an outside person the conversations had in common. A summary is only written again when a message arrives, so migration `0810` put the existing ones right from what they hold themselves: an address under `senders` is one the firm sent from.
- **One exception, and a short one** (31 December 2026): the files a person attaches to the one new conversation (15.8) are kept, encrypted, from the request until the draft exists or the request ends without one. Nothing else of an email's content is kept.

### 15.3 Every matter with two or more conversations is listed, sorted by how much they overlap

- **Decision (the owner's, 29 December 2026):** the screen lists every open matter with two or more conversations. I advised listing only the overlaps, because several conversations on one matter are normal; the owner chose the full list. So it is sorted (`rules.Overlap`): *high* when two conversations that are going on are with the same outside person and were written from different mailboxes or by different people of the firm, *medium* when they are with the same person, *low* when they are with different people.
- **Two "unknown" senders count as different people:** nothing proves they are the same.
- **Closed and dead matters are left out.**
- **Nothing is stored about the overlap.** It is worked out from the summaries each time the list is read.

### 15.4 What a person can say, and what brings a matter back

- **Decision:** reviewed, keep separate, open again (`matter_conversations`), and for single conversations "not this matter's", which takes the conversation off the matter for good. Each is in the audit log, without a word of the emails.
- **A matter that was reviewed or kept separate is open again when another conversation joins it.** The row keeps how many conversations the matter had at the decision; one more, and the list shows it as open. No job is needed for that.
- **Nothing here changes Gmail.**

### 15.5 The same conversation in two mailboxes is one

- **Decision:** two rows whose Message-ID headers overlap are the same conversation seen from two mailboxes of the firm (`rules.Conversations`). It is counted and shown once, and the page names the other mailbox.
- **Why:** Gmail's own ids differ in every mailbox. Without this, a conversation with two of the firm's addresses in it would always look like two.

### 15.6 The mailbox limits apply

- **Decision:** a staff member who is limited to mailboxes (11.6) sees the conversations of those mailboxes. Of the others they get a number, nothing else. A matter with no conversation in a mailbox of theirs is not there for them: 404, as for a matter that does not exist. They cannot take a conversation of another mailbox off a matter.
- **Access is by mailbox, not by matter.** The product does not read Clio's matter permissions.

### 15.7 The context is the AI's summary, kept with the matter and shown only inside the product

- **Decision:** on request the firm's AI writes what chosen conversations of a matter say (`ai.SummariseConversations`, job `conversation_context`). The text is kept in `matter_conversations` and shown on top of the matter's page, marked as written by AI.
- **It is the one place where the database holds what emails say.** 15.2 and PRD section 8 keep email text out of the database. The context is a summary of it, in the model's words, and so it is as private as the email. It is kept because a slow model needs minutes, and a person must not have to wait on the page or pay for the same answer twice. A new request replaces it.
- **It is never put into an email.** The people of the old conversations differ, and a summary of one conversation sent to the people of another tells them what they were not told. The owner asked for the context "on top in the dashboard", not in the email.
- **The model reads only what can be relied on.** A message from outside without proof of its sender, or with text that a reader may not have seen, is left out, and the page says how many were (the same rule as for every other AI task, 3.1). Drafts are left out.
- **The mailbox limits apply to it.** A person is shown the context only when they may see every conversation it was written from. Otherwise the API answers as if there were none.
- **An answer is saved only for the request it was written for.** The job carries the ids of its conversations, and saves, or marks as failed, only while the matter still asks for exactly those. A model can take minutes. Without this, the answer to a request for conversations of two mailboxes could be saved after a colleague, limited to one of them, had asked for theirs alone, and be shown to them. (Found by the security review on 29 December 2026, before the feature was used.)
- **Nothing depends on it.** With no AI set up, or a model that cannot answer, the page says so and the new conversation works without it.

### 15.8 "Consolidate" means one new conversation, as a draft

- **Decision (the owner's, 29 December 2026):** the word "merge" in the request was a slip. Gmail cannot join conversations. What staff get is one new conversation in a mailbox, to people they pick from the matter's conversations.
- **The old conversations stay as they are.** Nothing is moved or copied into the new one: a copy of an old email in a mailbox would be an email that was never sent.
- **Only people who are already in the chosen conversations can be written to.** The API takes no other address, so a typing mistake or a changed request cannot add a stranger. The mailbox must be one of the firm's that the person may use.
- **One email shows everyone who the others are.** When the chosen people were never in one conversation together, the confirmation warns. The product does not stop it: only the firm knows whether its client, the other side's attorney and the bank may see each other's addresses.
- **The text is the person's own.** The product proposes two sentences and adds the firm's closing line and footer (`rules.NewConversationEmail`). The AI writes none of it.
- **Created once.** `ledger.Do` with a key made of the matter and the moment of the request (`rules.NewConversationKey`), inside business hours. A mailbox without the label Email Replies gets no draft, as everywhere (6.2).
- **Followed until a person acts.** The sweep (`conversations_sweep`) asks Gmail for the draft every two minutes. Sent: the status is "Consolidation completed", the label goes on the sent email, and the conversation is the matter's (`new_conversation`). Deleted: the request ends and the matter counts as reviewed, because a person decided.
- **Known limits.** Gmail cannot be asked whether the draft exists before it is created, so a worker that dies between Gmail's answer and our record leaves a second draft: a person sees both and sends one. A draft that was changed and sent within one sweep may be in a conversation the product never heard of, and then counts as deleted; the mailbox check still notes the sent email under its matter. Neither was seen with a real mailbox.
- **Files can be attached** (the owner's wish, 31 December 2026): up to 10 files, 20 MB in all (20 × 1024 × 1024 bytes), of any type. The window shows each file's name and size, and says at once when they are too many or too large; the API checks the same again. The draft in Gmail carries them.
- **Where the files wait.** The draft is created by a job, inside business hours, so the files must wait somewhere: in `new_thread_files` (migration `0870`), encrypted with the installation's key and bound to the firm, the matter and the position. They are deleted when the request has its draft or ends without one. That rule is a trigger on `matter_conversations`, the first in this schema: a request ends in several places, and a rule that stands once cannot be forgotten by a new one. A reset and the deletion of a mailbox remove them too.
- **How they travel.** Browser to Server Action to API, as a form with the header `X-Lexora-Files: 1`. The API refuses a form without that header, as it refuses everything that is not JSON: any web page can send a form, and no page can add a header without the API's leave. The API reads the form in memory; the library's own reader would write large files to disk unencrypted.
- **How the draft is made.** With files, the draft goes to Gmail as an upload, for which Google states a limit of 35 MiB (its API description of `drafts.create`). For the plain request no limit is stated. 20 MB of files are about 29 MB once encoded.
- **A refusal by Gmail is final.** When Gmail answers 400 or 413 to a draft with files, the request ends with its sentence, and the person asks again without the file: trying the same file again cannot help.
- **File names are untrusted.** They are cleaned before they reach an email header or the audit log: no control characters, no slashes, at most 200 bytes with the ending kept. A type that would be read as part of the email becomes a plain file.
- **The audit log holds names and sizes,** in the line of the request. The program's log holds nothing of a file.
- **Known limits:** if Gmail makes the draft and its answer is lost, the retry makes a second one, as before, and a slow upload makes that a little more likely. If the worker dies during its last attempt, the matter stays on "drafting" with its files until a person decides again. After a change of the installation's key, waiting files can no longer be read: that request fails and says so.
- **Only against the stand-in Gmail so far.** Whether the real Gmail refuses a blocked type when the draft is made or only when it is sent is not known.

## 16. One place for the firm's daily work

PRD 2.0, FR-18 to FR-21. The owner's brief of 30 December 2026 asked for one product in place of three: this one, a separate email dashboard, and a separate workspace with a list of bank closing files. Both other programs were looked at in a browser, read-only, before anything was built.

### 16.1 The features are built here, and the other two programs are left alone

- **Decision (the owner's, 30 December 2026):** the new screens are built in this code. The two other programs keep running and are not touched, and nothing is copied out of them: not their lists of contacts, and not their 560 bank closing files, which are the firm's own to bring over.
- **So the bank closing list starts empty,** and staff type the contact lists in.
- **The look stays:** white sidebar, blue `#367AFF` (10.1). The brief named a dark sidebar, which is the look of the other two programs; the owner chose to keep this one.

### 16.2 The email dashboard has the other dashboard's one rule, and one status

- **Decision:** an email is listed while it is unread, nobody of the firm has answered it, 60 minutes have passed, and it arrived in the last 24 hours (`inbox.ResponseTime`, `inbox.Window`). It leaves when it is read or answered. The one status is "Unread + Unanswered".
- **Why no more statuses:** the brief asked for the existing behaviour and for no invented transitions. The other dashboard has this one status; "read", "answered" and "too old" are there the reasons an email is no longer listed. What happened to an email afterwards is on the Email Replies screen (16.5).
- **The two numbers are fixed in code,** as they are fixed there. A setting when a firm wants others.
- **An email of a newsletter is listed like any other.** The other dashboard does the same, and nothing is sent in answer.

### 16.3 What makes an email answered

- **Decision:** `rules.ReadAnswering` reads a conversation: the last email the firm did not send, and whether the firm sent one after it. The firm's is what carries Gmail's SENT label, or comes from a known address of the firm that Gmail verified (4.1). A draft answers nothing.
- **A claim is not an answer.** An email that says it is a colleague's, without proof, counts as an email from outside. A forged answer can then never make a waiting email look answered: the worst it does is add a row for a person to look at.
- **Known limit:** a colleague who answers from a mailbox of their own, without the firm's mailbox in the email, has answered in a conversation this mailbox never sees. The email stays listed until somebody reads it.

### 16.4 What is kept, and how it stays true

- **Decision:** `email_threads` has one row for each conversation the check of a mailbox has read: who wrote last, when, whether it is unread, the firm's last email and who sent it (15.2's rule: who and when, never what was said). The preview of an email is read from Gmail at the click and kept nowhere.
- **Why no preview lines in the list:** they would be email text in the database. The other dashboard shows three lines under each subject; it reads Gmail for every refresh and keeps nothing. Here the worker reads Gmail and the screens read the database.
- **Two searches after every check** (`inbox.AfterCheck`): which conversations hold an unread email of the last day, and which hold a draft. The history of new messages, which the check reads, tells neither that somebody read an email nor that a draft was discarded.
- **A conversation that Gmail lists as unread and that was never read is read then,** at most 25 in a check. That is how the mail of the day before a mailbox was connected gets on the dashboard.
- **Known limits.** Unread is followed for a conversation, not for one email of it. A search that comes back full (200 unread, 500 drafts) marks nothing as read or discarded. Gmail is asked once a minute, where the other dashboard asks every 15 seconds; the screens read our database every 15 seconds.
- **A mailbox that is not connected is named, and its email is not listed.** What we know of it is as old as its last check.

### 16.5 The email replies have three states, each a fact in Gmail

- **Decision:** awaiting (somebody else wrote last), in progress (the same, and a draft waits in the conversation), completed (the firm wrote last). A new email from outside makes a completed conversation wait again.
- **Why not more:** "draft created", "reply sent", "reply received" and "awaiting further action" from the brief are these three with the sentence under the status. A state that Gmail cannot prove was left out.
- **Only connected mailboxes are listed** (30 December 2026), as on the dashboard. What is kept about a mailbox that is not checked is as old as its last check, so "awaiting" or "completed" would be a guess. Before, the conversations of a disconnected mailbox stayed on this screen. They come back when the mailbox is connected again.

### 16.6 Three lists of contacts, and a lead is an address

- **Decision:** `watched_contacts` holds the priority contacts, the VIP clients and the lead sources, each a list of its own. An address may stand on more than one. Every signed-in person of the firm may change them, and each change is in the audit log.
- **A new client lead is an email from a lead source,** such as the address of the firm's website form. That is how the other dashboard finds leads. No AI decides it, so an existing client cannot be taken for a lead by a guess.
- **A reset of the firm's data keeps the lists.** They are settings.
- **The list is behind a button, not in a box of its own** (the owner's choice, 31 December 2026). The first version showed the list in a second box under the emails. The owner wanted the emails to have the page: the box is gone, and top right, under "Enable desktop alerts" and "Print list", stand "Add priority contact" and a button with the list's name and count, which opens the list in a window. Changing and removing a contact happens there. Asked whether the list should be shown at all, the owner chose the second button: without it nobody could see who is on a list.
- **Since 31 December 2026 the priority contacts and the VIP clients come from Clio** (the owner's decision: the firm's clients and their addresses are in Clio already, and a typed address can be wrong). The owner's answers, in order:
  - **Priority:** every client in Clio that has an email address, fetched by the system itself. Asked whether only the clients of open matters, the owner chose every client. A fetched client cannot be removed in the web app: it follows Clio.
  - **VIP:** chosen by staff, from Clio only. Clio has no mark for a VIP of its own, and the firm has no field for one yet. Reading such a field is not built; when the firm names the field it uses, it is a small addition.
  - **Staff may add a contact to either list, from Clio only.** The typed form is gone from these two lists, and so is changing a name or an address there.
  - **New client leads are left as they were:** a lead source is an address that is typed in.
  - **The contacts that had been typed on the two lists were deleted** by migration `0890`. This PC's installation held none.
- **How it works.** `GET /contacts.json` of Clio, with its own filters for clients and for contacts that have an email address (Clio's API description). `clio_clients`, a job that each regular reading of Clio starts (`internal/sync/clio.go`), makes the system's part of the priority list equal to Clio's clients and has a contact that staff took from Clio say what Clio says now. It reads Clio first and changes the lists afterwards, all or nothing: a reading that failed must never look like clients who left.
- **A row for each address.** Clio keeps several email addresses for a contact, and a client who writes from the second one is the same client. A list never holds an address twice: of two contacts with one address, the first keeps it. Removing one address of a contact that staff took from Clio removes the contact, because the address would come back at the next reading.
- **A consequence:** a VIP client who is a client in Clio is a priority contact too, and an email from her carries both marks. The brief asked not to mix the two lists; they are still two lists with two screens, and the owner decided that every client is a priority contact.
- **The server reads the name and the addresses itself** when a contact is added: the browser sends Clio's id of the contact and nothing else, and a name or an address beside it is refused. An address that Clio holds but that is no address is left out.
- **When Clio cannot be asked,** nothing is offered and nothing is added, and the person reads why (503). The lists stay as they are.
- **The window of a list** shows the first hundred addresses by name and searches the rest: every client of a firm can be thousands.
- **Cost:** one request to Clio for every 200 clients with each regular reading of Clio, which is every 15 minutes, and one for every 100 contacts that staff added.
- **Only against the stand-in Clio so far.** What the real Clio counts as a client, and how many clients of the firm have an address, is for the first reading to show.

### 16.7 The bank closing files are kept by hand

- **Decision:** `bank_files`, with the columns, the six statuses and the form rules of the other program's list, as read from its screen. Nothing ties a file to Clio: the CLIO number is text, and most of the other program's files have none.
- **Two people at once:** each file has a version, and a save names the version the person saw. A save on an older version is refused (409), so nobody overwrites a colleague without seeing it.
- **The audit log names the fields that changed, never their values.** They are client data.
- **All files go to the browser in one answer,** which filters, sorts and pages them, as the other program does. Fine for a few thousand files.
- **Excel is a real workbook since 31 December 2026** (the owner asked for a file like the firm's own sheets: a green heading row with Excel's filter on it). It was a CSV file before. The .xlsx is written in the browser by our own code (`bank-closing/_components/xlsx.ts`), without a library: a workbook is a ZIP archive of six small XML files, and the archive stores them as they are. The heading row is white bold on green and stays in view, every column has Excel's filter, the headings are written as the firm's sheets write them ("Received On"), and a date is written as 2026-12-07, which Excel sorts in the order of time. Every cell is text: Excel runs no formula from what a person typed, so the apostrophe that made a CSV cell harmless is gone. A sample was opened in the real Excel on this PC that day, hidden and read-only: no repair, and the heading, the filter, the frozen row and the cells were read back as written.
- **PDF is still the browser's own** "Save as PDF" from the print view. A PDF file written by the product would need a library.
- **The printed sheet and the PDF name the firm** under the title (the owner asked on 31 December 2026). The Excel file does not: a row above the headings would take Excel's filter off them.
- **A person chooses the columns at each of the three** (the owner asked the same day). Excel, PDF and Print open a window with the fourteen columns, ticked as the table shows them the first time and as the person left them after that. What goes out is every file that matches the search and the filters, not the page on the screen, and the window says how many.
- **There is no deleting,** as there is none in the other program. A reset keeps the files: staff typed them in.
- **The screen is shown at 115%** (the owner's word of 31 December 2026: the firm finds it too small). The boxes of the screen, and the pop-ups that open out of them, are zoomed with CSS `zoom` (`BIGGER` in `bank-closing/_components/size.ts`), so the text, the buttons and the room between them grow together. The page's heading and the window of one file are the size they are on every screen. Changing every size by hand would have meant the template's own components too.

### 16.8 Matters and tasks are read from Clio for each page

- **Decision:** `clio.ListMatters`, `clio.Matter` and `clio.ListTasks` ask Clio when a screen opens. Clio filters, searches, sorts and pages. Nothing is copied, and nothing is changed in Clio (1.1).
- **Why no copy:** the product's copy holds only the tasks that are due and their matters (2.1). A copy of everything would need its own synchronisation. A page costs one or two of Clio's 50 requests a minute, shared with the worker; a matter's own page costs four or five.
- **Statuses are Clio's own words.** A matter is Open, Pending or Closed. A task shows the status text as Clio sends it. Overdue is the backend's, from the due date and the firm's timezone. What the follow-up monitor did with a task is a note in a column of its own, and a task it skipped is never shown as completed.
- **The address that opens a matter in Clio** is `<region host>/nc/#/matters/<id>`. Clio's documentation does not give it. It opened the matter in the real web app on 30 December 2026, for the US region; the other regions were not tried. Clio has no page for one task, so a task opens its matter.
- **The Tasks screen now changes one thing of ours** (31 December 2026): the custom reminder of a follow-up task (2.17). Nothing changes in Clio from there.

### 16.9 The Dashboard is the first screen, and the old screens stay

- **Decision:** the menu has four groups. Workspace: Dashboard, Matters, Email Replies, Tasks, Bank Closing Status. Email operations: the four email lists. Automation: Daily report, Review, Conversations, unchanged. Administration, unchanged.
- **Why the old screens stay:** the brief's menu left them out, and it also said to remove nothing that works. They are where staff approve what the system proposes.
- **The Dashboard is one list, not four** (the owner asked on 30 December 2026 for a page that does not copy the other dashboard's layout). The first version had that dashboard's four count cards with a coloured edge over four stacked tables. Every waiting email is in a mailbox of the firm, so the staff's table repeated the rows of the other three, and three of the four were usually empty. Now each email stands once, the longest wait first, and the four lists are tabs over it. A tab carries its list's count and its longest wait, so the counts and the filter are one control. A row says which list its sender is on with a small badge. Beside the list a panel names each mailbox with when Gmail was last asked about it and how much waits in it. The rule of what is listed (16.2) did not change, and the four list screens are as they were.
- **A screen that is one list fills the window** (the owner asked on 31 December 2026, with a picture of Bank Closing Status holding one file over an empty page). The list's box reaches the bottom of the window however few rows it has, and its page buttons stand at the bottom edge. The owner ticked every screen of that kind: the Dashboard, Matters, Email Replies, Tasks, Bank Closing Status, the four email lists, Review, Conversations, Users, Audit log and Failed jobs. Daily report, Connections, Settings and the detail pages are several boxes and are as they were.
- **A strip of three figures stands above the list** (the owner asked on 31 December 2026): mailboxes attached, total mails, unread. It counts the mail of the last 24 hours in the connected mailboxes, whatever became of it, from what the system keeps already: no request to Gmail is added. A conversation counts once, by its last email from outside, so two emails in one conversation are one. "Unread" is what Gmail says, also for an email the firm answered without opening it. A mailbox that is not read is named under the first figure, so that it does not look like a firm with fewer mailboxes. Asked whether the figures should be those of the whole inbox, the owner chose the last 24 hours: they then match the list below.
- **No coloured edge on a card.** The lists are told apart by a dot of their colour on the tab and the badge on a row. `TONE_EDGE` is gone. The solid blue of the daily report's cards is used nowhere else (10.1).
- **Desktop alerts come from the email screens only,** while one of them is open. The dashboard's layout would have to read the list on every screen to do more.

### 16.10 A link into Gmail goes through Google's account chooser

- **Decision (31 December 2026):** "Open in Gmail" and the search link beside it are built as `https://accounts.google.com/AccountChooser?Email=<the mailbox's address>&continue=<the link into Gmail>` (`inMailbox` in `backend/internal/api/inbox.go`). The link into Gmail itself is as before: `mail.google.com/mail/?authuser=<address>#all/<conversation>`.
- **Why:** the owner clicked "Open in Gmail" for an email of a second mailbox and landed in the inbox of another account. Gmail does that when the browser is not signed in to the mailbox the link names: it opens the account that is signed in and says nothing. The owner asked that the link opens the mailbox the email came to, and that Google's sign-in comes with the mailbox's address filled in where the browser is not signed in to it.
- **What Google does with the new link,** seen on 31 December 2026 with an invented address, in a browser with no Google account and in one with four:
  - No Google account in the browser: Google's sign-in page with the mailbox's address filled in. The link to the conversation is kept for after the sign-in. The old link ended on Gmail's advertising page there.
  - Other accounts only: Google's page "Choose an account". Nothing opens in the wrong inbox. "Use another account" there leads to the sign-in page with an empty address.
  - **Signed in to the mailbox: not seen.** It is expected to go straight on to the conversation, as the chooser does for other Google products. It needs a click by a person who is signed in to a connected mailbox ([TASKS.md](TASKS.md), section 3).
- **Considered:** Google's "add an account" page (`AddSession`) with the same two values. With other accounts in the browser it shows the sign-in with the address filled in, which is exactly what the owner described. It was not taken as the link, because it is the page for adding an account: a person who is already signed in to the mailbox would very likely see it at every click. If the owner prefers it, the change is one line.
- **Google documents none of these addresses.** They can change without notice, and no test of ours can notice it. The API's test checks what the link is built of; the web app takes a link only when it leads to Gmail or to the chooser.
- **A mailbox that staff reach as delegates,** without an account of their own for it, cannot be opened by any link we can build: the address of a delegated mailbox holds a value that only Google knows.
- **A mailbox whose address is not known** gets the plain link into Gmail.

