import { z } from "zod";

import { ApiError, apiGet } from "@/lib/api";

import { type Mailbox, mailboxQuery } from "../../_components/mailbox";
import { sentBySchema } from "../../_components/sent-by";
import { timestampSchema } from "../../_components/shared-schemas";
import { threadMessageSchema } from "../../_components/thread-message";
import { CONFIDENCES, CONTEXT_STATES, NEW_THREAD_STATES, STATUSES } from "./words";

/** One matter with more than one email conversation (PRD FR-17). Who is in them and when: no email text. */
export const conversationSchema = z.object({
  /** Our id of the matter. */
  matterId: z.string(),
  matter: z.string(),
  matterNumber: z.string(),
  /** The matter's clients as Clio names them. Empty when it names none. */
  client: z.string(),
  /** Conversations the person may see. The same conversation in two mailboxes counts once. */
  threads: z.number(),
  /** Conversations in other mailboxes: only their number is told. */
  hidden: z.number(),
  subjects: z.array(z.string()),
  /** Addresses outside the firm. */
  participants: z.array(z.string()),
  /** Who of the firm wrote, as far as that is proven. */
  senders: z.array(sentBySchema),
  /** Null until the conversations were read once. */
  lastMessageAt: timestampSchema.nullable(),
  /** How much the conversations look like one that was split. The backend decides; `reason` says why. */
  confidence: z.enum(CONFIDENCES),
  reason: z.string(),
  status: z.enum(STATUSES),
});

export type Conversation = z.infer<typeof conversationSchema>;

export const conversationsSchema = z.array(conversationSchema);

const participantSchema = z.object({
  email: z.string(),
  /** From Clio's contacts of the matter or from the firm's users. Never from the email itself. */
  name: z.string(),
  /** Empty when the address is no contact of this matter. */
  role: z.string(),
  firm: z.boolean(),
});

const matterThreadSchema = z.object({
  /** Our id of the conversation. */
  id: z.string(),
  mailboxId: z.string(),
  mailbox: z.string(),
  /** Other mailboxes of the firm in which the same conversation lies. */
  alsoIn: z.array(z.string()),
  subject: z.string(),
  /** Why the conversation is this matter's. */
  how: z.string(),
  linkConfidence: z.number(),
  participants: z.array(participantSchema),
  senders: z.array(sentBySchema),
  messages: z.number(),
  firstMessageAt: timestampSchema.nullable(),
  lastMessageAt: timestampSchema.nullable(),
  /** The emails, read from Gmail for this page. */
  thread: z.array(threadMessageSchema),
  /** Why the emails are not shown. Empty when they are. */
  unavailable: z.string(),
});

export type MatterThread = z.infer<typeof matterThreadSchema>;

/**
 * What the firm's AI wrote about the conversations a person picked, for the firm's own staff. `text` and
 * `openPoints` are the model's words: untrusted, shown as plain text, and part of no email.
 */
export const contextSchema = z.object({
  state: z.enum(CONTEXT_STATES),
  text: z.string(),
  openPoints: z.array(z.string()),
  model: z.string(),
  /** A sentence of ours: why it failed, or what was left out. */
  note: z.string(),
  /** Our ids of the conversations it is about. */
  conversations: z.array(z.string()),
});

export type MatterContext = z.infer<typeof contextSchema>;

/** The one new conversation a person asked for. The system drafts it in Gmail; a person sends it there. */
export const newThreadSchema = z.object({
  state: z.enum(NEW_THREAD_STATES),
  mailbox: z.string(),
  subject: z.string(),
  to: z.array(z.string()),
  cc: z.array(z.string()),
  conversations: z.array(z.string()),
  requestedBy: z.string(),
  /** Why the last request came to nothing. Empty when it did not. */
  problem: z.string(),
});

export type NewThread = z.infer<typeof newThreadSchema>;

export const conversationDetailSchema = conversationSchema.extend({
  /** Who last decided about the matter's conversations. Empty when nobody did. */
  decidedBy: z.string(),
  decidedAt: timestampSchema.nullable(),
  conversations: z.array(matterThreadSchema),
  context: contextSchema,
  newThread: newThreadSchema,
});

export type ConversationDetail = z.infer<typeof conversationDetailSchema>;

/** The matters with two or more conversations. With a mailbox, counted for that mailbox. */
export async function getConversations(mailbox: Mailbox | null = null): Promise<Conversation[]> {
  return apiGet(`/v1/conversations${mailboxQuery(mailbox)}`, conversationsSchema);
}

/** One matter's conversations, or undefined when it has no two, or none the person may see. */
export async function getConversation(matterId: string): Promise<ConversationDetail | undefined> {
  try {
    return await apiGet(`/v1/conversations/${encodeURIComponent(matterId)}`, conversationDetailSchema);
  } catch (error) {
    if (error instanceof ApiError && error.status === 404) return undefined;
    throw error;
  }
}
