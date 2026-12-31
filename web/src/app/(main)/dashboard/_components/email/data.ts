import { z } from "zod";

import { apiGet } from "@/lib/api";

import { type Mailbox, mailboxQuery } from "../mailbox";
import { sentBySchema } from "../sent-by";
import { timestampSchema } from "../shared-schemas";

export const contactKindSchema = z.enum(["priority", "vip", "lead"]);

/**
 * A link into Gmail: through Google's account chooser, which carries the mailbox's address, or straight to Gmail for
 * a mailbox whose address is not known. Checked, because it is put into a link's address as it comes.
 */
const gmailUrlSchema = z.string().regex(/^https:\/\/(accounts\.google\.com\/AccountChooser\?|mail\.google\.com\/)/);

/** The matter a conversation is linked to. `clioId` is Clio's id: what the Matters screen opens it by. */
const matterRefSchema = z.object({ clioId: z.string(), reference: z.string(), description: z.string() });

/** A mailbox the answer is about. `lastCheckedAt` is when Gmail was last asked about it. */
const watchedMailboxSchema = z.object({
  id: z.string(),
  name: z.string(),
  address: z.string(),
  connected: z.boolean(),
  lastCheckedAt: timestampSchema.nullable(),
  count: z.number(),
});

export type WatchedMailbox = z.infer<typeof watchedMailboxSchema>;

const emailAlertSchema = z.object({
  id: z.string(),
  mailboxId: z.string(),
  receivedAt: timestampSchema,
  ageMinutes: z.number(),
  fromName: z.string(),
  fromEmail: z.string(),
  subject: z.string(),
  matter: matterRefSchema.nullable(),
  /** The lists the sender stands on. Every alert is in a staff mailbox as well. */
  kinds: z.array(contactKindSchema),
  /** The firm answered earlier in the conversation, and a newer email waits. */
  followUp: z.boolean(),
  gmailUrl: gmailUrlSchema,
  /** "" for an email that has no Message-ID to search for. */
  gmailSearchUrl: z.union([z.literal(""), gmailUrlSchema]),
});

/** One email that is unread and unanswered. The API decides that; the screen only lists it. */
export type EmailAlert = z.infer<typeof emailAlertSchema>;

export const emailAlertsSchema = z.object({
  responseMinutes: z.number(),
  windowHours: z.number(),
  counts: z.object({ staff: z.number(), priority: z.number(), vip: z.number(), lead: z.number() }),
  /** The mail of the last `windowHours` in the connected mailboxes, whatever became of it. */
  totals: z.object({ mailboxes: z.number(), received: z.number(), unread: z.number() }),
  mailboxes: z.array(watchedMailboxSchema),
  alerts: z.array(emailAlertSchema),
});

export type EmailAlerts = z.infer<typeof emailAlertsSchema>;

export const getEmailAlerts = (mailbox: Mailbox | null = null) =>
  apiGet(`/v1/email-alerts${mailboxQuery(mailbox)}`, emailAlertsSchema);

export const emailPreviewSchema = z.object({
  subject: z.string(),
  fromName: z.string(),
  from: z.string(),
  to: z.string(),
  cc: z.string(),
  sentAt: timestampSchema,
  /** Email text: untrusted, and shown as plain text only. */
  body: z.string(),
  verified: z.boolean(),
  uncertain: z.boolean(),
});

export type EmailPreview = z.infer<typeof emailPreviewSchema>;

/** One email, read from Gmail now. It stays unread there. */
export const getEmailPreview = (id: string) =>
  apiGet(`/v1/email-alerts/${encodeURIComponent(id)}/preview`, emailPreviewSchema);

const emailReplySchema = z.object({
  id: z.string(),
  mailboxId: z.string(),
  /** Decided by the API from what is in Gmail. A draft never makes a conversation completed. */
  state: z.enum(["awaiting", "in_progress", "completed"]),
  subject: z.string(),
  fromName: z.string(),
  fromEmail: z.string(),
  matter: matterRefSchema.nullable(),
  receivedAt: timestampSchema,
  repliedAt: timestampSchema.nullable(),
  repliedBy: sentBySchema.nullable(),
  unread: z.boolean(),
  threadId: z.string(),
  gmailUrl: gmailUrlSchema,
});

export type EmailReply = z.infer<typeof emailReplySchema>;

export const emailRepliesSchema = z.object({
  mailboxes: z.array(watchedMailboxSchema),
  replies: z.array(emailReplySchema),
});

export const getEmailReplies = (mailbox: Mailbox | null = null) =>
  apiGet(`/v1/email-replies${mailboxQuery(mailbox)}`, emailRepliesSchema);

const contactSchema = z.object({
  id: z.string(),
  kind: contactKindSchema,
  name: z.string(),
  email: z.string(),
  /** A contact of Clio's address book: name and address are Clio's, and are not changed here. */
  fromClio: z.boolean(),
  /** A client that the system put on the priority list. It follows Clio and cannot be removed here. */
  automatic: z.boolean(),
});

export type Contact = z.infer<typeof contactSchema>;

export const contactsSchema = z.object({
  kind: contactKindSchema,
  /** How many addresses the list holds, and how many of them the search finds. */
  total: z.number(),
  matching: z.number(),
  /** The first hundred of those the search finds, by name. */
  contacts: z.array(contactSchema),
});

export type ContactList = z.infer<typeof contactsSchema>;

type Kind = z.infer<typeof contactKindSchema>;

const listed = (path: string, kind: Kind, search: string) =>
  `${path}?kind=${encodeURIComponent(kind)}&q=${encodeURIComponent(search)}`;

/** One of the three lists of contacts. A search looks in the names and the addresses. */
export const getContacts = (kind: Kind, search = "") => apiGet(listed("/v1/contacts", kind, search), contactsSchema);

const clioContactSchema = z.object({
  clioId: z.string(),
  name: z.string(),
  /** The addresses Clio has for the contact, the main one first. */
  emails: z.array(z.string()).min(1),
  isClient: z.boolean(),
});

export type ClioContact = z.infer<typeof clioContactSchema>;

export const clioContactsSchema = z.object({
  contacts: z.array(clioContactSchema),
  /** Clio has further contacts that match: the search should be narrower. */
  more: z.boolean(),
});

export type ClioContacts = z.infer<typeof clioContactsSchema>;

/** The contacts of Clio's address book that can go on a list: those with an email address that it does not hold yet. */
export const getClioContacts = (kind: Kind, search = "") =>
  apiGet(listed("/v1/clio-contacts", kind, search), clioContactsSchema);
