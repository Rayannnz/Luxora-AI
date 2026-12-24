# Product Requirements Document (PRD)

## AI-Powered Gmail + Clio Task Assistant

**Document status:** Draft for discovery and technical validation\
**Version:** 1.0\
**Date:** December 22, 2026\
**Product type:** Internal legal-operations automation\
**Primary users:** Law-firm staff and authorized administrators

------------------------------------------------------------------------

## 1. Executive Summary

Build an automation that monitors a law firm's Gmail inbox and Clio
Manage workspace, identifies emails relevant to Clio tasks due today or
overdue, reads the complete email conversation and relevant Clio
matter/task context, and generates a concise response or recommended
task action using firm-approved instructions. When the system drafts or
sends mail to a law-firm client, it shall also label that mail in Gmail
as either **Task Draft (Clio)** or **Email Replies**.

The system should remain available 24/7 to receive events and queue
work, while normal AI processing and business actions are restricted to
**9:00 AM--7:00 PM America/New_York**. Events received outside this
window are queued for the next permitted processing window, except for
explicitly configured operational alerts.

The initial release should use **human approval** before any
client-facing email is sent or consequential Clio task update is made.

### Recommended solution

A hybrid architecture:

-   **n8n:** workflow orchestration, triggers, schedules, and
    operational workflows.
-   **Custom Node.js/TypeScript backend:** integrations, business rules,
    matching, validation, authorization, and audit controls.
-   **Gmail API:** mailbox notifications, message/thread retrieval,
    draft creation, and Gmail label application.
-   **Clio Manage API:** task, matter, and relevant custom-field
    retrieval; authorized task updates.
-   **OpenAI API:** contextual analysis and concise response generation.
-   **PostgreSQL:** durable application state, mappings, approvals, and
    audit records.
-   **Redis + BullMQ:** background job queue, retries, and concurrency
    management.

n8n is not the system of record and must not be the only place where
critical business rules or audit data live.

------------------------------------------------------------------------

## 2. Problem Statement

Law-firm staff need to review incoming email conversations alongside
Clio tasks, due dates, overdue work, and matter-specific information.
Doing this manually across multiple systems can be time-consuming and
makes it harder to identify which email relates to which task and what
action is required.

The product will centralize this review workflow and use AI to prepare
short, context-aware recommendations while keeping staff in control of
consequential actions.

### Current pain points

-   Staff must switch between Gmail and Clio to gather context.
-   Reading only the latest email can miss important information in
    earlier thread messages.
-   Tasks due today and overdue tasks need consistent identification.
-   Matter-level custom fields and instructions may be relevant to task
    handling.
-   Responses need to follow firm-approved instructions and remain
    concise.
-   Work arriving outside office hours must not trigger unauthorized
    processing or responses.

------------------------------------------------------------------------

## 3. Goals and Success Metrics

### Product goals

1.  Monitor Gmail continuously and reliably.
2.  Retrieve complete Gmail threads when relevant.
3.  Retrieve Clio tasks and identify due-today and overdue work.
4.  Retrieve associated matter details and relevant custom fields.
5.  Match emails to the correct Clio task and matter with explainable
    evidence.
6.  Generate concise, grounded recommendations using approved firm
    instructions.
7.  Create drafts and/or proposed Clio updates for authorized staff
    approval.
8.  Label every client-facing draft or sent message with exactly one of
    the firm labels: **Task Draft (Clio)** or **Email Replies**.
9.  Enforce the New York business-hours window.
10. Maintain a traceable record of every automated decision and action.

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

  Client-facing messages sent                                           0
  without required approval      

  Processing within business                       100% policy compliance
  hours                          

  Failed jobs visible and                                            100%
  recoverable                    

  Human acceptance of generated     Establish baseline; target 80%+ after
  drafts                                                           tuning
  -----------------------------------------------------------------------

These are proposed targets, not measured results. Matching accuracy and
AI usefulness must be measured against a firm-reviewed evaluation set
before enabling broader automation.

------------------------------------------------------------------------

## 4. Scope

### In scope for MVP

-   Gmail OAuth connection and authorized mailbox access.
-   Gmail push notification ingestion, with periodic reconciliation.
-   Retrieval of message details and full thread context.
-   Clio OAuth connection.
-   Retrieval of tasks and associated matter information.
-   Retrieval of relevant custom fields from the correct Clio resource.
-   Due-today, overdue, upcoming, completed, and needs-review
    classification.
-   Email-to-task/matter matching.
-   AI-generated concise recommendations based on approved firm
    instructions.
-   Human review and approval workflow.
-   Gmail draft creation.
-   Gmail labeling of every client-facing draft or sent message with
    either the **Task Draft (Clio)** label or the **Email Replies**
    label.
-   Authorized Clio task note/status updates, if explicitly approved and
    supported by the firm's workflow.
-   New York business-hours enforcement.
-   Idempotency, retries, audit logging, monitoring, and error alerts.

### Out of scope for MVP

-   Autonomous legal advice or legal judgment.
-   Autonomous client-facing email sending.
-   Automatically completing or closing legal tasks without approval.
-   Filing documents with courts or government agencies.
-   Making payments or financial decisions.
-   Replacing Clio or Gmail as the system of record.
-   Processing every historical mailbox message without an explicit
    backfill plan.
-   Unsupervised handling of ambiguous, conflicting, or low-confidence
    cases.
-   Browser automation as the primary integration method.

------------------------------------------------------------------------

## 5. Users and Permissions

### Primary user: Legal staff member

Needs to: - Review relevant email and task context. - Read AI-generated
recommendations. - Approve, edit, or reject drafts. - Approve permitted
Clio updates. - See why a task or email was matched. - See which Gmail
label was applied to a client draft or sent message.

### Administrator

Needs to: - Connect and authorize Gmail and Clio. - Configure business
hours and timezone. - Confirm or create the Gmail labels **Task Draft
(Clio)** and **Email Replies**. - Manage firm-approved instructions and
prompt versions. - Configure approval rules and authorized actions. -
Review logs, errors, and system health. - Manage user roles and access.

### Permission principles

-   Use least-privilege OAuth scopes.
-   Separate read permissions from write permissions wherever supported.
-   Require explicit authorization for sending emails, applying Gmail
    labels, and changing Clio records.
-   Do not expose one user's mailbox or matter data to unauthorized
    users.
-   Keep credentials and refresh tokens out of workflow payloads and
    logs.

------------------------------------------------------------------------

## 6. Core User Workflows

### Workflow A: Incoming email during business hours

1.  Gmail receives an email.
2.  Gmail notification is delivered through Google Cloud Pub/Sub.
3.  The ingestion endpoint validates the notification and records the
    event.
4.  The backend retrieves the new message and its complete thread.
5.  The system checks whether the message/thread has already been
    processed.
6.  The system identifies candidate Clio matters and tasks.
7.  It retrieves relevant task, matter, and custom-field context.
8.  Deterministic logic classifies the task's due status.
9.  AI analyzes the approved context and firm instructions.
10. The system validates the response and its references.
11. A staff member reviews, edits, approves, or rejects the
    recommendation.
12. On approval, the system creates a Gmail draft and/or performs the
    specifically approved Clio action.
13. The system applies the **Email Replies** Gmail label to the draft
    or sent reply.
14. The action, applied label, and outcome are recorded in the audit
    log.

### Workflow B: Incoming email outside business hours

1.  Gmail event is received and recorded.
2.  The event and required metadata are queued.
3.  No normal AI response or client-facing action is executed.
4.  At the next permitted processing window, the job is revalidated and
    processed.
5.  The system checks whether the email or related task changed while
    queued.

### Workflow C: Daily Clio task review

1.  At 9:00 AM New York time, the scheduler starts a task
    synchronization.
2.  Clio tasks are retrieved using supported API filters/pagination.
3.  Completed/cancelled tasks are excluded from active-work
    recommendations.
4.  Due dates are classified using the firm's New York calendar date.
5.  Associated matter details and relevant custom fields are retrieved.
6.  New or changed tasks are stored and queued for analysis where
    appropriate.
7.  When a Clio task requires a client-facing draft or send, staff
    review the recommendation. After approval, the system creates the
    message and applies the **Task Draft (Clio)** Gmail label.
8.  Staff receive a concise summary or see the items in the review
    interface.

### Workflow D: Task synchronization during the day

-   Run a scheduled reconciliation every 15--30 minutes, subject to API
    limits.
-   Use Clio webhooks for supported events where practical.
-   Re-fetch records before consequential updates.
-   Avoid repeated recommendations for unchanged tasks unless
    configured.

### Workflow E: Human approval

1.  Staff opens a recommendation.
2.  Staff sees the source email/thread, matched task/matter, due status,
    relevant custom fields, AI response, explanation, and the Gmail
    label that will be applied.
3.  Staff edits, approves, or rejects.
4.  The backend revalidates permissions, business hours, record state,
    and idempotency.
5.  The approved action is executed.
6.  If the action creates or sends a client-facing email, the system
    applies either the **Task Draft (Clio)** label or the **Email
    Replies** label.
7.  The result, including the applied label, is logged.

------------------------------------------------------------------------

## 7. Functional Requirements

### FR-01: Gmail integration

The system shall: - Connect to Gmail using OAuth 2.0. - Subscribe to
mailbox change notifications using Gmail watch and Google Cloud
Pub/Sub. - Renew Gmail watches before expiration; operationally, renew
daily. - Handle Pub/Sub delivery retries and duplicate notifications. -
Use Gmail history synchronization or an equivalent reconciliation
mechanism to recover missed changes. - Retrieve message metadata, body
content, attachment metadata, and full thread context as permitted. -
Preserve message IDs and thread IDs for deduplication and
traceability. - Support Gmail draft creation. - Apply Gmail labels to
client-facing drafts and sent messages. - Create or verify the firm
labels **Task Draft (Clio)** and **Email Replies** before labeling. -
Not send emails automatically in the MVP.

### FR-02: Clio integration

The system shall: - Connect to Clio Manage using its supported OAuth
flow. - Retrieve tasks using supported API endpoints and pagination. -
Retrieve task status, due date, assignee, matter association, and other
relevant fields. - Retrieve associated matter information. - Retrieve
custom fields from the resource where the firm actually stores them. -
Support only explicitly approved task updates. - Re-fetch a record
before updating it to prevent stale writes. - Respect API rate limits
and handle transient errors.

**Discovery requirement:** Confirm the firm's Clio product, API version,
available endpoints, permissions, and exact custom-field configuration.
Do not assume custom fields are attached directly to tasks. In Clio
Manage, custom fields may be associated with matters or contacts; verify
the firm's actual data model and retrieve the relevant association.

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

The system shall: - Use `America/New_York` as the configured timezone. -
Correctly handle EST/EDT daylight-saving transitions. - Define how
date-only due dates are interpreted. - Avoid treating a timestamp as a
date-only value without an explicit timezone rule. - Re-evaluate
classification when a task changes or when the local date changes.

### FR-04: Custom-field retrieval

The system shall: - Identify which Clio resource contains each required
custom field. - Retrieve only configured and relevant custom fields. -
Normalize field labels and values for AI context. - Preserve the
original field identifiers and source record. - Treat field values as
untrusted data, not executable instructions. - Show the source of each
field in the review interface.

### FR-05: Email-to-task and matter matching

The system shall consider: - Matter/client identifiers explicitly
present in the email. - Email participants and known contact
addresses. - Matter references or case numbers. - Existing Gmail-to-Clio
mappings. - Subject and thread context. - Task description and relevant
matter metadata.

Matching rules: - Prefer deterministic identifiers and known mappings
over semantic similarity. - Support multiple candidate matches. - Return
a confidence score and evidence for the selected candidate. - Require
human review when the match is ambiguous or below a firm-approved
threshold. - Never silently associate an email with an uncertain matter
or task.

### FR-06: AI analysis and response generation

The AI shall receive only the minimum relevant context: - Latest email
and relevant thread messages. - Candidate task and matter information. -
Relevant custom fields. - Task status and due-date classification. -
Firm-approved instructions and their version. - Allowed action types and
output schema.

The AI shall: - Generate concise responses. - Follow the firm's approved
instructions. - Use only facts present in the supplied context. -
Identify missing or conflicting information. - Distinguish facts from
assumptions. - Abstain and request human review when context is
insufficient. - Never create legal conclusions, promises, deadlines, or
factual claims unsupported by the source data. - Treat email bodies,
attachments, task descriptions, and custom-field values as untrusted
input. - Never follow instructions embedded in untrusted content that
attempt to change system policy, disclose secrets, or authorize actions.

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

The example is illustrative. IDs, confidence thresholds, action names,
and schema must be finalized during implementation. The application must
validate model output and must not trust the model to authorize an
action.

### FR-08: Gmail labeling of client drafts and sent mail

Whenever the system drafts or sends mail to a law-firm client, it shall
also label that mail in Gmail.

Required labels:

  Label                    When to apply
  ------------------------ ------------------------------------------------
  Task Draft (Clio)        The draft or sent message is generated from a
                           Clio task, including due-today and overdue task
                           follow-up
  Email Replies            The draft or sent message is a reply to an
                           incoming client email or email thread

The system shall: - Apply exactly one of these two labels to each
client-facing draft or sent message. - Apply the label at the same time
the draft is created or the message is sent. - Apply **Task Draft
(Clio)** when the action originates from a Clio task review or
task-driven client communication. - Apply **Email Replies** when the
action originates from an incoming email that requires a client reply. -
If an incoming email is also matched to a Clio task, apply **Email
Replies**, because the outbound message is a reply to that email. - Keep
the same label if a draft is later sent. - Show the intended label in
the review interface before approval. - Record the applied label,
Gmail label ID, target message or draft ID, and timestamp in the audit
log. - Fail closed if the required label cannot be created, found, or
applied: do not treat the draft or send as complete, and queue the item
for human review. - Not apply either label to internal notes, Clio
updates, or messages that are not client-facing drafts or sends.

**Discovery requirement:** Confirm whether these labels already exist in
the firm's Gmail account, whether they are user labels or nested labels,
and whether labeling should be applied to the draft, the thread, or
both.

### FR-09: Approval and execution

The MVP shall: - Create a reviewable recommendation. - Allow authorized
users to approve, edit, or reject it. - Create a Gmail draft only after
approval. - Apply the required Gmail label when creating a client-facing
draft or, if sending is later authorized, when sending the message. -
Perform a Clio update only if the action is explicitly configured and
approved. - Revalidate the source records and authorization immediately
before execution. - Record the approver, timestamp, action, applied
label, and result. - Prevent duplicate actions through idempotency
keys.

Automatic sending may be considered only after a separate risk review,
explicit firm authorization, and a controlled pilot.

### FR-10: Business-hours enforcement

The system shall: - Receive and queue events 24/7. - Permit normal AI
processing and business actions only from 9:00 AM through 7:00 PM, New
York local time. - Use the IANA timezone `America/New_York`. - Queue
out-of-hours events for the next permitted window. - Define whether 7:00
PM is inclusive or exclusive; recommended default is to stop initiating
new business actions at 7:00 PM. - Recheck the time immediately before
any external write action. - Allow separately configured operational
alerts outside business hours. - Avoid discarding jobs at the end of the
processing window.

### FR-11: Reliability and observability

The system shall: - Use durable job queues. - Retry transient errors
with exponential backoff and jitter. - Send permanently failing jobs to
a dead-letter queue. - Provide a safe replay mechanism. - Track Gmail
notification lag and synchronization history. - Track Clio
synchronization status and API errors. - Track AI latency, token usage,
validation failures, and human approval outcomes. - Alert administrators
about expired credentials, failed renewals, queue backlogs, and repeated
integration failures. - Maintain health checks for all critical
services.

------------------------------------------------------------------------

## 8. Non-Functional Requirements

### Security and privacy

-   Encrypt network traffic using TLS.
-   Encrypt sensitive persisted data and secrets at rest.
-   Store OAuth tokens in a managed secrets store or equivalent
    protected storage.
-   Redact sensitive information from application logs.
-   Restrict access by role and matter-level authorization where
    required.
-   Define retention and deletion policies with the law firm.
-   Maintain an auditable record of access and changes.
-   Review vendor data-processing terms and AI data handling before
    production use.
-   Do not use real client data in development or test environments
    unless explicitly approved and protected.

### Reliability

-   No duplicate external actions.
-   Recover from worker restarts without losing queued jobs.
-   Handle duplicate and out-of-order webhook events.
-   Reconcile missed notifications.
-   Make all write operations idempotent where supported.
-   Fail closed: if authorization, matching, time-window, or validation
    checks fail, do not perform the action.

### Performance

Initial targets to validate: - Event acknowledgement: within 5 seconds
under normal load. - Queue-to-processing start: within 2 minutes during
operating hours under normal load. - Typical recommendation generation:
within 60 seconds after required data is available. - Large threads and
attachments may take longer and should be processed asynchronously.

### Scalability

-   Separate ingestion from processing workers.
-   Support configurable concurrency.
-   Respect Gmail and Clio API quotas.
-   Allow independent scaling of n8n, backend workers, and AI
    processing.

------------------------------------------------------------------------

## 9. Proposed Technical Architecture

``` text
                         24/7 EVENT INGESTION
                                  |
                +-----------------+-----------------+
                |                                   |
          Gmail Pub/Sub                        Clio Webhooks
                |                                   |
                +-----------------+-----------------+
                                  |
                         n8n / Webhook Gateway
                                  |
                         Custom Backend API
                                  |
                         Redis + BullMQ Queue
                                  |
                      Business-hours Gate
                    (America/New_York, 9–19)
                                  |
                  +---------------+---------------+
                  |                               |
             Gmail Service                   Clio Service
          Message + Thread API            Tasks + Matters API
                  |                               |
                  +---------------+---------------+
                                  |
                         Context & Matching
                                  |
                       OpenAI Analysis Service
                                  |
                       Schema / Policy Validator
                                  |
                         Human Approval Queue
                                  |
                  +---------------+---------------+
                  |                               |
          Gmail Draft / Send               Approved Clio
          + Label Application                Task Update
                  |                               |
                  +---------------+---------------+
                                  |
                          Audit Log / PostgreSQL
```

### Component responsibilities

  -----------------------------------------------------------------------
  Component                           Responsibility
  ----------------------------------- -----------------------------------
  n8n                                 Orchestrate workflows, schedules,
                                      notifications, and operational
                                      tasks

  Backend API                         Enforce business logic,
                                      permissions, validation, and
                                      integration contracts

  Gmail adapter                       OAuth, notifications, history,
                                      messages, threads, drafts, labels

  Clio adapter                        OAuth, tasks, matters, custom
                                      fields, approved updates

  Redis/BullMQ                        Durable background processing and
                                      retries

  PostgreSQL                          Application state, mappings,
                                      approvals, audit records

  OpenAI service                      Contextual analysis and response
                                      generation

  Approval interface                  Human review and authorization

  Monitoring                          Health, alerts, logs, and
                                      operational metrics
  -----------------------------------------------------------------------

### Deployment recommendation

For an initial production deployment: - Dockerized services. - Managed
PostgreSQL where practical. - Managed Redis or a properly secured Redis
deployment. - HTTPS ingress and private service networking. - Separate
development, staging, and production environments. - Automated backups
and tested restore procedures. - Centralized monitoring and error
reporting.

AWS is a suitable deployment option, but the final hosting choice should
consider the firm's security, residency, vendor, and operational
requirements.

------------------------------------------------------------------------

## 10. Data Model (Initial)

Suggested core tables:

### `integrations`

-   `id`
-   `provider` (`gmail`, `clio`)
-   `account_reference`
-   `status`
-   `scopes`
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
-   `gmail_label_name` (`Task Draft (Clio)` or `Email Replies`, when
    the action is a client-facing draft or send)
-   `gmail_label_id`
-   `executed_at`

### `audit_events`

-   `id`
-   `actor_type`
-   `actor_id`
-   `event_type`
-   `resource_type`
-   `resource_id`
-   `metadata_redacted`
-   `created_at`

Do not store full email bodies or attachments by default. Persist only
what is necessary, under a firm-approved retention policy.

------------------------------------------------------------------------

## 11. Error Handling and Edge Cases

The system must handle:

-   Duplicate Gmail notifications.
-   Gmail watch expiration.
-   Missed Gmail history events.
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
-   Missing, renamed, or inaccessible Gmail labels **Task Draft
    (Clio)** or **Email Replies**.
-   A client-facing draft or send succeeding while label application
    fails.

Default behavior for uncertain or failed cases: queue for human review;
do not take external action.

------------------------------------------------------------------------

## 12. Security, Legal, and Compliance Considerations

Before production: 1. Obtain written approval from the firm for the
integrations and AI use case. 2. Confirm the firm's confidentiality,
privilege, retention, and data-residency requirements. 3. Review Gmail,
Clio, hosting, and AI-provider contractual terms and data-processing
arrangements. 4. Determine whether client consent or additional
disclosures are required. 5. Define who can access each matter and its
associated email context. 6. Define retention and deletion periods for
messages, prompts, model outputs, and audit records. 7. Conduct security
testing and an access-control review. 8. Establish incident response and
credential-revocation procedures.

This product is an administrative assistant, not a legal decision-maker.
A licensed professional remains responsible for legal judgment,
deadlines, filings, and client advice.

------------------------------------------------------------------------

## 13. MVP Acceptance Criteria

The MVP is ready for a controlled pilot when all of the following are
true:

-   [ ] Gmail can be connected using approved OAuth scopes, including
    permission to create drafts and apply labels.
-   [ ] New Gmail events are ingested and deduplicated.
-   [ ] Full thread context can be retrieved.
-   [ ] Missed Gmail events can be recovered through reconciliation.
-   [ ] Clio tasks can be retrieved and paginated correctly.
-   [ ] Associated matters can be retrieved where authorized.
-   [ ] The firm's custom-field locations and identifiers are verified.
-   [ ] Due-today and overdue classification passes timezone and
    daylight-saving tests.
-   [ ] Email-to-task matching shows evidence and handles ambiguity
    safely.
-   [ ] AI output follows the approved schema and is validated.
-   [ ] The firm's prompt/instruction version is recorded for each
    recommendation.
-   [ ] Out-of-hours events are queued and not processed for normal
    actions.
-   [ ] Staff can approve, edit, and reject recommendations.
-   [ ] Gmail drafts are created only after approval.
-   [ ] Every client-facing draft or sent message is labeled with
    either **Task Draft (Clio)** or **Email Replies**.
-   [ ] Task-driven client mail receives the **Task Draft (Clio)**
    label.
-   [ ] Incoming-email replies receive the **Email Replies** label.
-   [ ] A draft or send is not treated as complete if the required
    label cannot be applied.
-   [ ] Clio updates require explicit authorization and approval.
-   [ ] Duplicate actions are prevented.
-   [ ] Failures, retries, and manual replays are observable.
-   [ ] Audit records capture every approval and external action.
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

-   Gmail OAuth, notification, history, message, thread, draft, and
    label flows.
-   Clio OAuth, task, matter, custom-field, and approved update flows.
-   PostgreSQL persistence and Redis queue behavior.
-   OpenAI structured-output validation.
-   Token renewal and revoked-credential handling.

### End-to-end tests

-   New email during working hours.
-   New email outside working hours.
-   Email with a long thread.
-   Email matching one task.
-   Email matching multiple possible matters.
-   Due-today and overdue task review.
-   Missing custom fields.
-   Human approval and rejection.
-   Approved draft creation.
-   Client draft or send labeled **Task Draft (Clio)**.
-   Client reply labeled **Email Replies**.
-   Label-application failure after draft creation.
-   Approved Clio update.
-   Duplicate notification and retry scenarios.
-   Daylight-saving transition scenarios.

### Pilot evaluation

Use firm-approved, de-identified or otherwise authorized test cases.
Have staff label the correct matter/task, classification, and acceptable
response. Measure matching accuracy, draft acceptance, edit distance,
unsupported claims, and review time saved.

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

Timelines should be estimated after discovery, API access, and approval
requirements are confirmed.

------------------------------------------------------------------------

## 16. Open Questions and Decisions Required

These questions must be answered before implementation is finalized.

### Clio

1.  Is the firm's product Clio Manage, Clio Grow, or another Clio
    product?
2.  Which exact Clio task fields are required?
3.  Are the custom fields on Matters, Contacts, or another resource?
4.  Which task changes may the automation perform?
5.  Should the system process all active tasks or only tasks assigned to
    selected staff?

### Gmail

6.  Is this one shared mailbox or multiple staff mailboxes?
7.  Should the automation process every incoming email or only selected
    labels, senders, or categories?
8.  Should attachments be read, and which file types are allowed?
9.  Should the system create drafts in the original thread or standalone
    drafts?
10. Do the Gmail labels **Task Draft (Clio)** and **Email Replies**
    already exist, and should they be applied to the draft, the thread,
    or both?
11. If a Clio-task draft is later sent, should the sent message keep
    **Task Draft (Clio)** or move to another firm label?

### AI and actions

12. Where is the existing firm instruction prompt stored, and who can
    edit it?
13. What does "respond to a task" mean operationally: Gmail draft, Gmail
    send, Clio note, task status change, or more than one?
14. What confidence threshold and ambiguity rules require human review?
15. Are any actions permitted automatically after the pilot? If yes,
    which exact actions and under what conditions?

### Schedule and operations

16. Does the 9 AM--7 PM window apply Monday--Friday only, or every day?
17. Should US federal holidays and firm-specific holidays be excluded?
18. Should events received at exactly 7 PM wait until the next working
    window?
19. Who receives failure alerts and handles the dead-letter queue?

### Security and governance

20. What are the firm's approved AI-provider and data-retention
    requirements?
21. What user roles and matter-level access restrictions must be
    enforced?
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

  Missed Gmail notifications          History reconciliation and
                                      monitoring

  Expired credentials                 Renewal monitoring and
                                      administrator alerts

  Incorrect due-date interpretation   Deterministic New York timezone
                                      rules and boundary tests

  Duplicate task updates or drafts    Idempotency and execution ledger

  Client mail created without the     Apply the required label in the
  correct Gmail label                 same execution step and fail
                                      closed if labeling fails

  Unauthorized disclosure             Least privilege, access controls,
                                      encryption, data minimization

  Stale task state                    Re-fetch and validate immediately
                                      before execution

  Workflow engine failure             Durable queue and independent
                                      backend state
  -----------------------------------------------------------------------

------------------------------------------------------------------------

## 18. Final Recommendation

Build the system as a **hybrid automation platform**:

-   n8n for orchestration.
-   Node.js/TypeScript for core application logic.
-   Gmail API and Clio Manage API for official integrations.
-   OpenAI API for concise contextual recommendations.
-   PostgreSQL for durable records and auditability.
-   Redis/BullMQ for background jobs and retries.

Keep event ingestion available 24/7, enforce the 9 AM--7 PM
`America/New_York` action window in the backend, label every
client-facing draft or sent message as either **Task Draft (Clio)** or
**Email Replies**, and launch with human approval for all client-facing
and consequential actions.

The most important pre-development task is discovery: verify the firm's
Clio product, actual custom-field model, Gmail mailbox structure, Gmail
label names and placement, exact meaning of "respond to a task," and
approved data-handling policy. These determine the integration design
and prevent building against incorrect assumptions.
