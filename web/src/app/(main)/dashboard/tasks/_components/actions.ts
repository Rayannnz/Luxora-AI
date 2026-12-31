"use server";

import { type ActionResult, runAction } from "@/lib/api";

import { type ReminderValues, reminderSchema } from "./reminder";

// The form checked the same rule, so a request that fails it did not come from the form.
const INVALID: ActionResult = { ok: false, code: "invalid", message: "Some fields need to be corrected.", fields: {} };

export async function setReminder(taskId: string, values: ReminderValues): Promise<ActionResult> {
  const checked = reminderSchema.safeParse(values);
  if (!checked.success) return INVALID;
  return runAction("PUT", `/v1/tasks/${encodeURIComponent(taskId)}/reminder`, checked.data);
}

export async function removeReminder(taskId: string) {
  return runAction("DELETE", `/v1/tasks/${encodeURIComponent(taskId)}/reminder`);
}
