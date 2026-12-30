"use server";

import { type ActionResult, runAction } from "@/lib/api";

import type { UserRole } from "./data";
import { type NewUserValues, newUserSchema, type PasswordValues, passwordSchema } from "./schema";

export async function addUser(values: NewUserValues): Promise<ActionResult> {
  const checked = newUserSchema.safeParse(values);
  // The form checked the same rules, so this did not come from the form.
  if (!checked.success) return { ok: false, code: "invalid", message: "Some fields need to be corrected.", fields: {} };
  return runAction("POST", "/v1/users", checked.data);
}

export async function removeUser(id: string) {
  return runAction("DELETE", `/v1/users/${encodeURIComponent(id)}`);
}

/** Which mailboxes a staff member sees the work of: every mailbox, or the ones that are named. The API enforces it. */
export async function setMailboxes(id: string, all: boolean, mailboxes: string[]): Promise<ActionResult> {
  // A browser sent these, and nothing may count as "every mailbox" by accident.
  if (typeof all !== "boolean" || !Array.isArray(mailboxes) || mailboxes.some((one) => typeof one !== "string")) {
    return { ok: false, code: "invalid", message: "Some fields need to be corrected.", fields: {} };
  }
  return runAction("PUT", `/v1/users/${encodeURIComponent(id)}/mailboxes`, { all, mailboxes: all ? [] : mailboxes });
}

/** Gives a person a password, their first or a new one. The API signs them out, unless it is the administrator's own. */
export async function setPassword(id: string, values: PasswordValues): Promise<ActionResult> {
  const checked = passwordSchema.safeParse(values);
  if (!checked.success) return { ok: false, code: "invalid", message: "Some fields need to be corrected.", fields: {} };
  return runAction("PUT", `/v1/users/${encodeURIComponent(id)}/password`, checked.data);
}

export async function changeRole(id: string, role: UserRole) {
  return runAction("PUT", `/v1/users/${encodeURIComponent(id)}/role`, { role });
}
