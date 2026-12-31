"use server";

import { type ActionResult, ApiError, runAction } from "@/lib/api";

import type { ContactKind } from "./categories";
import {
  type ClioContacts,
  type ContactList,
  type EmailPreview,
  getClioContacts,
  getContacts,
  getEmailPreview,
} from "./data";
import { type ContactValues, contactSchema } from "./schema";

// The form checked the same rules, so a request that fails them did not come from the form.
const INVALID: ActionResult = { ok: false, code: "invalid", message: "Some fields need to be corrected.", fields: {} };

const KINDS: readonly string[] = ["priority", "vip", "lead"] satisfies ContactKind[];
/** The two lists whose contacts are taken from Clio's address book and never typed. */
const FROM_CLIO: readonly string[] = ["priority", "vip"] satisfies ContactKind[];

/** A lead source is the one kind of contact that is typed in. */
export async function addLeadSource(values: ContactValues): Promise<ActionResult> {
  const checked = contactSchema.safeParse(values);
  if (!checked.success) return INVALID;
  return runAction("POST", "/v1/contacts", { kind: "lead", ...checked.data });
}

/** Puts a contact of Clio on a list by Clio's id of it. The API reads the name and the addresses from Clio itself. */
export async function addFromClio(kind: ContactKind, clioContactId: string): Promise<ActionResult> {
  if (!FROM_CLIO.includes(kind) || typeof clioContactId !== "string" || !/^[1-9]\d{0,17}$/.test(clioContactId)) {
    return INVALID;
  }
  return runAction("POST", "/v1/contacts", { kind, clioContactId });
}

export async function saveContact(id: string, values: ContactValues): Promise<ActionResult> {
  const checked = contactSchema.safeParse(values);
  if (!checked.success) return INVALID;
  return runAction("PUT", `/v1/contacts/${encodeURIComponent(id)}`, checked.data);
}

export async function removeContact(id: string) {
  return runAction("DELETE", `/v1/contacts/${encodeURIComponent(id)}`);
}

export type Found<T> = { ok: true; found: T } | { ok: false; message: string };

/** Runs a search that a person asked for at a click, and says in their words why it could not be done. */
async function search<T>(run: () => Promise<T>): Promise<Found<T>> {
  try {
    return { ok: true, found: await run() };
  } catch (error) {
    // Anything else is the sign-in page or a fault of our own, and takes its usual way.
    if (!(error instanceof ApiError)) throw error;
    return { ok: false, message: error.message };
  }
}

// The windows offer only their own list, so another one did not come from them.
const NO_SUCH_LIST = "This list does not exist. Open the page again from the menu.";
const MOST = 100;
const words = (text: unknown) => (typeof text === "string" ? text.trim().slice(0, MOST) : "");

/** Searches Clio's address book for contacts that can go on the list. Clio is asked at the click. */
export async function searchClio(kind: ContactKind, text: string): Promise<Found<ClioContacts>> {
  if (!FROM_CLIO.includes(kind)) return { ok: false, message: NO_SUCH_LIST };
  return search(() => getClioContacts(kind, words(text)));
}

/** Searches one of the three lists by name and by address. */
export async function searchContacts(kind: ContactKind, text: string): Promise<Found<ContactList>> {
  if (!KINDS.includes(kind)) return { ok: false, message: NO_SUCH_LIST };
  return search(() => getContacts(kind, words(text)));
}

export type PreviewResult = { ok: true; email: EmailPreview } | { ok: false; message: string };

/** Reads one email from Gmail when a person asks to see it. It stays unread in Gmail. */
export async function previewEmail(id: string): Promise<PreviewResult> {
  try {
    return { ok: true, email: await getEmailPreview(id) };
  } catch (error) {
    // Anything else is the sign-in page or a fault of our own, and takes its usual way.
    if (!(error instanceof ApiError)) throw error;
    return { ok: false, message: error.message };
  }
}
