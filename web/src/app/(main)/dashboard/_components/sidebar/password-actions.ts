"use server";

import { type ActionResult, runAction } from "@/lib/api";

import { type OwnPasswordValues, ownPasswordSchema } from "../shared-schemas";

/** The signed-in person replaces their own password. The API ends their sessions in every other browser. */
export async function changePassword(values: OwnPasswordValues): Promise<ActionResult> {
  const checked = ownPasswordSchema.safeParse(values);
  // The form checked the same rules, so this did not come from the form.
  if (!checked.success) return { ok: false, code: "invalid", message: "Some fields need to be corrected.", fields: {} };
  return runAction("PUT", "/v1/me/password", checked.data);
}
