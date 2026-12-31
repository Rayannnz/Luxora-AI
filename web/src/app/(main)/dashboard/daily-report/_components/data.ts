import { z } from "zod";

import { ApiError, apiGet } from "@/lib/api";

import { type Mailbox, mailboxQuery } from "../../_components/mailbox";
import { gmailLabelSchema, timestampSchema } from "../../_components/shared-schemas";

const exceptionKindSchema = z.enum([
  "no_thread",
  "person_unclear",
  "missing_clio_data",
  "excluded_matter",
  "integration_error",
  "custom_reminder",
]);

export type ExceptionKind = z.infer<typeof exceptionKindSchema>;

const countsSchema = z.object({
  tasksRetrieved: z.number(),
  followUpsKept: z.number(),
  followUpsSkipped: z.number(),
  followUpsNotProcessed: z.number(),
});

/**
 * Every line names its mailbox in `mailboxId`. It is "" for a line that belongs to no mailbox: the firm
 * had no default mailbox, or the report is older than the field.
 */
export const dailyReportSchema = z.object({
  /** The firm's calendar date, as a date-only value. */
  date: z.iso.date(),
  /** When the first check of the day began, and when the report was last brought up to date. */
  startedAt: timestampSchema,
  checkedAt: timestampSchema,
  /** How many follow-ups are being looked at right now. Their lines can still change. */
  checking: z.number(),
  /** For one mailbox, when one was asked for. `tasksRetrieved` is always the whole firm's. */
  counts: countsSchema,
  /** Failed tools or integrations. They are reported as errors, never as "no reminders needed". */
  errors: z.array(z.object({ source: z.enum(["Gmail", "Clio", "AI"]), message: z.string(), mailboxId: z.string() })),
  responses: z.array(
    z.object({
      id: z.string(),
      matter: z.string(),
      person: z.string(),
      summary: z.string(),
      needsStaffAction: z.boolean(),
      mailboxId: z.string(),
    }),
  ),
  staffEngaged: z.array(
    z.object({ id: z.string(), matter: z.string(), person: z.string(), evidence: z.string(), mailboxId: z.string() }),
  ),
  reminders: z.array(
    z.object({
      id: z.string(),
      person: z.string(),
      matter: z.string(),
      reason: z.string(),
      /** 1 for the first reminder day, and so on. */
      reminderDay: z.number(),
      /** The firm's number of reminder days: after that many with no reply the system proposes a call task instead. */
      of: z.number(),
      label: gmailLabelSchema,
      /** True when the system sent the reminder itself. False means a draft that was left in Gmail for a person. */
      sent: z.boolean(),
      mailboxId: z.string(),
    }),
  ),
  callTasks: z.array(
    z.object({
      id: z.string(),
      title: z.string(),
      matter: z.string(),
      state: z.enum(["proposed", "created", "already_open"]),
      detail: z.string(),
      reviewId: z.string().optional(),
      mailboxId: z.string(),
    }),
  ),
  exceptions: z.array(
    z.object({
      id: z.string(),
      kind: exceptionKindSchema,
      matter: z.string(),
      task: z.string(),
      detail: z.string(),
      reviewId: z.string().optional(),
      mailboxId: z.string(),
    }),
  ),
  /** Each mailbox's share of `counts` and `checking`. Its `tasksRetrieved` is always 0. */
  mailboxes: z.array(z.object({ mailboxId: z.string(), checking: z.number(), counts: countsSchema })),
});

/** What the follow-up monitor has found on one day so far (PRD section 6A and FR-12). */
export type DailyReport = z.infer<typeof dailyReportSchema>;

/**
 * The latest day's report, or null when the monitor has not finished a first check yet. With a mailbox, only
 * that mailbox's share of it.
 */
export async function getDailyReport(mailbox: Mailbox | null = null): Promise<DailyReport | null> {
  try {
    return await apiGet(`/v1/daily-report${mailboxQuery(mailbox)}`, dailyReportSchema);
  } catch (error) {
    if (error instanceof ApiError && error.code === "no_report") return null;
    throw error;
  }
}
