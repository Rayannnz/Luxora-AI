"use server";

import { type ActionResult, runAction } from "@/lib/api";

import type { UserRole } from "./data";
import { type NewUserValues, newUserSchema } from "./schema";

export async function addUser(values: NewUserValues): Promise<ActionResult> {
  const checked = newUserSchema.safeParse(values);
  // The form checked the same rules, so this did not come from the form.
  if (!checked.success) return { ok: false, code: "invalid", message: "Some fields need to be corrected.", fields: {} };
  return runAction("POST", "/v1/users", checked.data);
}

export async function removeUser(id: string) {
  return runAction("DELETE", `/v1/users/${encodeURIComponent(id)}`);
}

export async function changeRole(id: string, role: UserRole) {
  return runAction("PUT", `/v1/users/${encodeURIComponent(id)}/role`, { role });
}
