"use server";

import type { z } from "zod";

import { type ActionResult, runAction } from "@/lib/api";

import {
  type AiProviderValues,
  aiProviderSchema,
  type BusinessHoursValues,
  businessHoursSchema,
  type ClioValues,
  clioSchema,
  type EmailFormatValues,
  emailFormatSchema,
  type SendingValues,
  sendingSchema,
} from "./schema";

/** Checks what the browser sent before it goes to the API. A refusal has the same shape as the API's 422. */
async function saveChecked<T>(
  schema: z.ZodType<T>,
  values: unknown,
  path: string,
  toBody: (checked: T) => unknown,
): Promise<ActionResult> {
  const checked = schema.safeParse(values);
  if (checked.success) return runAction("PUT", path, toBody(checked.data));

  const fields: Record<string, string> = {};
  for (const issue of checked.error.issues) fields[String(issue.path[0] ?? "")] ??= issue.message;
  return { ok: false, code: "invalid", message: "Some fields need to be corrected.", fields };
}

export async function saveAiProvider(values: AiProviderValues) {
  // Whether a key is saved is the API's to know, so `hasSavedKey` is not sent.
  return saveChecked(aiProviderSchema, values, "/v1/settings/ai", ({ hasSavedKey: _, ...body }) => ({
    ...body,
    // A key typed for a cloud provider before switching to the local model must not be saved.
    apiKey: body.provider === "local" ? "" : body.apiKey,
  }));
}

export async function saveBusinessHours(values: BusinessHoursValues) {
  return saveChecked(businessHoursSchema, values, "/v1/settings/business-hours", (body) => body);
}

export async function saveEmailFormat(values: EmailFormatValues) {
  return saveChecked(emailFormatSchema, values, "/v1/settings/email-format", (body) => body);
}

export async function saveSending(values: SendingValues) {
  return saveChecked(sendingSchema, values, "/v1/settings/sending", (body) => body);
}

export async function saveClioSettings(values: ClioValues) {
  return saveChecked(clioSchema, values, "/v1/settings/clio", (body) => body);
}

export async function startEvaluation() {
  return runAction("POST", "/v1/settings/ai/evaluation");
}

export async function saveInstructions(text: string) {
  return runAction("POST", "/v1/instructions", { text });
}

export async function activateInstructions(version: string) {
  return runAction("POST", `/v1/instructions/${encodeURIComponent(version)}/activate`);
}
