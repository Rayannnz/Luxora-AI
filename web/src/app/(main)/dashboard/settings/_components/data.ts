import { z } from "zod";

import { apiGet } from "@/lib/api";

import { timestampSchema } from "../../_components/shared-schemas";
import {
  AI_PROVIDERS,
  type AiProviderValues,
  type ClioValues,
  type EmailFormatValues,
  type SavedBusinessHours,
  type SendingValues,
  WEEKDAYS,
} from "./schema";

const instructionVersionSchema = z.object({
  version: z.string(),
  createdAt: timestampSchema,
  createdBy: z.string(),
  active: z.boolean(),
  text: z.string(),
});

export type InstructionVersion = z.infer<typeof instructionVersionSchema>;

const evaluationSchema = z.object({
  /** `failed` means the run could not be completed, which says nothing about the model. */
  status: z.enum(["running", "finished", "failed"]),
  provider: z.enum(AI_PROVIDERS),
  endpoint: z.string(),
  model: z.string(),
  total: z.number(),
  answered: z.number(),
  passed: z.number(),
  /** Why a failed run stopped. */
  problem: z.string(),
  startedAt: timestampSchema,
  finishedAt: timestampSchema.nullable(),
  /** False once the provider, its address or the model was changed after the run. */
  current: z.boolean(),
});

export type Evaluation = z.infer<typeof evaluationSchema>;

/**
 * One firm's settings. Every value here is stored per firm, not written into the code (PRD FR-13).
 *
 * This checks the shape only. The rules in `schema.ts` are for saving: a new firm still has empty settings, and
 * its administrator must be able to open the screen to fill them in.
 */
export const settingsSchema = z.object({
  ai: z.object({
    provider: z.enum(AI_PROVIDERS),
    endpoint: z.string(),
    model: z.string(),
    apiKey: z.string(),
    hasSavedKey: z.boolean(),
    timeoutSeconds: z.number(),
    contextTokens: z.number(),
    concurrentJobs: z.number(),
  }) satisfies z.ZodType<AiProviderValues>,
  /** The latest run of the evaluation set and the latest finished one, newest first (PRD FR-14). */
  aiEvaluations: z.array(evaluationSchema),
  businessHours: z.object({
    // Any name: `luxora add-firm` takes every IANA timezone, and the screen must still open for such a firm.
    timezone: z.string(),
    opensAt: z.string(),
    closesAt: z.string(),
    days: z.array(z.enum(WEEKDAYS)),
  }) satisfies z.ZodType<SavedBusinessHours>,
  emailFormat: z.object({
    signOffLine: z.string(),
    footer: z.string(),
    followUpTaskRule: z.string(),
  }) satisfies z.ZodType<EmailFormatValues>,
  /** What the system may send without a person. Both are off until an administrator switches them on. */
  sending: z.object({ reminders: z.boolean(), answers: z.boolean() }) satisfies z.ZodType<SendingValues>,
  clio: z.object({
    lawFirmName: z.string(),
    lawFirmEmail: z.string(),
    lawFirmTelephone: z.string(),
    titleCompany: z.string(),
    lenderAttorney: z.string(),
    specialInstructions: z.string(),
    dead: z.string(),
    bankClosing: z.string(),
    attorneyRoles: z.array(z.string()),
    gmailPollSeconds: z.number(),
  }) satisfies z.ZodType<ClioValues>,
  instructions: z.array(instructionVersionSchema),
});

export type Settings = z.infer<typeof settingsSchema>;

/** The models a provider offers, for the picker beside the model's name. `group` is the model's maker, or empty. */
export const aiModelsSchema = z.object({
  models: z.array(z.object({ id: z.string(), name: z.string(), group: z.string(), contextTokens: z.number() })),
});

export type AiModel = z.infer<typeof aiModelsSchema>["models"][number];

export async function getSettings(): Promise<Settings> {
  return apiGet("/v1/settings", settingsSchema);
}
