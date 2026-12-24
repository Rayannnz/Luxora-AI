"use server";

import type { z } from "zod";

import { type ActionResult, ApiError, apiAsk, apiSend, runAction } from "@/lib/api";

import { type AiModel, aiModelsSchema } from "./data";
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
} from "./schema";

/** Checks what the browser sent before it goes to the API. A refusal has the same shape as the API's 422. */
async function saveChecked<T>(
  schema: z.ZodType<T>,
  values: unknown,
  path: string,
  toBody: (checked: T) => unknown,
  send: (body: unknown) => Promise<ActionResult> = (body) => runAction("PUT", path, body),
): Promise<ActionResult> {
  const checked = schema.safeParse(values);
  if (checked.success) return send(toBody(checked.data));

  const fields: Record<string, string> = {};
  for (const issue of checked.error.issues) fields[String(issue.path[0] ?? "")] ??= issue.message;
  return { ok: false, code: "invalid", message: "Some fields need to be corrected.", fields };
}

// Whether a key is saved is the API's to know, so `hasSavedKey` is not sent.
const aiBody = ({ hasSavedKey: _, ...body }: AiProviderValues) => ({
  ...body,
  // A key typed for a cloud provider before switching to the local model must not leave the web app.
  apiKey: body.provider === "local" ? "" : body.apiKey,
});

export async function saveAiProvider(values: AiProviderValues) {
  return saveChecked(aiProviderSchema, values, "/v1/settings/ai", aiBody);
}

/** What the API said of a request that changes nothing. Unlike `runAction`, the screen is not refreshed. */
function refusal(error: unknown): Extract<ActionResult, { ok: false }> {
  if (!(error instanceof ApiError)) throw error;
  return { ok: false, code: error.code, message: error.message, fields: error.fields };
}

/** Asks the model in the form one small question, before anything is saved. What was typed stays in the form. */
export async function checkAiModel(values: AiProviderValues) {
  return saveChecked(aiProviderSchema, values, "/v1/settings/ai/check", aiBody, (body) =>
    apiSend("POST", "/v1/settings/ai/check", body).then((): ActionResult => ({ ok: true }), refusal),
  );
}

export type AiModelsResult = { ok: true; models: AiModel[] } | { ok: false; message: string };

/** The models of the provider in the form. The API checks the three values; an empty key means the saved one. */
export async function listAiModels(target: Pick<AiProviderValues, "provider" | "endpoint" | "apiKey">) {
  const body = {
    provider: target?.provider,
    endpoint: target?.endpoint,
    apiKey: target?.provider === "local" ? "" : target?.apiKey,
  };
  return apiAsk("/v1/settings/ai/models", body, aiModelsSchema).then(
    ({ models }): AiModelsResult => ({ ok: true, models }),
    (error): AiModelsResult => {
      const { message, fields } = refusal(error);
      // The picker has no fields of its own, so the sentence about the key or the address is the message.
      return { ok: false, message: Object.values(fields)[0] ?? message };
    },
  );
}

export async function saveBusinessHours(values: BusinessHoursValues) {
  return saveChecked(businessHoursSchema, values, "/v1/settings/business-hours", (body) => body);
}

export async function saveEmailFormat(values: EmailFormatValues) {
  return saveChecked(emailFormatSchema, values, "/v1/settings/email-format", (body) => body);
}

/**
 * One switch at a time. The other keeps the value the API holds, whatever this page shows for it: a page that has been
 * open since a colleague switched the answers off must not switch them on again.
 */
export async function saveSending(name: keyof SendingValues, on: boolean): Promise<ActionResult> {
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
  return runAction("PUT", "/v1/settings/sending", { [name]: on });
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
