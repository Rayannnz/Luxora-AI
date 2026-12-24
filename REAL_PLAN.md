# REAL_PLAN — Gmail + Clio Task Assistant

**Date:** 2026-12-22 · **Source:** PRD v1.1 · **Status:** proposed

An assistant that watches a law firm's Gmail and Clio and drafts follow-up reminders and email replies for staff to send. We will be using it ourselves and giving it to other law firms.

## Needs your confirmation

- **Go, not Rust.** Google maintains the Go library for Gmail, and Go is faster to build in.
- **Self-hosted and hosted both ship at launch**, from one build.
- **Gmail is checked every 60 seconds** instead of using push, so it works behind a firm's firewall.
- **No billing in version 1.** Nothing for payments is built into the app yet.
- **AI cost.** Does the firm always pay for AI processing, or do we ever?

## Stack

- **Backend:** Go, one binary that runs as API, worker, or both.
- **Database:** PostgreSQL only. The job queue (River) lives inside Postgres, so there is no Redis.
- **Frontend:** Next.js, with Google sign-in.
- **AI:** each firm's admin picks local Qwen (Ollama), AWS Bedrock or OpenAI. No automatic fallback to cloud.
- **Many firms:** each firm's data is isolated inside Postgres. One build runs self-hosted or hosted.
- **Scaling:** the API holds no state; add workers to handle more firms.
- **Adding features:** each feature is its own package and pages on a shared core.

## Features (from PRD v1.1)

- **Follow-up reminders:** for each Clio follow-up task due today or overdue, drafts a reminder in the same email thread if the other party has not replied and staff have not contacted them today.
- **Escalation:** after three reminder days with no reply, creates a high-priority call task in Clio.
- **Email replies:** reads the full thread, matches it to the Clio matter and task, drafts a reply.
- **Staff stay in control:** every email is a Gmail draft for staff to send. Clio changes need approval.
- **Gmail labels:** every draft is labeled "Task Draft (Clio)" or "Email Replies".
- **Business hours:** receives events around the clock, acts only from 9 AM to 7 PM New York time.
- **Daily report:** reminders drafted, replies received, call tasks, exceptions and errors.
- **Audit log:** every decision and action is recorded, and no action is done twice.
- **Admin settings:** connections, business hours, firm instructions and email format, user roles.

## Risks

- **Google verification of Gmail access can delay the hosted launch.** It should be started first.
- **A local model may write worse drafts than OpenAI.** Output is checked; unsure cases go to staff.
- **One firm seeing another firm's data.** Blocked in the database and tested.
