"use server";

import { type ActionResult, runAction } from "@/lib/api";

import { type BankFileValues, bankFileFormSchema, newBankFileSchema } from "./schema";

// The form checked the same rules, so what is refused here did not come from the form.
const INVALID: ActionResult = {
  ok: false,
  code: "invalid",
  message: "Some fields need to be corrected.",
  fields: {},
};

export async function addBankFile(values: BankFileValues): Promise<ActionResult> {
  const checked = newBankFileSchema.safeParse(values);
  return checked.success ? runAction("POST", "/v1/bank-files", checked.data) : INVALID;
}

/** Saves every field of a file. `version` is the one the person saw: the API refuses an older one. */
export async function saveBankFile(id: string, version: number, values: BankFileValues): Promise<ActionResult> {
  const checked = bankFileFormSchema.safeParse(values);
  if (!checked.success || !Number.isInteger(version)) return INVALID;
  return runAction("PUT", `/v1/bank-files/${encodeURIComponent(id)}`, { ...checked.data, version });
}
