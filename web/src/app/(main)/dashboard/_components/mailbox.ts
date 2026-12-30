// biome-ignore lint/correctness/noUndeclaredDependencies: Next.js provides this module itself.
import "server-only";

import { cache } from "react";

import { cookies } from "next/headers";

import { z } from "zod";

import { apiGet } from "@/lib/api";

import { getMe } from "./me";

export const mailboxSchema = z.object({
  id: z.string(),
  name: z.string(),
  /** The Gmail address. Null while the mailbox is not connected. */
  account: z.string().nullable(),
  status: z.enum(["connected", "needs_reconnecting", "not_connected"]),
  /** True for the one mailbox that follows up every matter that no other mailbox handles. */
  isDefault: z.boolean(),
});

/** One Gmail mailbox of the firm that the signed-in person may see. */
export type Mailbox = z.infer<typeof mailboxSchema>;

export const mailboxesSchema = z.array(mailboxSchema);

/**
 * The cookie that keeps the mailbox chosen in the sidebar. Its name is fixed here: no Server Action
 * takes a cookie's name from the browser.
 */
export const MAILBOX_COOKIE = "mailbox";

/** The mailboxes whose work the person may see. Asked for once per request, however many components need them. */
export const getMailboxes = cache(() => apiGet("/v1/mailboxes", mailboxesSchema));

/**
 * The mailbox chosen in the sidebar, or null for all mailboxes. A choice that the API no longer lists,
 * because the mailbox was removed or is no longer this person's to see, counts as all.
 */
export const activeMailbox = cache(async (): Promise<Mailbox | null> => {
  const [mailboxes, me] = await Promise.all([getMailboxes(), getMe()]);
  // A person whom an administrator limited to one mailbox sees that mailbox's work, and the screens name it.
  if (!me.allMailboxes && mailboxes.length === 1) return mailboxes[0] ?? null;
  // With one mailbox there is nothing to choose, whatever an old cookie says.
  if (mailboxes.length < 2) return null;
  const chosen = (await cookies()).get(MAILBOX_COOKIE)?.value;
  return mailboxes.find((mailbox) => mailbox.id === chosen) ?? null;
});

/** `?mailbox=<id>` for a request about the chosen mailbox, or nothing for all mailboxes. */
export const mailboxQuery = (mailbox: Mailbox | null): string =>
  mailbox ? `?mailbox=${encodeURIComponent(mailbox.id)}` : "";
