// Validation for the settings forms. This file imports only zod, so `npm test` can run it directly in Node.
// These rules help the person filling in the form; the backend must still check everything it receives.
import { z } from "zod";

/** The same four values as `firms.ai_provider` in the PRD data model. */
export const AI_PROVIDERS = ["local", "bedrock", "openai", "openrouter"] as const;
export type AiProvider = (typeof AI_PROVIDERS)[number];

/**
 * The addresses each provider is usually served at. The first is filled in when the provider is chosen, and all of
 * them are offered beside the address field. An administrator can still type another address.
 *
 * The addresses of OpenAI and OpenRouter are the ones the API itself uses for an empty address
 * (`backend/internal/ai/client.go`); a test keeps them the same. AWS Bedrock has one address per region.
 */
export const AI_ENDPOINTS: Record<AiProvider, readonly { address: string; where: string }[]> = {
  local: [
    { address: "http://ollama:11434/v1", where: "Ollama as a container of this installation" },
    { address: "http://host.docker.internal:11434/v1", where: "Ollama installed on this computer" },
    { address: "http://localhost:11434/v1", where: "Ollama beside Luxora, without Docker" },
  ],
  bedrock: [
    { address: "https://bedrock-runtime.us-east-1.amazonaws.com/openai/v1", where: "US East (N. Virginia)" },
    { address: "https://bedrock-runtime.us-east-2.amazonaws.com/openai/v1", where: "US East (Ohio)" },
    { address: "https://bedrock-runtime.us-west-2.amazonaws.com/openai/v1", where: "US West (Oregon)" },
  ],
  openai: [{ address: "https://api.openai.com/v1", where: "OpenAI" }],
  openrouter: [{ address: "https://openrouter.ai/api/v1", where: "OpenRouter" }],
};

const isHttpUrl = (value: string) => {
  try {
    return ["http:", "https:"].includes(new URL(value).protocol);
  } catch {
    return false;
  }
};

const wholeNumber = (label: string, min: number, max: number) =>
  z
    .number({ error: `Enter ${label} as a number.` })
    .int("Use a whole number.")
    .min(min, `Must be at least ${min}.`)
    .max(max, `Must be at most ${max}.`);

export const aiProviderSchema = z
  .object({
    provider: z.enum(AI_PROVIDERS),
    endpoint: z.string().trim(),
    model: z.string().trim().min(1, "Enter the model name."),
    /** Write-only. Left empty, the saved key is kept. */
    apiKey: z.string().trim(),
    /** Whether a key is already saved for the chosen provider. The key itself never comes back. */
    hasSavedKey: z.boolean(),
    timeoutSeconds: wholeNumber("the timeout", 5, 600),
    contextTokens: wholeNumber("the context size", 1024, 1_000_000),
    concurrentJobs: wholeNumber("the number of jobs", 1, 32),
  })
  .refine((values) => values.provider !== "local" || values.endpoint !== "", {
    path: ["endpoint"],
    error: "A local model needs the address it is served at.",
  })
  .refine((values) => values.endpoint === "" || isHttpUrl(values.endpoint), {
    path: ["endpoint"],
    error: "Enter an address that starts with http:// or https://.",
  })
  .refine((values) => values.provider === "local" || values.apiKey !== "" || values.hasSavedKey, {
    path: ["apiKey"],
    error: "A cloud provider needs a key.",
  });

export type AiProviderValues = z.infer<typeof aiProviderSchema>;

type AiTarget = Pick<AiProviderValues, "provider" | "endpoint">;

/**
 * What the address field holds when `provider` is chosen. Another provider than the saved one gets its standard
 * address: the address of the provider before must not stay, or the key and the list of models would be asked of the
 * wrong place. The saved provider gets its saved address back.
 *
 * A saved cloud provider with a key and no address keeps the empty field. The API takes an empty address and the
 * typed standard address for two places, and does not use a saved key for another place than it was saved for.
 */
export const endpointFor = (provider: AiProvider, saved: AiTarget & Pick<AiProviderValues, "hasSavedKey">) => {
  const standard = AI_ENDPOINTS[provider][0].address;
  if (provider !== saved.provider) return standard;
  return saved.endpoint || (saved.hasSavedKey ? "" : standard);
};

const trimEndpoint = (endpoint: string) => endpoint.trim().replace(/\/+$/, "");

/** Whether two settings send the firm's data to the same place. Spaces around the address and slashes after it do not count. */
export const isSameAiTarget = (a: AiTarget, b: AiTarget) =>
  a.provider === b.provider && trimEndpoint(a.endpoint) === trimEndpoint(b.endpoint);

/**
 * The form's values as the API will see them. The API discards the saved key when the provider or the endpoint
 * changes, so that a saved key can never be sent to a new address.
 */
export const withSavedKeyRule = (values: AiProviderValues, saved: AiProviderValues): AiProviderValues => ({
  ...values,
  hasSavedKey: saved.hasSavedKey && isSameAiTarget(values, saved),
});

// ponytail: United States timezones only. Add more when a firm outside the US is set up.
export const TIMEZONES = [
  "America/New_York",
  "America/Chicago",
  "America/Denver",
  "America/Phoenix",
  "America/Los_Angeles",
  "America/Anchorage",
  "Pacific/Honolulu",
] as const;

export const WEEKDAYS = ["mon", "tue", "wed", "thu", "fri", "sat", "sun"] as const;

const time = z.string().regex(/^([01]\d|2[0-3]):[0-5]\d$/, "Enter a time.");

export const businessHoursSchema = z
  .object({
    timezone: z.enum(TIMEZONES, "Choose one of the timezones."),
    opensAt: time,
    closesAt: time,
    days: z.array(z.enum(WEEKDAYS)).min(1, "Choose at least one day."),
  })
  // Both are HH:MM on a 24-hour clock, so comparing the text compares the times.
  .refine((values) => values.closesAt > values.opensAt, {
    path: ["closesAt"],
    error: "The closing time must be after the opening time.",
  });

export type BusinessHoursValues = z.infer<typeof businessHoursSchema>;
/** What is saved: a firm added from the command line may be in a timezone that the form does not offer. */
export type SavedBusinessHours = Omit<BusinessHoursValues, "timezone"> & { timezone: string };

export const emailFormatSchema = z.object({
  signOffLine: z.string().trim().min(1, "Enter the sign-off line.").max(100, "Keep it under 100 characters."),
  footer: z.string().trim().max(2000, "Keep it under 2,000 characters."),
  followUpTaskRule: z.string().trim().min(1, "Enter the text that a follow-up task name contains."),
});

export type EmailFormatValues = z.infer<typeof emailFormatSchema>;

/** What the system may send without a person (PRD FR-09), as the Settings screen shows it. A change is saved one switch at a time (`saveSending`). */
export const sendingSchema = z.object({
  reminders: z.boolean("Choose on or off."),
  answers: z.boolean("Choose on or off."),
});

export type SendingValues = z.infer<typeof sendingSchema>;

/** The Clio custom fields the product reads. The form shows them in this order. */
export const CLIO_FIELDS = [
  "lawFirmName",
  "lawFirmEmail",
  "lawFirmTelephone",
  "titleCompany",
  "lenderAttorney",
  "specialInstructions",
  "dead",
  "bankClosing",
] as const;

const clioField = z.string().trim().max(200, "Keep it under 200 characters.");

const isUnique = (names: string[]) => new Set(names.map((name) => name.toLowerCase())).size === names.length;

export const clioSchema = z
  .object({
    // Left empty, a field is one the firm does not use.
    lawFirmName: clioField,
    lawFirmEmail: clioField,
    lawFirmTelephone: clioField,
    titleCompany: clioField,
    lenderAttorney: clioField,
    specialInstructions: clioField,
    dead: clioField,
    bankClosing: clioField,
    attorneyRoles: z
      .array(z.string().trim())
      .min(1, "Add at least one role.")
      .max(20, "Keep it to 20 roles.")
      .refine(
        (roles) => roles.every((role) => /[\p{L}\p{Nd}]/u.test(role)),
        "Enter each role as it is written in Clio.",
      )
      .refine((roles) => roles.every((role) => role.length <= 100), "Keep each role under 100 characters.")
      .refine(isUnique, "A role is in the list twice."),
    gmailPollSeconds: wholeNumber("the number of seconds", 60, 3600),
  })
  .superRefine((values, context) => {
    const used = new Set<string>();
    for (const field of CLIO_FIELDS) {
      const name = values[field].toLowerCase();
      if (name === "") continue;
      if (used.has(name)) {
        context.addIssue({ code: "custom", path: [field], message: "Another setting above already uses this field." });
      }
      used.add(name);
    }
  });

export type ClioValues = z.infer<typeof clioSchema>;
