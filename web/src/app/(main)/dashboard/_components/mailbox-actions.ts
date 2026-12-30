"use server";

import { refresh } from "next/cache";
import { cookies } from "next/headers";

import { getMailboxes, MAILBOX_COOKIE } from "./mailbox";

/**
 * Chooses the mailbox that the Daily report and Review show: one of the firm's own, or "" for all.
 * Anything else is ignored. The choice is a filter: what a person may see is decided by the API.
 */
export async function selectMailbox(id: string): Promise<void> {
  const store = await cookies();
  if (id === "") {
    store.delete(MAILBOX_COOKIE);
  } else if ((await getMailboxes()).some((mailbox) => mailbox.id === id)) {
    store.set(MAILBOX_COOKIE, id, { path: "/", maxAge: 60 * 60 * 24 * 365, sameSite: "lax", httpOnly: true });
  }
  refresh();
}
