import { z } from "zod";

import { ApiError, apiGet } from "@/lib/api";

import { type Mailbox, mailboxQuery } from "../../_components/mailbox";
import { dueStatusSchema, gmailLabelSchema, timestampSchema } from "../../_components/shared-schemas";
import { threadMessageSchema } from "../../_components/thread-message";

/**
 * Why an item is in the queue, which also decides what a person can do with it:
 * - clio_change: a proposed Clio change to approve or reject
 * - draft_check: an email draft that failed a check, to approve (after editing) or reject
 * - unclear_match: an email that could belong to more than one matter, to match by hand
 * - manual: nothing the system may do; staff handle it themselves and mark it reviewed
 */
const reviewKindSchema = z.enum(["clio_change", "draft_check", "unclear_match", "manual"]);

export type ReviewKind = z.infer<typeof reviewKindSchema>;

const namedValueSchema = z.object({ name: z.string(), value: z.string() });

export const reviewItemSchema = z.object({
  id: z.string(),
  kind: reviewKindSchema,
  title: z.string(),
  matter: z.string().nullable(),
  person: z.string().nullable(),
  /** Why this needs a person. */
  reason: z.string(),
  task: z.string().nullable(),
  dueStatus: dueStatusSchema.nullable(),
  /** The Gmail label the outgoing mail gets. Null when the item is not an email. */
  label: gmailLabelSchema.nullable(),
  createdAt: timestampSchema,
  confidence: z.number().nullable(),
  instructionVersion: z.string().nullable(),
  model: z.string().nullable(),
  thread: z.array(threadMessageSchema),
  /** Each field says which Clio record it came from (PRD FR-04). */
  customFields: z.array(namedValueSchema.extend({ source: z.string() })),
  evidence: z.array(z.object({ source: z.enum(["Gmail", "Clio"]), reference: z.string(), description: z.string() })),
  candidates: z.array(
    z.object({
      id: z.string(),
      matter: z.string(),
      task: z.string(),
      confidence: z.number(),
      evidence: z.string(),
    }),
  ),
  draft: z.string().nullable(),
  proposedChange: z.object({ summary: z.string(), fields: z.array(namedValueSchema), note: z.string() }).nullable(),
  /** True when approving the item sends its draft as an email, because the firm switched the sending of answers on. */
  approvalSends: z.boolean(),
  /** The mailbox the item belongs to: where its email arrived, or where its matter is followed up from. */
  mailboxId: z.string().nullable(),
});

export type ReviewItem = z.infer<typeof reviewItemSchema>;

export const reviewItemsSchema = z.array(reviewItemSchema);

/** The items that wait for a person. With a mailbox, only that mailbox's. */
export async function getReviewItems(mailbox: Mailbox | null = null): Promise<ReviewItem[]> {
  return apiGet(`/v1/review-items${mailboxQuery(mailbox)}`, reviewItemsSchema);
}

/** One item, or undefined when the API does not know the id. */
export async function getReviewItem(id: string): Promise<ReviewItem | undefined> {
  try {
    return await apiGet(`/v1/review-items/${encodeURIComponent(id)}`, reviewItemSchema);
  } catch (error) {
    if (error instanceof ApiError && error.status === 404) return undefined;
    throw error;
  }
}
