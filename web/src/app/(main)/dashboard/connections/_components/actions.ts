"use server";

import { runAction } from "@/lib/api";

import type { GmailLabel } from "../../_components/status-badges";
import type { MailboxValues } from "./schema";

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

export async function sendRemindersFrom(id: string) {
  return runAction("POST", `/v1/connections/${encodeURIComponent(id)}/send-reminders`);
}

export async function removeMailbox(id: string) {
  return runAction("DELETE", `/v1/connections/${encodeURIComponent(id)}`);
}
