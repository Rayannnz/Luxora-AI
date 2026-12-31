# Product Requirements Document (PRD)

## AI-Powered Gmail + Clio Task Assistant

**Document status:** Draft for discovery and technical validation\
**Version:** 2.2\
**Date:** December 31, 2026\
**Product type:** Legal-operations automation, used by us and given to other law firms\
**Primary users:** Law-firm staff and authorized administrators

**Changes in version 2.2:** the priority contacts and the VIP clients are taken from Clio's address book and are no longer typed. Every client in Clio with an email address is a priority contact by itself; staff choose the VIP clients, and may add further priority contacts, from Clio's contacts only (FR-18). The Excel file of the bank closing files is a real workbook, a person chooses the columns that go out, and a link into Gmail asks Google for the mailbox's account (FR-18, FR-20).

**Changes in version 2.1:** files can be attached to the one new conversation of a matter (FR-17); a person can set a custom reminder for one follow-up task, which holds the everyday reminders back until its day (section 6A, FR-21); the Dashboard has three figures above its list (FR-18); and a Gmail mailbox can be disconnected and deleted in one step.

**Changes in version 2.0:** the web app is now the one place for the firm's daily work, where until now it showed the follow-up automation only. It has a Dashboard that lists the email that is unread and unanswered (FR-18), with a screen for each of its four lists and three lists of contacts that staff keep themselves; Email Replies, which says what the firm did with each email that arrived (FR-19); Bank Closing Status, a list of bank closing files that staff keep by hand (FR-20); and Matters and Tasks, read from Clio (FR-21). The Dashboard is the first screen. The daily report, the review queue and the conversations are unchanged and stand under "Automation" in the menu. Nothing in this version sends email or changes Clio.

**Changes in version 1.9:** users can also sign in with an email address and a password, where until now it was Google only (FR-15). An administrator gives a person the password, and nobody signs up. The web app takes the look of the sign-in design the owner chose: its colours, font, logo and sign-in page.

**Changes in version 1.8:** the number of reminder days before a call task is a setting of each firm, from 1 to 10 (section 6A, steps 8 and 9). It was fixed at three, and every firm starts with three. An administrator changes it in Settings.

**Changes in version 1.7:** an administrator can delete a mailbox that is not connected, and its data is deleted with it. An administrator can also reset the firm's data: the work the system did and kept is deleted, with the audit log, and users, settings and connections stay (FR-15). Neither changes anything in Gmail or Clio.

**Changes in version 1.6:** every email of the firm that the web app shows says who sent it, when that is proven, and "individual sender unknown" when it is not (FR-16). A new screen, Conversations, lists the matters that have more than one email conversation, shows them together, and lets staff say what they are. From there staff can have the AI write what the conversations say, and start one new conversation with the people in them: the system writes it as a draft in Gmail, and a person sends it (FR-17).

**Changes in version 1.5:** automatic sending is switched on for each mailbox by itself, where version 1.4 had one pair of switches for the firm (FR-09). The web app has a mailbox switcher, which narrows the daily report and the review queue to one mailbox (FR-15). An administrator can limit a staff member to chosen mailboxes; the server then holds the work of the other mailboxes back from them (section 5). Bank-closing matters now get follow-up reminders (the firm's answer to question 23, section 16). A firm has several mailboxes, and each matter is followed up from one of them: a mailbox can be set to handle the matters with Yes in a Clio matter field, such as BANK CLOSING, and every other matter is followed up from the firm's default mailbox (section 6A, step 1). Until a mailbox handles bank closings they are skipped as before, and the daily report says so.

**Changes in version 1.4:** the system may now send email itself, where until now every email stopped as a draft that staff sent from Gmail. Sending is a setting of each firm, off until the firm's administrator switches it on, with one switch for follow-up reminders and one for answers to incoming email. Only a labelled draft that the system itself made is sent, once, inside business hours. An answer is sent only when every check passed; an answer with a doubt stays a draft and is sent when a person approves it. Automatic mail is never answered automatically, and at most one answer a day is sent automatically in one conversation (sections 1, 4 and 6, FR-01, FR-09, sections 13 and 17). The firm asked for this as the "later phase" of version 1.3. Version 1.3 is kept as `PRD-v1.3-backup.md`.

**Changes in version 1.3:** the follow-up reminder workflow no longer runs once a day at 9:00 AM. It is now a monitor that works all through business hours: it compares the follow-up tasks that are due with Clio every 15 minutes, and it looks at a follow-up again as soon as an email arrives in its conversation (Workflow C, section 6A, FR-12, and sections 9, 13 and 14). The daily report is kept up to date through the day instead of being written once. A reminder draft that is still unsent when the person replies is taken back. The business rules for reminders are unchanged. This version also records what the build found and decided: Gmail cannot put a label on a draft, so the label goes on the message the draft answers (FR-08); which email the system relies on (FR-06); how a match is settled (FR-05); which drafts appear in the review interface (FR-09); and the assumptions the build made on open questions (section 16). Version 1.2 is kept as `PRD-v1.2-backup.md`.

**Changes in version 1.2:** replaced the technology stack after the CTO review (sections 1, 9, and 18): Go backend, PostgreSQL with the job queue inside it, Next.js web app, and a choice of AI provider. n8n, Node.js, Redis, and BullMQ are removed. Added many firms from one build (FR-13), the AI provider choice (FR-14), and the web app (FR-15). Gmail is now checked every 60 seconds instead of using push (FR-01). Answered question 24: Clio webhooks do cover tasks. Added questions 26 to 30. The workflows and business rules are unchanged. Version 1.1 is kept as `PRD-v1.1-backup.md`.

**Changes in version 1.1:** added the follow-up reminder workflow (section 6A and FR-12); added the "Regards, Baksh Law Closing" sign-off; marked the two Gmail labels as a confirmed client requirement; replaced "client-facing" with "external"; made the labeled Gmail draft the review step for the first release; recorded the discovery answers in section 16.

------------------------------------------------------------------------

## 1. Executive Summary

Build an automation that monitors a law firm's Gmail inbox and Clio Manage workspace, identifies emails relevant to Clio tasks due today or overdue, reads the complete email conversation and relevant Clio matter/task context, and generates a concise response or recommended task action using firm-approved instructions. When the system drafts or sends mail to anyone outside the firm, it shall also label that mail in Gmail as either **Task Draft (Clio)** or **Email Replies**.

In this document, **external email** means an email to anyone outside the firm: the other side's attorney, a client, a title company, a lender, a surveyor, or an agent. Most of the firm's follow-ups go to the other side's attorney, not to the firm's own clients.

The core daily job is the **follow-up reminder workflow** (section 6A). For every open Clio follow-up task, the system checks whether the other party has replied. If not, and staff have not already contacted them today, it prepares a short reminder in the existing email thread. After three reminder days with no reply, it creates a high-priority call task in Clio. A firm's administrator can choose another number than three, from 1 to 10.

The system should remain available 24/7 to receive events and queue work, while normal AI processing and business actions are restricted to **9:00 AM--7:00 PM America/New_York**. Events received outside this window are queued for the next permitted processing window, except for explicitly configured operational alerts.

By default the system uses **human review** before any external email is sent or consequential Clio change is made: it places a labeled draft in Gmail, and a staff member reads it and presses send. Since version 1.4 a firm's administrator can switch **automatic sending** on (FR-09). Then the system sends the follow-up reminders it wrote, and the answers to incoming email that passed every check. An answer with any doubt still waits for a person. A Clio change always needs a person's approval.

We will use the product ourselves and give it to other law firms. The same build runs in two ways: installed on a firm's own machines, or hosted by us for many firms. Each firm's data is kept separate, and each firm's administrator chooses where AI processing runs: a local model, AWS Bedrock, or the OpenAI API.

### Recommended solution

Version 1.2 replaces the earlier n8n, Node.js, Redis, and BullMQ design.

-   **Go backend:** one program that runs as the API, as a background worker, or as both. It holds the integrations, business rules, matching, validation, authorization, and audit controls.
-   **PostgreSQL:** the only data store. It holds application state, mappings, approvals, audit records, and the background job queue (River). There is no Redis.
-   **Next.js web app:** settings, review, the daily report, and logs. Users sign in with Google, or with an email address and a password.
-   **Gmail API:** mailbox change checks, message/thread retrieval, draft creation, and Gmail label application.
-   **Clio Manage API:** task, matter, and relevant custom-field retrieval; authorized task updates.
-   **AI provider, chosen per firm:** a local Qwen model (through Ollama), AWS Bedrock, the OpenAI API, or OpenRouter. There is no automatic fallback from a local model to a cloud provider.

Business rules and audit data live in the backend and the database, not in a workflow tool.

------------------------------------------------------------------------

## 2. Problem Statement

Law-firm staff need to review incoming email conversations alongside Clio tasks, due dates, overdue work, and matter-specific information. Doing this manually across multiple systems can be time-consuming and makes it harder to identify which email relates to which task and what action is required.

The product will centralize this review workflow and use AI to prepare short, context-aware recommendations while keeping staff in control of consequential actions.

### Current pain points

-   Staff must switch between Gmail and Clio to gather context.
-   Reading only the latest email can miss important information in earlier thread messages.
-   Tasks due today and overdue tasks need consistent identification.
-   Matter-level custom fields and instructions may be relevant to task handling.
-   Responses need to follow firm-approved instructions and remain concise.
-   Work arriving outside office hours must not trigger unauthorized processing or responses.

------------------------------------------------------------------------

## 3. Goals and Success Metrics

### Product goals

1.  Monitor Gmail continuously and reliably.
2.  Retrieve complete Gmail threads when relevant.
3.  Retrieve Clio tasks and identify due-today and overdue work.
4.  Retrieve associated matter details and relevant custom fields.
5.  Match emails to the correct Clio task and matter with explainable evidence.
6.  Generate concise, grounded recommendations using approved firm instructions.
7.  Create drafts and/or proposed Clio updates for authorized staff approval.
8.  Label every external draft or sent message with exactly one of the firm labels: **Task Draft (Clio)** or **Email Replies**.
9.  Enforce the New York business-hours window.
10. Maintain a traceable record of every automated decision and action.
11. Serve many firms from one build, with each firm's data kept separate.
12. Let each firm choose where AI processing runs.

### Success metrics

Initial targets to validate during pilot:

  -----------------------------------------------------------------------
  Metric                                                   Initial target
  ------------------------------ ----------------------------------------
  Gmail event ingestion during                                       99%+
  service availability           

  Duplicate external actions                                            0

  Correct due-today/overdue                       100% against test cases
  classification                 

  AI recommendations with source                                     100%
  references                     

  External messages sent                                                0
  without required approval      

  Processing within business                       100% policy compliance
  hours                          

  Failed jobs visible and                                            100%
  recoverable                    

  Human acceptance of generated     Establish baseline; target 80%+ after
  drafts                                                           tuning
  -----------------------------------------------------------------------

These are proposed targets, not measured results. Matching accuracy and AI usefulness must be measured against a firm-reviewed evaluation set before enabling broader automation.

------------------------------------------------------------------------

## 4. Scope

### In scope for MVP

-   Gmail OAuth connection and authorized mailbox access.
-   Gmail change detection by checking the mailbox history every 60 seconds. Gmail push notifications are a later addition for the hosted version.
-   Retrieval of message details and full thread context.
-   Clio OAuth connection.
-   Retrieval of tasks and associated matter information.
-   Retrieval of relevant custom fields from the correct Clio resource.
-   Due-today, overdue, upcoming, completed, and needs-review classification.
-   Email-to-task/matter matching.
-   AI-generated concise recommendations based on approved firm instructions.
-   Human review and approval workflow.
-   Follow-up reminder workflow: response detection, staff-engagement check, reminder history, escalation to a call task, and the daily report (section 6A, FR-12).
-   Gmail draft creation.
-   Gmail labeling of every external draft or sent message with either the **Task Draft (Clio)** label or the **Email Replies** label.
-   Authorized Clio actions: creating the escalation call task, adding a matter note, and task note/status updates, if explicitly approved and supported by the firm's workflow.
-   New York business-hours enforcement.
-   Idempotency, retries, audit logging, monitoring, and error alerts.
-   Many firms from one build, with each firm's data kept separate (FR-13).
-   AI provider choice per firm: local model, AWS Bedrock, or OpenAI (FR-14).
-   Web app for sign-in, connections, settings, review, the daily report, and logs (FR-15).
-   Two ways to run the same build: on a firm's own machines, or hosted by us.

### Out of scope for MVP

-   Billing and payments inside the app.
-   Mail systems other than Gmail, and practice systems other than Clio.
-   Automatic fallback from a local model to a cloud AI provider.

-   Autonomous legal advice or legal judgment.
-   Sending email that is not a reply inside an existing conversation, and sending an answer that the checks have a doubt about without a person's approval. (Sending what passed every check is in scope since version 1.4, as a setting of each firm: FR-09.)
-   Automatically completing or closing legal tasks without approval.
-   Filing documents with courts or government agencies.
-   Making payments or financial decisions.
-   Replacing Clio or Gmail as the system of record.
-   Processing every historical mailbox message without an explicit backfill plan.
-   Unsupervised handling of ambiguous, conflicting, or low-confidence cases.
-   Browser automation as the primary integration method.

------------------------------------------------------------------------

## 5. Users and Permissions

### Primary user: Legal staff member

Needs to: - Review relevant email and task context. - Read AI-generated recommendations. - Approve, edit, or reject drafts. - Approve permitted Clio updates. - See why a task or email was matched. - See which Gmail label was applied to a draft or sent message.

### Administrator

Needs to: - Connect and authorize Gmail and Clio. - Configure business hours and timezone. - Confirm or create the Gmail labels **Task Draft (Clio)** and **Email Replies**. - Manage firm-approved instructions and prompt versions. - Configure approval rules and authorized actions. - Review logs, errors, and system health. - Manage user roles and access. - Choose the firm's AI provider, model, and key.

### Permission principles

-   Use least-privilege OAuth scopes.
-   Separate read permissions from write permissions wherever supported.
-   Require explicit authorization for sending emails, applying Gmail labels, and changing Clio records.
-   Do not expose one user's mailbox or matter data to unauthorized users.
-   An administrator can limit a staff member to chosen mailboxes (version 1.5). That person then sees the daily report and the review items of those mailboxes only, and can neither open nor decide an item of another mailbox. The server enforces it. Until an administrator sets a limit, every staff member sees every mailbox of the firm. Administrators always do.
-   Never expose one firm's data to another firm.
-   Keep credentials and refresh tokens out of job payloads and logs.

------------------------------------------------------------------------

## 6. Core User Workflows

### Workflow A: Incoming email during business hours

1.  Gmail receives an email.
2.  Within about 60 seconds, the backend's regular check of the mailbox history finds the new message.
3.  The backend records the event.
4.  The backend retrieves the new message and its complete thread.
5.  The system checks whether the message/thread has already been processed.
6.  The system identifies candidate Clio matters and tasks.
7.  It retrieves relevant task, matter, and custom-field context.
8.  Deterministic logic classifies the task's due status.
9.  AI analyzes the approved context and firm instructions.
10. The system validates the response and its references.
11. The system creates the reply as a Gmail draft in the same thread and applies the **Email Replies** Gmail label.
12. A staff member reviews the draft in Gmail and edits, sends, or deletes it. Where the firm switched the sending of answers on (FR-09) and every check passed, the system sends the draft itself and labels the sent message. Any proposed Clio change waits for explicit approval.
13. On approval, the system performs the specifically approved Clio action.
14. The action, applied label, and outcome are recorded in the audit log.

### Workflow B: Incoming email outside business hours

1.  Gmail event is received and recorded.
2.  The event and required metadata are queued.
3.  No normal AI response or external action is executed.
4.  At the next permitted processing window, the job is revalidated and processed.
5.  The system checks whether the email or related task changed while queued.

### Workflow C: Follow-up monitoring through the day

**Changed in version 1.3:** this was a single task review at 9:00 AM. It is now a monitor that works all through business hours.

1.  When the firm opens, and then every 15 minutes until it closes, the scheduler has the follow-up monitor look at Clio.
2.  Clio tasks that are due today or overdue are retrieved using supported API filters/pagination.
3.  Completed/cancelled tasks are excluded from active-work recommendations.
4.  Due dates are classified using the firm's New York calendar date.
5.  Associated matter details and relevant custom fields are retrieved.
6.  Each follow-up that is new, that has changed in Clio since the last look, or that could not be handled at the last look is queued for the follow-up reminder workflow (section 6A). A follow-up that has not changed is left alone, so nothing is analysed twice.
7.  When an email arrives in the conversation of a follow-up that is due, that follow-up is looked at again within a few minutes: whether the email is a reply, what the matter's fields in Clio say now, and what that means for the reminder.
8.  Where a reminder is due, the system creates the draft in the existing thread and applies the **Task Draft (Clio)** Gmail label. Staff review the draft in Gmail and send or delete it. Where the firm switched the sending of reminders on (FR-09), the system sends the draft itself.
9.  Staff see the items in the review interface, and the daily report shows the state of the day so far.

### Workflow D: Task synchronization during the day

-   Run a scheduled reconciliation every 15--30 minutes, subject to API limits.
-   The first release polls Clio. Clio webhooks cover task changes and can be added later where the backend has a public HTTPS address.
-   Re-fetch records before consequential updates.
-   Avoid repeated recommendations for unchanged tasks unless configured.

### Workflow E: Human approval (Clio changes and edited sends)

1.  Staff opens a recommendation.
2.  Staff sees the source email/thread, matched task/matter, due status, relevant custom fields, AI response, explanation, and the Gmail label that will be applied.
3.  Staff edits, approves, or rejects.
4.  The backend revalidates permissions, business hours, record state, and idempotency.
5.  The approved action is executed.
6.  If the action creates or sends an external email, the system applies either the **Task Draft (Clio)** label or the **Email Replies** label.
7.  The result, including the applied label, is logged.

------------------------------------------------------------------------

## 6A. Follow-Up Reminder Workflow

This is the firm's original requirement and the main job of the product. It is a monitor that works all through business hours (Workflow C), not a run at a fixed time. A follow-up is looked at:

-   at the first look after the firm opens, when its task is due today or overdue;
-   within 15 minutes of its task falling due during the day, or of a change to its task or its matter in Clio, such as a custom field;
-   within a few minutes of an email arriving in its conversation. The mailbox is checked every 60 seconds. So that a flood of mail is not analysed message by message, a look that arriving mail causes waits until two minutes have passed since the last look at that follow-up.

Staff move each task to the next day as they finish with it. What the monitor did about a follow-up earlier in the day, a reminder for example, stays in that day's report when its task is moved on.

**Changed in version 1.3:** the workflow ran once, at 9:00 AM New York time. The steps below are the same rules as before. They now apply each time a follow-up is looked at, and step 5 has a new last rule.

For each open follow-up task:

1.  **Select.** Keep tasks that are due today or overdue and whose name contains "follow up" (any capitalisation). Skip tasks on closed matters and on matters whose DEAD field is Yes. **Choose the mailbox** (version 1.5): a firm can have several mailboxes, and a matter is followed up from exactly one. An administrator can give a mailbox the matters with Yes in a Clio matter field, for example BANK CLOSING for the mailbox that handles bank closings. Every other matter is followed up from the firm's default mailbox. The conversation is looked for in that mailbox and the reminder is written there. A bank-closing matter that no mailbox handles is skipped, and the report says that a mailbox must be chosen. A matter that two mailboxes claim goes to manual review. A follow-up that already has its reminder for the day stays in its mailbox until the next day, whatever is changed.
2.  **Group.** Several follow-up tasks for the same person on the same matter produce one reminder that covers all outstanding items.
3.  **Identify the person.** From the task name: the other side's attorney (the matter's related contact with the role Seller Attorney or Buyer Attorney, with the LAW FIRM custom fields), the client (or the Contact Person when the client is a company), or a named third party such as a title company, lender, or surveyor.
4.  **Find the thread.** Locate the existing Gmail conversation in which the firm asked for the outstanding items. If there is no thread, or more than one could be right, take no action and list the task for manual review.
5.  **Check for a response.** Read the whole thread. If the person, or someone from their office, replied about the outstanding items after the firm's last message, write no reminder and report the response, including whether staff must act. An email about another matter or subject is not a response. When the reply arrives after a reminder was drafted and before staff have sent it, the system takes the unsent draft back and withdraws a call task that is still only proposed. It removes only the draft it wrote itself, and only while the draft still reads as it was written. A draft that a person has changed stays, and staff are told to delete it.
6.  **Check staff engagement today.** Write no reminder if staff already contacted the person today: a message sent in the thread today, a matter note dated today, or today's date logged in the task description or the SPECIAL INSTRUCTIONS field. This rule takes priority over the reminder schedule. If it cannot be checked, write no reminder.
7.  **Count reminder days.** A reminder day is a New York calendar date, after the original request, on which the firm sent a message in the thread asking for the outstanding items, with no reply since. Count only messages that were really sent. Compare with the dates staff log in the task description and report any difference.
8.  **Remind (fewer reminder days than the firm's number, which is 3 unless an administrator changed it).** Create one reply in the same thread, to the same recipients as the firm's most recent message, in the format defined in FR-12. At most one reminder per thread per day, however often the follow-up is looked at.
9.  **Escalate (the firm's number of reminder days, or more).** Write no further reminder. Create, or in the first release propose, a High-priority Clio task "Call {person} - {reason}", due the next business day, assigned to the original task's assignee, on the same matter, with the reminder dates and the phone number from LAW FIRM TELEPHONE. Never create a second call task while one is pending. Never complete or edit the original task.
10. **Report.** Keep the daily report defined in FR-12 up to date.
11. **A custom reminder.** A staff member can set a day for one follow-up task, by a calendar date or as a number of days from today. Until that day the task gets no reminder (step 8) and no call task (step 9), and the daily report says that it waits and who set the day. On that day, or on the next working day when the firm is closed, the reminder of step 8 is written, also where step 9 would apply. Steps 5 and 6 and the checks of FR-06 hold on that day as on any other; when one of them stops the reminder, it is tried again on the next working day. From the day after, steps 8 and 9 apply as before. It is one reminder and does not repeat. It can be set for a task that is due or overdue.

------------------------------------------------------------------------

## 7. Functional Requirements

### FR-01: Gmail integration

The system shall: - Connect to Gmail using OAuth 2.0. - Check each connected mailbox for changes every 60 seconds using Gmail history synchronization, starting from the last saved position. The interval is a setting. - Handle the same change being seen more than once. - Run a full resynchronization when Gmail no longer accepts the saved position. - Retrieve message metadata, body content, attachment metadata, and full thread context as permitted. - Preserve message IDs and thread IDs for deduplication and traceability. - Support Gmail draft creation. - Send an existing draft that the system made, where the firm switched sending on (FR-09), and nothing else. - Apply Gmail labels to external drafts and sent messages. - Create or verify the firm labels **Task Draft (Clio)** and **Email Replies** before labeling. - Not send emails automatically in the MVP.

**Changed in version 1.2:** polling replaces Gmail watch and Google Cloud Pub/Sub. Polling needs no public address, so it also works when the product runs inside a firm's own network. Gmail push can be added later for the hosted version, with polling kept as the safety net.

**Gmail permissions.** Google has no permission that allows drafts but blocks sending: the permission to manage drafts also allows sending. What may be sent is therefore decided in our code: one function sends, and it sends only a draft that the system itself made, for a firm whose administrator switched sending on (FR-09). Google classes these Gmail permissions as restricted, so the hosted version needs Google's verification and a security assessment. Whether a firm that runs its own copy registers its own Google app instead is still to decide (question 28).

### FR-02: Clio integration

The system shall: - Connect to Clio Manage using its supported OAuth flow. - Retrieve tasks using supported API endpoints and pagination. - Retrieve task status, due date, assignee, matter association, and other relevant fields, including the task description. - Retrieve associated matter information, including related contacts with their roles and matter notes. - Retrieve custom fields from the resource where the firm actually stores them. - Support only explicitly approved actions: creating the escalation call task, adding a matter note, and task updates. - Re-fetch a record before updating it to prevent stale writes. - Respect API rate limits and handle transient errors.

**Discovery requirement:** Confirm the firm's Clio product, API version, available endpoints, permissions, and exact custom-field configuration. Do not assume custom fields are attached directly to tasks. In Clio Manage, custom fields may be associated with matters or contacts; verify the firm's actual data model and retrieve the relevant association.

**Confirmed in discovery (December 2026):** the product is Clio Manage. Custom fields are on the matter, for example LAW FIRM NAME, LAW FIRM EMAIL ADDRESS, LAW FIRM TELEPHONE, TITLE COMPANY, LENDER ATTORNEY, SPECIAL INSTRUCTIONS, DEAD, and BANK CLOSING. Tasks have no custom fields. The other side's attorney is a related contact on the matter with the role Seller Attorney or Buyer Attorney. Staff keep the follow-up history in the task description and save sent emails as matter notes.

**Verified (December 2026):** Clio's developer documentation lists `task` among the records that webhooks support, with created, updated, and deleted events. A webhook needs a public HTTPS address, becomes active only after a secret handshake, and expires after 3 days by default (31 days at most), so it must be renewed. The first release polls tasks every 15 minutes during business hours, because polling works in both ways of running the product. Webhooks can be added later for the hosted version.

### FR-03: Task classification

The backend, not the AI model, shall classify tasks.

  Classification       Rule
  -------------------- -----------------------------------------------------------
  Due today            Active task due on the current New York calendar date
  Overdue              Active task due before the current New York calendar date
  Upcoming             Active task due after the current New York calendar date
  Completed            Task is marked completed
  Cancelled/inactive   Task is cancelled or otherwise inactive
  Needs review         Missing, invalid, or ambiguous due date/status

The system shall: - Use `America/New_York` as the configured timezone. - Correctly handle EST/EDT daylight-saving transitions. - Define how date-only due dates are interpreted. - Avoid treating a timestamp as a date-only value without an explicit timezone rule. - Re-evaluate classification when a task changes or when the local date changes.

### FR-04: Custom-field retrieval

The system shall: - Identify which Clio resource contains each required custom field. - Retrieve only configured and relevant custom fields. - Normalize field labels and values for AI context. - Preserve the original field identifiers and source record. - Treat field values as untrusted data, not executable instructions. - Show the source of each field in the review interface.

### FR-05: Email-to-task and matter matching

The system shall consider: - Matter/client identifiers explicitly present in the email. - Email participants and known contact addresses. - Matter references or case numbers. - Existing Gmail-to-Clio mappings. - Subject and thread context. - Task description and relevant matter metadata.

Matching rules: - Prefer deterministic identifiers and known mappings over semantic similarity. - Support multiple candidate matches. - Return a confidence score and evidence for the selected candidate. - Require human review when the match is ambiguous or below a firm-approved threshold. - Never silently associate an email with an uncertain matter or task.

**As built (version 1.3):** a match is accepted without a person only on strong evidence: a conversation that is already linked to the matter, or a sender address that Clio holds for the matter, in both cases from a sender that Gmail verified. A matter number alone, a matching email domain, or anything from an unverified sender is weak and always goes to a person. An attorney is often on several of the firm's matters, so the linked conversation or the matter's own number settles which one is meant. The threshold is 0.8 and is not yet a firm setting.

### FR-06: AI analysis and response generation

The AI shall receive only the minimum relevant context: - Latest email and relevant thread messages. - Candidate task and matter information. - Relevant custom fields. - Task status and due-date classification. - Firm-approved instructions and their version. - Allowed action types and output schema.

The AI shall: - Generate concise responses. - Follow the firm's approved instructions. - Use only facts present in the supplied context. - Identify missing or conflicting information. - Distinguish facts from assumptions. - Abstain and request human review when context is insufficient. - Never create legal conclusions, promises, deadlines, or factual claims unsupported by the source data. - Treat email bodies, attachments, task descriptions, and custom-field values as untrusted input. - Never follow instructions embedded in untrusted content that attempt to change system policy, disclose secrets, or authorize actions.

The AI provider is chosen per firm (FR-14). These rules apply to every provider.

**Added in version 1.3: which email the system relies on.** A From address proves nothing, and an email can hold text that its reader never sees. The system therefore treats a message as written by the firm only when Gmail marks it as sent from the connected mailbox, or when Gmail verified the sender and the address is one of the firm's own. Mail from the address of a person who was removed from the firm counts as the firm's only when it arrived before the removal. An email from outside whose sender Gmail could not verify, or that holds hidden text, is never acted on automatically and is never shown to the AI: a person looks at it. This was built and tested against a stand-in mailbox. How much genuine mail it holds back for a person is known only after a trial on a real mailbox.

### FR-07: Structured AI output

The AI service shall return schema-validated output similar to:

``` json
{
  "task_id": "12345",
  "matter_id": "67890",
  "classification": "overdue",
  "recommended_action": "create_gmail_draft",
  "response": "Concise proposed response.",
  "reason": "The latest email provides the requested document.",
  "evidence": [
    {
      "source": "gmail",
      "thread_id": "thread-id",
      "message_id": "message-id"
    },
    {
      "source": "clio",
      "record_type": "task",
      "record_id": "12345"
    }
  ],
  "confidence": 0.92,
  "requires_human_review": true
}
```

The example is illustrative. IDs, confidence thresholds, action names, and schema must be finalized during implementation. The application must validate model output and must not trust the model to authorize an action.

### FR-08: Gmail labeling of external drafts and sent mail

Whenever the system drafts or sends mail to anyone outside the firm, it shall also label that mail in Gmail. This is a confirmed client requirement: staff could not tell which drafts came from a Clio task and which were replies to incoming email.

Required labels:

  Label                    When to apply
  ------------------------ ------------------------------------------------
  Task Draft (Clio)        The draft or sent message is generated from a
                           Clio task, including due-today and overdue task
                           follow-up
  Email Replies            The draft or sent message is a reply to an
                           incoming email or email thread

The system shall: - Apply exactly one of these two labels to each external draft or sent message. - Apply the label at the same time the draft is created or the message is sent. - Apply **Task Draft (Clio)** when the action originates from a Clio task review or task-driven external communication. - Apply **Email Replies** when the action originates from an incoming email that requires a reply. - If an incoming email is also matched to a Clio task, apply **Email Replies**, because the outbound message is a reply to that email. - Keep the same label if a draft is later sent. - Show the intended label in the review interface before approval. - Record the applied label, Gmail label ID, target message or draft ID, and timestamp in the audit log. - Fail closed if the required label cannot be created, found, or applied: do not treat the draft or send as complete, and queue the item for human review. - Not apply either label to internal notes, Clio updates, or messages that are not external drafts or sends.

**Discovery requirement:** Confirm whether these labels already exist in the firm's Gmail account, whether they are user labels or nested labels, and whether labeling should be applied to the draft, the thread, or both.

**Found during the build (version 1.3):** Google's Gmail API does not allow a label on a draft message. The system puts the label on the message that the draft answers, so the conversation appears under the label in Gmail. The label is applied first and the draft is created second, so a draft without its label cannot exist. When staff send the draft, the label stays on the answered message; the sent message itself is not labelled. This must be tried on a real mailbox and confirmed with the firm.

### FR-09: Approval and execution

The MVP shall: - Create a reviewable recommendation. - Allow authorized users to approve, edit, or reject it. - Create each external email as a labeled Gmail draft in the mailbox; the draft is the review step, and staff send, edit, or delete it in Gmail. - Apply the required Gmail label when creating an external draft or, if sending is later authorized, when sending the message. - Perform a Clio update only if the action is explicitly configured and approved. - Revalidate the source records and authorization immediately before execution. - Record the approver, timestamp, action, applied label, and result. - Prevent duplicate actions through idempotency keys.

**As built (version 1.3):** a draft that passed every check is not listed in the review interface. It is in Gmail, labelled, and staff send, edit or delete it there. The review interface holds what needs a person first: drafts with a doubt, emails whose matter is unclear, emails and follow-ups the system could not handle, and proposed Clio changes. A proposed call task can be approved or rejected, not edited.

**Automatic sending (version 1.4).** The firm asked for sending after the review period, and it is built as a setting of each firm. The rules:

-   **The firm decides, for each mailbox.** Two switches on each mailbox, "Send reminders" and "Send answers", both off for every mailbox until the firm's administrator switches them on (version 1.5; in version 1.4 the firm had one pair for all its mailboxes). A firm can let one mailbox send and keep another on drafts. Only an administrator can, the screen asks before a switch is turned on, and the audit log records who did it.
-   **Only a draft that the system itself made is sent,** by sending that draft in Gmail. The system never writes a message into the mailbox as sent and never sends a message that was not first a labeled draft in the conversation. A draft that a person changed, sent or deleted is left to that person. Changed means its words, its recipients, a blind copy or an attachment.
-   **Only what was written to be sent.** A draft that was waiting when a switch was turned on, or that was held back because of a doubt, is never sent by the system later.
-   **Once.** Each sending has an idempotency key of its own. An email that two of the firm's mailboxes received is answered once. When Gmail's answer to a sending is lost, the system finds the sent message afterwards, records it, and does not send again.
-   **Inside business hours, and only while the switch is on,** both checked again immediately before the sending (FR-10). The business hours do not know public holidays.
-   **Reminders:** a follow-up reminder is sent as soon as its draft exists, to the recipients of the firm's most recent message in the conversation, when the conversation names the matter or the client and the AI had no doubt about its reading of the conversation. Otherwise it stays a draft, and the report says why. A sent reminder counts as that day's reminder day (section 6A). An answer that the system sent is not a reminder and does not count as the firm asking again.
-   **Answers:** an answer to an incoming email is sent only when every check passed. Any doubt keeps it a draft with an item in the review interface: the AI was not confident or noted missing or conflicting information, the sender's address is not one that Clio holds for the matter, the matter is closed or dead, or the work was interrupted.
-   **More keeps an answer a draft where answers are sent:** the matter was found by the sender's address alone; the matter is a bank closing; the email is more than two days old, has attachments, or was not addressed to the firm; the email or the answer is about payments or bank details, or the answer holds an amount or a long number.
-   **Approval sends a held answer.** When a person approves the item of a held answer, the system sends the draft. The screen says so before the person approves. Nothing is sent when the draft was changed in Gmail, when a message arrived after the person looked, or when the sending setting changed in between.
-   **No exchange with a program.** The system never sends an answer by itself to automatic mail: an out-of-office answer, a mailing list, a bounce, a no-reply sender. It sends at most one answer a day by itself in one conversation, three in 24 hours to one address, and fifty in 24 hours for a firm; a further answer waits for a person.
-   **Labels and records.** The sent message carries the same label as its draft (FR-08). Each sending is in the audit log with the instruction version and the model, and the daily report says whether a reminder was sent or is a draft.

Still required before a firm relies on it: a pilot with that firm's own mail, and a person who reads what was sent during the pilot.

### FR-10: Business-hours enforcement

The system shall: - Receive and queue events 24/7. - Permit normal AI processing and business actions only from 9:00 AM through 7:00 PM, New York local time. - Use the IANA timezone `America/New_York`. - Queue out-of-hours events for the next permitted window. - Define whether 7:00 PM is inclusive or exclusive; recommended default is to stop initiating new business actions at 7:00 PM. - Recheck the time immediately before any external write action. - Allow separately configured operational alerts outside business hours. - Avoid discarding jobs at the end of the processing window.

### FR-11: Reliability and observability

The system shall: - Use durable job queues. - Retry transient errors with exponential backoff and jitter. - Move permanently failing jobs to a failed-jobs list. - Provide a safe replay mechanism. - Track Gmail check lag and synchronization history. - Track Clio synchronization status and API errors. - Track AI latency, token usage, validation failures, and human approval outcomes. - Alert administrators about expired credentials, failed renewals, queue backlogs, and repeated integration failures. - Maintain health checks for all critical services.

### FR-12: Follow-up reminders, email format, and daily report

The system shall implement the follow-up reminder workflow in section 6A.

**Email format.** Every email drafted by the AI shall:

-   Be a reply inside the existing Gmail thread, addressed to exactly the recipients of the firm's most recent message in that thread. No new recipients, no forwarding, no attachments.
-   Open with "Dear Counsel," for an attorney's office, otherwise "Dear {Name},".
-   Contain one or two short sentences, at most four to five lines, saying what is being followed up and politely asking for an update. Use only facts from the thread and the outstanding items.
-   End with "Regards," followed by the firm's sign-off line. For the first firm this line is **Baksh Law Closing**. No personal name, of the sender or of the recipient, appears after "Regards,".
-   Include the firm's standard footer and confidentiality disclaimer, unchanged, and any office-hours notice only within its stated dates.
-   Never contain internal notes, amounts, or staff names copied from the Clio task description.

**Reminder history.** For each thread and task the system shall store the original request date, each reminder date actually sent, the last reminder date, whether a response arrived, and whether staff engaged. Drafts, failed sends, and acknowledgments do not count as reminders.

**Daily report.** The system shall keep one report for each day and bring it up to date whenever the monitor learns something, so that the report always shows the state of the day so far. It reports:

-   When the first look of the day began, when the report was last updated, and how many follow-ups are being looked at at that moment.
-   Tasks retrieved, follow-up tasks kept, skipped, and not processed.
-   Responses received, and matters that need staff attention.
-   Tasks skipped because staff engaged today.
-   Reminders drafted or sent: person, matter, reason, reminder day, and Gmail label.
-   Call tasks created or proposed, and existing call tasks found.
-   Exceptions: no thread found, person unclear, missing Clio data, excluded matters, and Gmail or Clio errors.

A failed tool or integration must be reported as an error, never as "no reminders needed". The next look tries again without anyone starting it, and the error stays in the report until the tool works again.

An item that staff have dealt with in the review interface is not raised again on the same day.

### FR-13: Many firms and two ways to run

The product is used by us and given to other law firms.

The system shall: - Store a firm identifier on every record. - Enforce the separation of firms inside the database (PostgreSQL row-level security), not only in application code. - Run from one build in two ways: installed on a firm's own machines with a single firm, or hosted by us with many firms. - Keep each firm's Gmail and Clio connections, AI settings, instructions, and audit log separate. - Store OAuth tokens and AI keys encrypted, per firm.

Firm-specific values in this document describe the first firm. They are stored as per-firm settings, not written into the code: the sign-off line, the footer and disclaimer, the business hours and timezone, the Clio custom-field names, the follow-up task name rule, and the firm instructions. The two Gmail label names are the default for every firm.

Billing and payments are not part of the first release.

### FR-14: AI provider choice

The system shall: - Let each firm's administrator choose one AI provider: a local Qwen model served by Ollama, AWS Bedrock, the OpenAI API, or OpenRouter (added on 25 December 2026 at the owner's request, with a list of the provider's models to choose from and a check of the key and model before saving). - Store per firm the endpoint address, the model name, and the key, with the key encrypted. Model names are settings, not code. - Never fall back automatically from a local model to a cloud provider. Changing provider is an administrator action and is written to the audit log. - Apply the same output check (FR-07) to every provider: one retry on invalid output, then human review. - Provide per-firm settings for timeout, context size, and the number of AI jobs run at once, because local hardware differs. - Run the same firm-reviewed evaluation set against a provider before a firm turns it on.

Ollama, OpenAI, AWS Bedrock, and OpenRouter all accept the same OpenAI-style chat request, so one code path serves all four; only the address, model name, and key differ. Still to test: that each chosen model returns output in the required schema.

### FR-15: Web app

The system shall provide a web app (Next.js) in which: - Users sign in with Google, or with their email address and a password that an administrator gave them. Nobody signs up. Signing in does not connect a mailbox. - An administrator connects Gmail and Clio by approving access on Google's and Clio's own consent pages. The product never sees a Gmail or Clio password, and access can be withdrawn at any time. - Administrators choose the AI provider, set business hours, manage instruction versions, and manage user roles. - Staff see the daily report, the items that need review, and proposed Clio changes to approve or reject. - Administrators see the audit log and failed jobs, and can replay a failed job safely.

**Added in version 1.7: deleting a mailbox, and resetting the data.** Both are for an administrator, both ask first, and neither can be undone or changes anything in Gmail or Clio.

-   **Deleting a mailbox deletes its data.** A mailbox that is not connected can be deleted. The system then keeps nothing about it: its review items and their approvals, the emails it noted, its conversations and the AI's text about them, its follow-ups with their reminder history, its lines in the stored daily reports, and the record of what was drafted, sent or labelled in it. The audit log gets one line that says who deleted it. The default mailbox can be deleted only while no other mailbox is connected; otherwise that one is made the default first.
-   **Resetting the data** empties the firm's work: the daily reports, the review queue, the follow-ups, the noted emails, the conversations of matters, the system's copy of Clio's tasks and matters, the record of what it did, and the audit log, which afterwards holds one line about the reset. Users, settings, instructions and connections stay. Automatic sending is switched off for every mailbox, because the system no longer knows which reminders it already wrote and writes them again: as drafts they cannot reach anyone a second time.

### FR-16: Who sent an email

Several people can send from one firm mailbox. For each email that was sent from a connected mailbox, the web app shows who sent it and how the system knows:

-   The system sent it after a named person approved it, or sent it by itself (its own record of what it sent).
-   Gmail names a delegate: a person who signed in as themselves and sent from the firm mailbox they have delegated access to. The firm can switch this mark off in Gmail; then nothing names the person.
-   The mailbox is one user's own account.
-   Otherwise: "Sent from the mailbox's address, individual sender unknown." When several people sign in to one mailbox with its password, Gmail knows the account and not the person.

The system never takes a person from a name in the From line or from a signature. For email that arrived, it shows the From address and names nobody. The people it can name are the firm's users (section 5). A list of delegates, Google's audit log and the Google Workspace directory need the firm's Workspace administrator and are not read.

### FR-17: The conversations of a matter

Different staff can write to the same person about the same matter in separate email conversations. The system shall:

-   Keep, for each matter, which conversations in the firm's mailboxes belong to it. A conversation belongs to a matter when the reply workflow matched an email of it (FR-05), when the firm follows up on the matter in it, or when the firm itself wrote in it and its own words name the matter's number, or its recipient is a contact of that matter and of no other. A subject that looks alike is never enough.
-   Keep who is in a conversation and when, and never what was said. The emails are read from Gmail when a person opens the matter.
-   List every open matter with two or more conversations on the Conversations screen: matter, client, number of conversations, subjects, participants, who of the firm wrote (FR-16), the last email, why it is listed, and its status. The matters whose conversations most look like one that was split come first: the same outside person, written to from different mailboxes or by different people of the firm.
-   Count the same conversation in two mailboxes of the firm once.
-   Let staff say: reviewed, keep separate, or, for one conversation, not this matter's. A matter that was reviewed or kept separate is open again when another conversation joins it.
-   Never alter or delete an original conversation. Gmail cannot join conversations, and the system does not copy old emails into a new one.
-   Respect the mailboxes a staff member may see (section 5): of conversations in other mailboxes only the number is told.
-   **Context.** On request, have the firm's AI write what chosen conversations of the matter say: who asked for what, what was answered, and what is still open. It is shown on top of the matter's page, marked as written by AI, to staff who may see every conversation it was written from. It is part of no email. An email from outside that cannot be relied on (FR-06) is not given to the AI, and the page says how many were left out.
-   **One new conversation.** Let a staff member start one new conversation in place of chosen conversations of a matter:
    -   They choose the conversations, and which of the people in them to write to. Each person is shown with their role on the matter, or as no contact of the matter. Nobody else can be added.
    -   A confirmation shows the conversations it replaces, the people, the mailbox, the subject and the text, which the person can change, and says that a draft is created and nothing is sent. It warns when the chosen people were never in one conversation together, because one email shows each of them who the others are.
    -   The system creates the email once, as a draft in that mailbox, inside business hours (FR-10), with the firm's closing line and footer (FR-12). The matter's status is "Consolidation requested".
    -   They can attach files to it: up to 10 files, 20 MB in all, of any type. The draft carries them. The files are kept, encrypted, only until the draft exists or the request ends without one; the audit log holds their names and sizes, never their content.
    -   The system never sends this draft, also when automatic sending is on (FR-09). A person reads it in Gmail and sends it there.
    -   When the draft was sent, the status is "Consolidation completed", the new conversation is one of the matter's, and the sent email carries the label Email Replies (FR-08). When the draft was deleted in Gmail, the request ends and the matter counts as reviewed.

### FR-18: Email dashboard and the lists of contacts

The system shall list the email in the firm's connected mailboxes that nobody has dealt with, so that staff see it without opening each mailbox.

-   **One rule.** An email is listed while it is unread in Gmail, nobody of the firm has answered it, 60 minutes have passed since it arrived, and it arrived in the last 24 hours. It leaves the list when somebody reads it or the firm answers it. There is one status, "Unread + Unanswered", with the reason: nobody has answered, or the firm answered earlier and a newer email waits.
-   **What counts as an answer.** An email the firm really sent after it: from the mailbox itself, or from a known address of the firm that Gmail verified (FR-06). A draft answers nothing. An email that only claims to be the firm's answers nothing either.
-   **Four lists.** Staff Responders holds every such email, with a filter by mailbox. Priority Contacts, VIP Clients and New Client Leads hold those whose sender is on the list of that name. A new client lead is an email from a lead source: an address that inquiries arrive from, such as the firm's website form. No AI decides it. An address may stand on more than one list, and its email is then on each.
-   **The priority contacts and the VIP clients come from Clio.** Nobody types a name or an address on these two lists: both are Clio's, and the system reads them again with each regular reading of Clio.
    -   Every contact that Clio counts as a client and that has an email address is a priority contact, without anybody adding it, with every address Clio has for it. It leaves the list when Clio no longer has it as a client with an address. Nobody removes it in the web app.
    -   Staff choose the VIP clients, and may add further priority contacts such as a lender or an attorney, by searching Clio's contacts on the list's screen. Only a contact with an email address in Clio is offered, and none that the list holds already. What staff added, staff can remove.
    -   A contact without an email address in Clio is on no list.
    -   Clio is only read. Nothing is changed there.
-   **The lead sources are typed:** each has a name and an email address, and every signed-in person of the firm can add, change and remove one on the list's screen.
-   Each change that a person makes to a list is in the audit log.
-   **A row** shows when the email arrived, how long it has waited, who sent it, its subject, the matter when the conversation is linked to one (FR-17), the mailbox, and links that open it in Gmail. "Preview email" reads the email from Gmail at that moment and shows it as plain text; it stays unread in Gmail.
-   **No email text is kept.** The system keeps who wrote last in a conversation, when, and what the firm did after it. That is the same rule as for a matter's conversations (FR-17).
-   **The Dashboard** is the first screen after sign-in. It is one list of every waiting email, each email once and the longest wait first, and the four lists are tabs that narrow it. A tab shows its list's count and its longest wait. Above the list stand three figures for the last 24 hours: the mailboxes that are connected, the conversations that got an email from outside, and how many of those are unread. Beside the list, each mailbox is named with when Gmail was last asked about it and how much waits in it.
-   **Freshness.** Gmail is asked with each check of a mailbox (FR-01), about once a minute, and the screens read again every 15 seconds. A mailbox that is not connected is named as not checked, and its email is not listed: old knowledge must not look like "nothing waits".
-   **Desktop alerts.** A browser that the person allowed shows an alert for an email the first time that computer sees it listed, while one of the email screens is open.
-   **Searching and printing.** Each list can be searched and printed.
-   It respects the mailboxes a staff member may see (section 5).

### FR-19: Email replies

The system shall show, for the latest conversations in which somebody outside the firm wrote, what the firm did after it. The state comes from what is in Gmail, never from an assumption:

-   **Awaiting staff response:** somebody else wrote last, and no draft waits in the conversation.
-   **In progress:** somebody else wrote last, and a draft waits in the conversation. Nothing was sent.
-   **Completed:** the firm sent the last email. A draft never makes a conversation completed.

A new email from outside moves a completed conversation back to awaiting. Each row shows the subject, the sender, the mailbox, the matter when one is linked, when the email arrived, the firm's last email with who sent it where that is proven (FR-16), whether it is still unread, Gmail's id of the conversation, and a link that opens it in Gmail.

### FR-20: Bank closing files

The firm keeps a list of its bank closing files, one row for each file: file status, CLIO number, received on, property address, client, lender, referred by, file category, issues, title CTC, lender CTC, closed on, month and year of the closing, and remarks.

-   **Six statuses:** Scheduled, Active, Adjourned, Hold, Closed, Dead. A new file is Active. Open means Scheduled, Active, Adjourned or Hold.
-   **A new file** needs the date it was received, the property address, the client and the lender. A file that exists needs only its address, because older files lack the rest. Month and year come from the closing date.
-   **Staff keep the list by hand:** every signed-in person of the firm can add a file and change one, also its status from the list. Nothing is read from or written to Clio, Gmail or another program; the CLIO number is text. There is no deleting.
-   **Two people at once.** A save that would overwrite what someone else saved in the meantime is refused, and the person is shown the newer file.
-   **The screen** counts all, open and matching files, and can search, show open files only, filter by a range of dates and by the values of each column, hide columns, sort, and export the matching rows as an Excel workbook with a coloured heading row and Excel's filter, or print them (also to a PDF) under the firm's name. For each of the three a person chooses which columns go out.
-   Each new file and each change is in the audit log, with the names of the fields that changed and never their values.
-   A reset of the firm's data (FR-15) keeps the files.

### FR-21: Matters and tasks from Clio

The web app shall show the firm's matters and tasks as Clio has them, without keeping a copy and without changing anything in Clio:

-   **Matters:** number, description, client, responsible attorney, Clio's own status (Open, Pending, Closed), practice area and the date it was opened, with a filter by status, a search, sorting and pages, all done by Clio. A matter's page adds its custom fields, its contacts with their roles, and its tasks.
-   **Tasks:** name, matter, assignee, due date, the date it was created, and the status exactly as Clio gives it. Overdue is worked out by the backend from the due date and the firm's timezone (FR-03).
-   **What the system did is told apart from what Clio says.** A note beside a task says what the follow-up monitor did with it, in a column of its own. A task the monitor skipped is never shown as completed.
-   **A custom reminder** can be set, moved and removed beside a follow-up task that the monitor follows (section 6A, step 11). It is the system's own record, and nothing changes in Clio. Each change is in the audit log.
-   Each row opens the record in Clio. When Clio cannot be reached, the screen says so.

### Adding features later

Each feature is its own package in the backend and its own pages in the web app, on a shared core (sign-in, Gmail, Clio, AI, business hours, audit). The first feature is follow-up reminders (section 6A). The second is email replies (Workflows A and B). Version 2.0 added four that share nothing but that core: the email dashboard (FR-18, FR-19), the bank closing files (FR-20), and the screens that read Clio (FR-21).

------------------------------------------------------------------------

## 8. Non-Functional Requirements

### Security and privacy

-   Encrypt network traffic using TLS.
-   Encrypt sensitive persisted data and secrets at rest.
-   Store OAuth tokens in a managed secrets store or equivalent protected storage.
-   Redact sensitive information from application logs.
-   Restrict access by role and matter-level authorization where required.
-   Keep each firm's data separate in the database (FR-13).
-   Define retention and deletion policies with the law firm.
-   Maintain an auditable record of access and changes.
-   Review vendor data-processing terms and AI data handling before production use.
-   Do not use real client data in development or test environments unless explicitly approved and protected.

### Reliability

-   No duplicate external actions.
-   Recover from worker restarts without losing queued jobs.
-   Handle duplicate and out-of-order change events.
-   Reconcile missed changes.
-   Make all write operations idempotent where supported.
-   Fail closed: if authorization, matching, time-window, or validation checks fail, do not perform the action.

### Performance

Initial targets to validate: - New email detected: within about 60 seconds of arrival. - Queue-to-processing start: within 2 minutes during operating hours under normal load. - Typical recommendation generation: within 60 seconds after required data is available, on a cloud provider. A local model may be slower, depending on the firm's hardware; measure it per firm. - Large threads and attachments may take longer and should be processed asynchronously.

### Scalability

-   Separate ingestion from processing workers.
-   Support configurable concurrency.
-   Respect Gmail and Clio API quotas.
-   The API holds no state. Add workers to handle more firms.
-   Limit the AI jobs run at once per firm, so one slow local model does not hold up other firms.

------------------------------------------------------------------------

## 9. Proposed Technical Architecture

``` text
     Next.js web app  --JSON-->  Go API (holds no state)
                                       |
                                  PostgreSQL
                data + job queue (River); firms kept separate
                                       |
                        Go workers (add more to scale)
                                       |
            +--------------------------+--------------------------+
            |                          |                          |
    Gmail history check         Clio task check          Follow-up monitor
      every 60 seconds          every 15 minutes       (every 15 minutes, and
            |                          |               when an email arrives)
            |                          |                          |
            +--------------------------+--------------------------+
                                       |
                              Business-hours Gate
                           (America/New_York, 9–19)
                                       |
                               Context & Matching
                                       |
                         AI provider chosen by the firm
                   local Qwen (Ollama) | AWS Bedrock | OpenAI
                                       |
                           Schema / Policy Validator
                                       |
                    +------------------+------------------+
                    |                                     |
            Gmail Draft + Label                   Clio change after
          (staff send it, or the                   staff approval
          system where switched on)
                    |                                     |
                    +------------------+------------------+
                                       |
                             Audit Log / PostgreSQL
```

Gmail is checked around the clock, and what it finds is recorded. Clio and the follow-up monitor work during business hours. The business-hours gate decides when the system may act.

### Component responsibilities

  -----------------------------------------------------------------------
  Component                           Responsibility
  ----------------------------------- -----------------------------------
  Go API                              Sign-in, settings, review, and
                                      approval requests from the web app

  Go worker                           Background jobs: Gmail and Clio
                                      checks, the follow-up monitor,
                                      matching, AI calls, drafts,
                                      retries

  Gmail adapter                       OAuth, history checks, messages,
                                      threads, drafts, labels

  Clio adapter                        OAuth, tasks, matters, custom
                                      fields, approved updates

  PostgreSQL                          Application state, mappings,
                                      approvals, audit records, and the
                                      job queue (River)

  AI adapter                          Sends context to the firm's chosen
                                      provider and checks the output

  Next.js web app                     Settings, human review, daily
                                      report, logs

  Monitoring                          Health, alerts, logs, and
                                      operational metrics
  -----------------------------------------------------------------------

The API and the worker are the same Go program, started in a different mode.

### Why the job queue is inside PostgreSQL

A job is saved in the same database transaction as the data it belongs to, so a restart cannot leave one without the other. River's unique jobs prevent the same work being done twice, its scheduled jobs start the checks every minute, and a job that arrives outside business hours is postponed to the next window. There is one less service to run on a firm's own machines. Redis is added only if the queue outgrows PostgreSQL.

### Deployment

The same container images run in both ways:

-   **On a firm's own machines:** Docker Compose with the backend, the web app, PostgreSQL, and, if the firm uses a local model, Ollama. One firm.
-   **Hosted by us:** the same images with a managed PostgreSQL and more workers. Many firms.

PostgreSQL can be a managed service (for example Supabase, Neon, or AWS) or a container. The product uses plain PostgreSQL only, with no provider-specific extras, so it can move between them.

In both cases: HTTPS, separate development, staging, and production environments, automated backups with tested restores, and central monitoring and error reporting. The final hosting choice should consider each firm's security, residency, vendor, and operational requirements.

------------------------------------------------------------------------

## 10. Data Model (Initial)

Suggested core tables. Every table below except `firms` also has a `firm_id` column, and PostgreSQL row-level security limits each request to one firm (FR-13).

### `firms`

-   `id`
-   `name`
-   `timezone`, `business_hours`
-   `sign_off_line`, `footer`
-   `ai_provider` (`local`, `bedrock`, `openai`, `openrouter`)
-   `ai_endpoint`, `ai_model`, `ai_key_encrypted`
-   `created_at`

### `users`

-   `id`
-   `google_account_reference`
-   `role`
-   `created_at`

### `integrations`

-   `id`
-   `provider` (`gmail`, `clio`)
-   `account_reference`
-   `status`
-   `scopes`
-   `credentials_encrypted` (OAuth tokens)
-   `sync_position` (for Gmail, the last history position read)
-   `last_successful_sync_at`
-   `created_at`
-   `updated_at`

### `email_messages`

-   `id`
-   `provider_message_id`
-   `provider_thread_id`
-   `sender`
-   `subject`
-   `received_at`
-   `processing_status`
-   `content_reference` or encrypted content, if retention is approved
-   `created_at`

### `clio_tasks`

-   `id`
-   `provider_task_id`
-   `matter_id`
-   `description`
-   `due_date`
-   `status`
-   `assignee_reference`
-   `last_synced_at`

### `matters`

-   `id`
-   `provider_matter_id`
-   `display_reference`
-   `status`
-   `last_synced_at`

### `task_custom_fields`

-   `id`
-   `provider_record_type`
-   `provider_record_id`
-   `field_id`
-   `field_name`
-   `field_value`
-   `last_synced_at`

### `email_task_matches`

-   `id`
-   `email_message_id`
-   `clio_task_id`
-   `matter_id`
-   `match_method`
-   `confidence`
-   `evidence`
-   `review_status`

### `ai_recommendations`

-   `id`
-   `email_message_id`
-   `clio_task_id`
-   `instruction_version`
-   `model_identifier`
-   `output`
-   `validation_status`
-   `review_status`
-   `created_at`

### `approvals`

-   `id`
-   `recommendation_id`
-   `reviewer_id`
-   `decision`
-   `edited_response`
-   `reviewed_at`

### `action_executions`

-   `id`
-   `approval_id`
-   `action_type`
-   `target_provider`
-   `target_record_id`
-   `idempotency_key`
-   `execution_status`
-   `provider_response_reference`
-   `gmail_label_name` (`Task Draft (Clio)` or `Email Replies`, when the action is an external draft or send)
-   `gmail_label_id`
-   `executed_at`

### `reminder_events`

-   `id`
-   `clio_task_id`
-   `matter_id`
-   `provider_thread_id`
-   `recipient_reference`
-   `event_type` (`original_request`, `reminder_sent`, `response_received`, `staff_engagement`, `call_task_created`)
-   `event_date` (New York calendar date)
-   `provider_message_id`
-   `created_at`

### `audit_events`

-   `id`
-   `actor_type`
-   `actor_id`
-   `event_type`
-   `resource_type`
-   `resource_id`
-   `metadata_redacted`
-   `created_at`

Do not store full email bodies or attachments by default. Persist only what is necessary, under a firm-approved retention policy.

------------------------------------------------------------------------

## 11. Error Handling and Edge Cases

The system must handle:

-   The same Gmail change seen more than once.
-   A saved Gmail history position that Gmail no longer accepts, which needs a full resynchronization.
-   Missed Gmail history events.
-   The firm's local model being offline, slow, or returning invalid output.
-   The AI provider being changed while jobs are waiting.
-   Clio API downtime or rate limiting.
-   Expired or revoked OAuth credentials.
-   Tasks with no due date.
-   Completed tasks that still appear in a cached result.
-   Missing or inaccessible matter associations.
-   Custom fields stored on a different resource than expected.
-   Multiple tasks matching one email.
-   Multiple matters matching one thread.
-   Email threads with conflicting or outdated information.
-   Attachments that cannot be safely extracted.
-   Emails containing prompt injection attempts.
-   Events arriving outside business hours.
-   A task changing after AI analysis but before approval.
-   A user revoking approval or losing access before execution.
-   AI returning malformed or unsupported output.
-   Missing, renamed, or inaccessible Gmail labels **Task Draft (Clio)** or **Email Replies**.
-   An external draft or send succeeding while label application fails.

Default behavior for uncertain or failed cases: queue for human review; do not take external action.

------------------------------------------------------------------------

## 12. Security, Legal, and Compliance Considerations

Before production: 1. Obtain written approval from the firm for the integrations and AI use case. 2. Confirm the firm's confidentiality, privilege, retention, and data-residency requirements. 3. Review Gmail, Clio, hosting, and AI-provider contractual terms and data-processing arrangements. 4. Determine whether client consent or additional disclosures are required. 5. Define who can access each matter and its associated email context. 6. Define retention and deletion periods for messages, prompts, model outputs, and audit records. 7. Conduct security testing and an access-control review. 8. Establish incident response and credential-revocation procedures.

For the hosted version, Google must verify the product's Gmail access, including a security assessment, before launch. This has a long lead time and should be started first.

Where the AI runs changes where firm data goes. With a local model, email and matter content stays on the firm's own machines. With AWS Bedrock or OpenAI, it is sent to that provider. With OpenRouter, it is sent to OpenRouter and to the provider it chooses for the model. The firm's administrator makes this choice, and it is recorded in the audit log.

This product is an administrative assistant, not a legal decision-maker. A licensed professional remains responsible for legal judgment, deadlines, filings, and client advice.

------------------------------------------------------------------------

## 13. MVP Acceptance Criteria

The MVP is ready for a controlled pilot when all of the following are true:

-   [ ] Gmail can be connected using approved OAuth scopes, including permission to create drafts and apply labels.
-   [ ] New Gmail events are ingested and deduplicated.
-   [ ] Full thread context can be retrieved.
-   [ ] Missed Gmail events can be recovered through reconciliation.
-   [ ] Clio tasks can be retrieved and paginated correctly.
-   [ ] Associated matters can be retrieved where authorized.
-   [ ] The firm's custom-field locations and identifiers are verified.
-   [ ] Due-today and overdue classification passes timezone and daylight-saving tests.
-   [ ] Email-to-task matching shows evidence and handles ambiguity safely.
-   [ ] AI output follows the approved schema and is validated.
-   [ ] The firm's prompt/instruction version is recorded for each recommendation.
-   [ ] Out-of-hours events are queued and not processed for normal actions.
-   [ ] Staff can approve, edit, and reject recommendations.
-   [ ] Every external email is created as a labeled Gmail draft. It is sent automatically only for a firm whose administrator switched sending on, and then only when every check passed.
-   [ ] With sending switched off, nothing is sent: the product behaves as in version 1.3.
-   [ ] An answer that the checks have a doubt about is never sent without a person's approval.
-   [ ] Nothing is sent twice, outside business hours, or after a person changed the draft.
-   [ ] Automatic mail is never answered automatically, and at most one answer a day is sent automatically in one conversation.
-   [ ] Every external draft or sent message is labeled with either **Task Draft (Clio)** or **Email Replies**.
-   [ ] Task-driven external mail receives the **Task Draft (Clio)** label.
-   [ ] Incoming-email replies receive the **Email Replies** label.
-   [ ] A draft or send is not treated as complete if the required label cannot be applied.
-   [ ] Clio updates require explicit authorization and approval.
-   [ ] Duplicate actions are prevented.
-   [ ] Failures, retries, and manual replays are observable.
-   [ ] Audit records capture every approval and external action.
-   [ ] A follow-up task whose person has replied gets no reminder.
-   [ ] A follow-up task gets no reminder when staff engaged that day.
-   [ ] At most one reminder is created per thread per day, and drafts are not counted as reminders.
-   [ ] After three reminder days without a reply, or the number the firm chose, one High-priority call task is created or proposed, and never duplicated.
-   [ ] Every AI-drafted email ends with "Regards," and the firm's sign-off line ("Baksh Law Closing" for the first firm), with no personal name after "Regards,".
-   [ ] The daily report is kept up to date through the day and reports tool failures as errors.
-   [ ] A follow-up is looked at again when an email arrives in its conversation, and within 15 minutes of a change to its task or matter in Clio. A follow-up that has not changed is not analysed again.
-   [ ] A reply that arrives before staff have sent the reminder takes the unsent draft back and is reported as a response.
-   [ ] A test shows that one firm cannot read another firm's records.
-   [ ] An administrator can switch the AI provider, and the change is in the audit log.
-   [ ] The follow-up criteria above pass on each AI provider the firm may use.
-   [ ] Staff can complete a full day in the web app without anyone touching the database.
-   [ ] Security and privacy review is completed.

------------------------------------------------------------------------

## 14. Testing Strategy

### Unit tests

-   Date classification and timezone boundaries.
-   Matching and confidence rules.
-   Business-hours gate.
-   Permission checks.
-   Output schema validation.
-   Gmail label selection rules.
-   Idempotency key generation.
-   Retry and failure classification.

### Integration tests

-   Gmail OAuth, history check, message, thread, draft, and label flows.
-   Clio OAuth, task, matter, custom-field, and approved update flows.
-   PostgreSQL persistence and job queue behavior, including a restart while jobs are waiting.
-   Structured-output validation on each AI provider: local Qwen, AWS Bedrock, and OpenAI.
-   Firm separation: a request for one firm returns no rows of another firm.
-   Token renewal and revoked-credential handling.

### End-to-end tests

-   New email during working hours.
-   New email outside working hours.
-   Email with a long thread.
-   Email matching one task.
-   Email matching multiple possible matters.
-   Due-today and overdue task review.
-   Follow-up task where the person has replied: no reminder.
-   Follow-up task with staff engagement today: no reminder.
-   Third reminder day reached: call task proposed, no fourth reminder.
-   Follow-up task that falls due, or is corrected in Clio, during the day: picked up at the next look.
-   Reply arrives after the reminder was drafted: the draft is taken back and the response is reported.
-   Sign-off is "Regards," and the firm's sign-off line on every draft.
-   Missing custom fields.
-   Human approval and rejection.
-   Approved draft creation.
-   Task-driven draft or send labeled **Task Draft (Clio)**.
-   Reply to an incoming email labeled **Email Replies**.
-   Label-application failure after draft creation.
-   Approved Clio update.
-   Duplicate change and retry scenarios.
-   Daylight-saving transition scenarios.

### Pilot evaluation

Use firm-approved, de-identified or otherwise authorized test cases. Have staff label the correct matter/task, classification, and acceptable response. Measure matching accuracy, draft acceptance, edit distance, unsupported claims, and review time saved.

------------------------------------------------------------------------

## 15. Delivery Plan

  -----------------------------------------------------------------------
  Phase                   Deliverable             Exit condition
  ----------------------- ----------------------- -----------------------
  0\. Discovery           Confirm Clio            API and workflow
                          product/API, custom     assumptions verified
                          fields, Gmail account   
                          model, labels,          
                          permissions, policies                

  1\. Integration         Gmail and Clio OAuth    Read-only integration
  foundation              adapters                tests pass

  2\. Synchronization     Gmail events/threads    Reliable ingestion and
                          and Clio tasks/matters  reconciliation

  3\. Rules engine        Due status, timezone,   Deterministic tests
                          matching                pass

  4\. AI layer            Prompt versioning,      Firm-reviewed
                          context construction,   evaluation passes
                          structured output       

  5\. Approval            Review interface, Gmail Human approval, label,
                          drafts, Gmail labels,   and audit tests pass
                          approved Clio updates                 

  6\. Production          Security, monitoring,   Operational and
  readiness               retries, backups,       security sign-off
                          deployment              

  7\. Controlled pilot    Limited users and       Firm approves measured
                          mailbox/matter scope    performance
  -----------------------------------------------------------------------

**Added in version 1.2.** Phase 0 also starts Google's verification of Gmail access for the hosted version, registers the Clio developer app, and sizes the hardware for a local model. Phase 1 also builds the skeleton: the database with firm separation, Google sign-in, the job queue, and Docker Compose. Phase 4 runs the evaluation on each AI provider. Phase 5 includes the web app. The follow-up reminder feature is built first, and email replies second.

Timelines should be estimated after discovery, API access, and approval requirements are confirmed.

------------------------------------------------------------------------

## 16. Open Questions and Decisions Required

These questions must be answered before implementation is finalized.

**Answered in discovery (December 2026):**

-   Question 1: the product is Clio Manage.
-   Question 3: custom fields are on the matter. The other side's attorney is a related contact with a role.
-   Question 6: there are three firm mailboxes. Reminders are sent from the Closings mailbox, which is the firm's default mailbox since version 1.5.
-   Question 23 (answered December 29, 2026): bank-closing matters get reminders. They come from the mailbox that the firm sets to handle the bank-closing field (section 6A, step 1). An answer to an email about a bank-closing matter still stays a draft where answers are sent (FR-09).
-   Question 9: drafts go in the original thread, to the same recipients as the firm's last message.
-   Question 10, in part: the two labels are confirmed by the firm. Whether they already exist in Gmail is still to check.
-   Question 13: a reminder reply in the thread, a call task after three reminder days, and the daily report (section 6A).
-   Question 16, in part: business days, still to confirm with the firm.
-   Question 24 (answered in version 1.2): yes, Clio webhooks cover task changes (see FR-02). The first release still polls.
-   Decided in version 1.3 (December 24, 2026): follow-ups are monitored all through business hours and on each arriving email, not in one run at 9:00 AM (Workflow C and section 6A).

**Assumed by the build until the firm decides (version 1.3).** The numbers are the questions below.

-   4: the only change the system makes in Clio is creating the approved call task.
-   5: all open tasks are read, whoever they are assigned to.
-   7: every incoming email in every connected mailbox is looked at, except spam and trash.
-   8: attachments are not opened. The AI is given their file names only.
-   10: the label goes on the message the draft answers (FR-08). An administrator can create a missing label from the Connections screen.
-   12: the firm's instructions are in Settings, with versions. Administrators edit them.
-   14: a match needs 0.8 and strong evidence (FR-05). An answer the AI is less than 0.7 sure of goes to a person.
-   15: nothing is sent, and nothing changes in Clio, without a person.
-   16: Monday to Friday by default. The firm can change the days and the hours in Settings.
-   17: holidays are not excluded. A reminder or the due date of a call task can fall on one.
-   18: 7:00 PM counts as closed.
-   19: alerts go to the audit log, the program's log, and an address the installer can set.
-   20 and 22: nothing is deleted. There is no retention period yet.
-   21: two roles, administrator and staff. There is no access per matter.
-   25: a reminder is due on every working day on which the task is due or overdue.
-   28: each installation uses its own Google and Clio app.
-   29: the model name is a setting.

**New questions:**

-   23\. Should bank-closing matters be included, and are their emails sent from the Bank Closings mailbox? They are a large share of the open follow-ups. Answered above: yes, from the mailbox the firm chooses.
-   24\. Do Clio webhooks cover task changes, or must tasks be polled? Answered above.
-   25\. Should the same person be reminded every business day, or every three to four days as staff do now?

**New questions in version 1.2, for the CTO:**

-   26\. Who pays for AI processing: always the firm, or do we ever?
-   27\. Does the hosted version ship at launch together with the install on a firm's own machines, or does it come later? This document assumes both, from one build.
-   28\. When a firm runs its own copy, does it register its own Google and Clio apps, or use ours?
-   29\. Which exact models: the Qwen version for local use, and which models on AWS Bedrock and OpenAI?
-   30\. Go is chosen over Rust for the backend, because Google maintains the Go library for Gmail and Go is faster to build in. Confirm.

### Clio

1.  Is the firm's product Clio Manage, Clio Grow, or another Clio product?
2.  Which exact Clio task fields are required?
3.  Are the custom fields on Matters, Contacts, or another resource?
4.  Which task changes may the automation perform?
5.  Should the system process all active tasks or only tasks assigned to selected staff?

### Gmail

6.  Is this one shared mailbox or multiple staff mailboxes?
7.  Should the automation process every incoming email or only selected labels, senders, or categories?
8.  Should attachments be read, and which file types are allowed?
9.  Should the system create drafts in the original thread or standalone drafts?
10. Do the Gmail labels **Task Draft (Clio)** and **Email Replies** already exist, and should they be applied to the draft, the thread, or both?
11. If a Clio-task draft is later sent, should the sent message keep **Task Draft (Clio)** or move to another firm label?

### AI and actions

12. Where is the existing firm instruction prompt stored, and who can edit it?
13. What does "respond to a task" mean operationally: Gmail draft, Gmail send, Clio note, task status change, or more than one?
14. What confidence threshold and ambiguity rules require human review?
15. Are any actions permitted automatically after the pilot? If yes, which exact actions and under what conditions? (Answered in version 1.4 for email: sending reminders and answers that passed every check, as a setting of each firm; see FR-09. Clio changes still need approval.)

### Schedule and operations

16. Does the 9 AM--7 PM window apply Monday--Friday only, or every day?
17. Should US federal holidays and firm-specific holidays be excluded?
18. Should events received at exactly 7 PM wait until the next working window?
19. Who receives failure alerts and handles failed jobs?

### Security and governance

20. What are the firm's approved AI-provider and data-retention requirements?
21. What user roles and matter-level access restrictions must be enforced?
22. What audit retention period is required?

------------------------------------------------------------------------

## 17. Key Risks and Mitigations

  -----------------------------------------------------------------------
  Risk                                Mitigation
  ----------------------------------- -----------------------------------
  Incorrect email-to-matter match     Evidence-based matching and
                                      mandatory review for ambiguity

  AI invents or misstates facts       Grounded context, schema
                                      validation, source evidence, human
                                      approval

  Prompt injection in email content   Treat all external content as
                                      untrusted data

  An automatic email that should not  Off until the firm switches it on;
  have gone out (version 1.4)         only a draft the system made, once,
                                      in business hours; an answer with
                                      a doubt waits for a person; no
                                      answer to automatic mail; one
                                      automatic answer a day in a
                                      conversation; every sending in the
                                      audit log

  Missed Gmail changes                History reconciliation and
                                      monitoring

  Expired credentials                 Renewal monitoring and
                                      administrator alerts

  Incorrect due-date interpretation   Deterministic New York timezone
                                      rules and boundary tests

  Duplicate task updates or drafts    Idempotency and execution ledger

  External mail created without the   Apply the required label in the
  correct Gmail label                 same execution step and fail
                                      closed if labeling fails

  Unauthorized disclosure             Least privilege, access controls,
                                      encryption, data minimization

  Stale task state                    Re-fetch and validate immediately
                                      before execution

  Google's verification of Gmail      Start it in phase 0
  access delays the hosted launch

  A local model writes worse drafts   Output check, evaluation before a
  than a cloud model                  firm turns it on, unsure cases go
                                      to staff

  One firm sees another firm's data   Separation enforced in the
                                      database and tested

  A slow local model backs up the     Per-firm limit on AI jobs; the
  queue                               daily report shows what was not
                                      processed
  -----------------------------------------------------------------------

------------------------------------------------------------------------

## 18. Final Recommendation

Build the system as **one Go backend, one PostgreSQL database, and one Next.js web app**:

-   Go for the API and the background workers, from one program.
-   PostgreSQL for durable records, auditability, and the job queue.
-   Next.js for the web app.
-   Gmail API and Clio Manage API for official integrations.
-   An AI provider chosen by each firm: local Qwen, AWS Bedrock, or OpenAI.
-   One build that we use ourselves and give to other law firms.

Keep event ingestion available 24/7, enforce the 9 AM--7 PM `America/New_York` action window in the backend, label every external draft or sent message as either **Task Draft (Clio)** or **Email Replies**, and launch with human approval for all external and consequential actions.

The first workflow to deliver is the follow-up reminder workflow in section 6A. It is the firm's original requirement, and a draft-only version has already been run once on the firm's live data.

The most important pre-development task is discovery: verify the firm's Clio product, actual custom-field model, Gmail mailbox structure, Gmail label names and placement, exact meaning of "respond to a task," and approved data-handling policy. These determine the integration design and prevent building against incorrect assumptions.
