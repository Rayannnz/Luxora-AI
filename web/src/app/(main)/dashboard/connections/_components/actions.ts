"use server";

import { type ActionResult, runAction } from "@/lib/api";

import type { GmailLabel } from "../../_components/status-badges";
import type { MailboxValues, SendingValues } from "./schema";

export async function disconnect(id: string) {
  return runAction("POST", `/v1/connections/${encodeURIComponent(id)}/disconnect`);
}

export async function createGmailLabel(mailbox: string, label: GmailLabel) {
  return runAction("POST", "/v1/gmail-labels", { mailbox, label });
}

export async function addMailbox({ name }: MailboxValues) {
  return runAction("POST", "/v1/connections", { name });
}

export async function renameMailbox(id: string, { name }: MailboxValues) {
  return runAction("PUT", `/v1/connections/${encodeURIComponent(id)}/name`, { name });
}

export async function makeDefault(id: string) {
  return runAction("POST", `/v1/connections/${encodeURIComponent(id)}/make-default`);
}

export async function saveMatters(id: string, fields: string[]) {
  return runAction("PUT", `/v1/connections/${encodeURIComponent(id)}/matters`, { fields });
}

/**
 * One switch of one mailbox at a time. The other keeps the value the API holds, whatever this page shows for it:
 * a page that has been open since a colleague switched the answers off must not switch them on again.
 */
export async function saveSending(id: string, name: keyof SendingValues, on: boolean): Promise<ActionResult> {
  // A browser sent these. The name picks a key of the request, and nothing may count as "on" by accident.
  if ((name !== "reminders" && name !== "answers") || typeof on !== "boolean") {
    const field = name === "answers" ? "answers" : "reminders";
    return {
      ok: false,
      code: "invalid",
      message: "Some fields need to be corrected.",
      fields: { [field]: "Choose on or off." },
    };
  }
  return runAction("PUT", `/v1/connections/${encodeURIComponent(id)}/sending`, { [name]: on });
}

export async function removeMailbox(id: string) {
  return runAction("DELETE", `/v1/connections/${encodeURIComponent(id)}`);
}
