// Run with `npm test`. Node's own test runner, no extra dependency.

import { saveSending } from "../../connections/_components/actions.ts";
import { sendingSchema } from "../../connections/_components/schema.ts";
import { saveAiProvider, saveBusinessHours, saveClioSettings, saveEmailFormat } from "./actions.ts";
import {
  AI_ENDPOINTS,
  AI_PROVIDERS,
  aiProviderSchema,
  businessHoursSchema,
  clioSchema,
  endpointFor,
  isSameAiTarget,
  withSavedKeyRule,
} from "./schema.ts";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { test } from "node:test";

/** The fields that failed, e.g. ["endpoint"]. Empty when the values are accepted. */
const failedFields = (schema, values) => {
  const result = schema.safeParse(values);
  return result.success ? [] : result.error.issues.map((issue) => issue.path.join("."));
};

const local = {
  provider: "local",
  endpoint: "http://ollama:11434/v1",
  model: "qwen2.5:14b",
  apiKey: "",
  hasSavedKey: false,
  timeoutSeconds: 120,
  contextTokens: 16384,
  concurrentJobs: 1,
};

test("a local model needs an endpoint and no key", () => {
  assert.deepEqual(failedFields(aiProviderSchema, local), []);
  assert.deepEqual(failedFields(aiProviderSchema, { ...local, endpoint: "" }), ["endpoint"]);
  assert.deepEqual(failedFields(aiProviderSchema, { ...local, endpoint: "ollama:11434" }), ["endpoint"]);
});

test("a cloud provider needs a key, typed now or saved before", () => {
  const openai = { ...local, provider: "openai", endpoint: "", model: "gpt-model" };

  assert.deepEqual(failedFields(aiProviderSchema, openai), ["apiKey"]);
  assert.deepEqual(failedFields(aiProviderSchema, { ...openai, apiKey: "sk-test" }), []);
  assert.deepEqual(failedFields(aiProviderSchema, { ...openai, hasSavedKey: true }), []);
  assert.deepEqual(failedFields(aiProviderSchema, { ...openai, provider: "bedrock" }), ["apiKey"]);
});

test("every provider has standard addresses, and the API's own two are the same here", () => {
  for (const provider of AI_PROVIDERS) {
    const list = AI_ENDPOINTS[provider];
    assert.ok(list.length > 0, provider);
    assert.equal(new Set(list.map(({ address }) => address)).size, list.length, provider);
    for (const { address, where } of list) {
      const url = new URL(address);
      assert.notEqual(where.trim(), "", address);
      // A plain address, as the API demands: no user name, question mark, # part or slash at the end.
      assert.equal(url.username + url.search + url.hash, "", address);
      assert.ok(!address.endsWith("/"), address);
      // Client email and a key must not cross the internet in the clear.
      if (provider !== "local") assert.equal(url.protocol, "https:", address);
      // The form accepts each of them for its provider.
      assert.deepEqual(failedFields(aiProviderSchema, { ...local, provider, endpoint: address, apiKey: "k" }), []);
    }
  }
  const api = readFileSync(new URL("../../../../../../../backend/internal/ai/client.go", import.meta.url), "utf8");
  assert.equal(AI_ENDPOINTS.openai[0].address, /openAIBase\s*=\s*"([^"]+)"/.exec(api)?.[1]);
  assert.equal(AI_ENDPOINTS.openrouter[0].address, /openRouterBase\s*=\s*"([^"]+)"/.exec(api)?.[1]);
});

test("the address follows the provider, and a saved key stays usable", () => {
  const savedLocal = { provider: "local", endpoint: "http://10.0.0.5:11434/v1", hasSavedKey: false };
  // Another provider gets its own standard address: never the address of the provider before.
  assert.equal(endpointFor("openrouter", savedLocal), "https://openrouter.ai/api/v1");
  assert.equal(endpointFor("openai", savedLocal), "https://api.openai.com/v1");
  assert.equal(endpointFor("bedrock", savedLocal), "https://bedrock-runtime.us-east-1.amazonaws.com/openai/v1");
  // The saved provider gets its saved address back.
  assert.equal(endpointFor("local", savedLocal), "http://10.0.0.5:11434/v1");
  // A firm that has saved nothing yet starts with the standard address.
  assert.equal(
    endpointFor("local", { provider: "local", endpoint: "", hasSavedKey: false }),
    AI_ENDPOINTS.local[0].address,
  );
  // A saved key was saved for the empty address. Writing the standard address would make the API drop it.
  const savedCloud = { provider: "openrouter", endpoint: "", hasSavedKey: true };
  assert.equal(endpointFor("openrouter", savedCloud), "");
  assert.equal(
    isSameAiTarget({ provider: "openrouter", endpoint: endpointFor("openrouter", savedCloud) }, savedCloud),
    true,
  );
});

test("numbers must be whole and in range", () => {
  assert.deepEqual(failedFields(aiProviderSchema, { ...local, timeoutSeconds: Number.NaN }), ["timeoutSeconds"]);
  assert.deepEqual(failedFields(aiProviderSchema, { ...local, concurrentJobs: 0 }), ["concurrentJobs"]);
  assert.deepEqual(failedFields(aiProviderSchema, { ...local, contextTokens: 2048.5 }), ["contextTokens"]);
});

test("the closing time must be after the opening time, on at least one day", () => {
  const hours = { timezone: "America/New_York", opensAt: "09:00", closesAt: "19:00", days: ["mon", "tue"] };

  assert.deepEqual(failedFields(businessHoursSchema, hours), []);
  assert.deepEqual(failedFields(businessHoursSchema, { ...hours, closesAt: "09:00" }), ["closesAt"]);
  assert.deepEqual(failedFields(businessHoursSchema, { ...hours, closesAt: "08:30" }), ["closesAt"]);
  assert.deepEqual(failedFields(businessHoursSchema, { ...hours, days: [] }), ["days"]);
  assert.deepEqual(failedFields(businessHoursSchema, { ...hours, timezone: "Mars/Olympus" }), ["timezone"]);
});

test("a saved key counts only for the provider and endpoint it was saved with", () => {
  const saved = { ...local, provider: "openai", endpoint: "https://ai.example.com/v1", hasSavedKey: true };
  const failed = (changes, from = saved) =>
    failedFields(aiProviderSchema, withSavedKeyRule({ ...from, ...changes }, from));

  assert.deepEqual(failed({}), []);
  assert.deepEqual(failed({ model: "another-model" }), []);
  assert.deepEqual(failed({ endpoint: " https://ai.example.com/v1// " }), []);
  assert.deepEqual(failed({ endpoint: "https://other.example.com/v1" }), ["apiKey"]);
  assert.deepEqual(failed({ endpoint: "" }), ["apiKey"]);
  assert.deepEqual(failed({ provider: "bedrock" }), ["apiKey"]);
  assert.deepEqual(failed({ endpoint: "https://other.example.com/v1", apiKey: "sk-test" }), []);
  assert.deepEqual(failed({ provider: "local", endpoint: local.endpoint }), []);
  // Nothing was saved, so an unchanged target does not make a key appear.
  assert.deepEqual(failed({}, { ...saved, hasSavedKey: false }), ["apiKey"]);
  assert.equal(isSameAiTarget(saved, { ...saved, endpoint: "https://ai.example.com/V1" }), false);
});

const clio = {
  lawFirmName: "LAW FIRM NAME",
  lawFirmEmail: "",
  lawFirmTelephone: "",
  titleCompany: "",
  lenderAttorney: "",
  specialInstructions: "",
  dead: "DEAD",
  bankClosing: "BANK CLOSING",
  attorneyRoles: ["Seller Attorney"],
  gmailPollSeconds: 60,
};

// The same cases as TestClioSettings of the API.
test("the Clio settings follow the API's rules", () => {
  const failed = (changes) => failedFields(clioSchema, { ...clio, ...changes });

  assert.deepEqual(failed({}), []);
  assert.deepEqual(failed({ dead: "x".repeat(201) }), ["dead"]);
  assert.deepEqual(failed({ bankClosing: " dead " }), ["bankClosing"]);
  assert.deepEqual(failed({ attorneyRoles: [] }), ["attorneyRoles"]);
  assert.deepEqual(failed({ attorneyRoles: ["Seller Attorney", " - "] }), ["attorneyRoles"]);
  assert.deepEqual(failed({ attorneyRoles: ["Seller Attorney", "seller attorney "] }), ["attorneyRoles"]);
  assert.deepEqual(failed({ attorneyRoles: ["x".repeat(101)] }), ["attorneyRoles"]);
  for (const gmailPollSeconds of [59, 3601, 60.5, Number.NaN]) {
    assert.deepEqual(failed({ gmailPollSeconds }), ["gmailPollSeconds"]);
  }
});

test("automatic sending needs a clear on or off for both switches", () => {
  for (const reminders of [true, false]) {
    for (const answers of [true, false]) assert.deepEqual(failedFields(sendingSchema, { reminders, answers }), []);
  }
  assert.deepEqual(failedFields(sendingSchema, {}), ["reminders", "answers"]);
  // Nothing may count as "on" by accident.
  for (const value of ["true", "on", "false", 1, 0, null, undefined]) {
    assert.deepEqual(failedFields(sendingSchema, { reminders: false, answers: value }), ["answers"]);
    assert.deepEqual(failedFields(sendingSchema, { reminders: value, answers: false }), ["reminders"]);
  }
});

test("the settings actions check their input on the server", async () => {
  // Port 1 answers nothing: a value that got past the check would come back as "unreachable".
  process.env.LUXORA_API_URL = "http://127.0.0.1:1";
  const refused = async (result) => {
    const { code, fields } = await result;
    return [code, ...Object.keys(fields)];
  };

  assert.deepEqual(await refused(saveAiProvider({ ...local, endpoint: "" })), ["invalid", "endpoint"]);
  assert.deepEqual(await refused(saveAiProvider({ ...local, provider: "openai" })), ["invalid", "apiKey"]);
  assert.deepEqual(await refused(saveBusinessHours({ days: [] })), [
    "invalid",
    "timezone",
    "opensAt",
    "closesAt",
    "days",
  ]);
  assert.deepEqual(
    await refused(saveEmailFormat({ signOffLine: "", footer: "", followUpTaskRule: "x", reminderDays: 3 })),
    ["invalid", "signOffLine"],
  );
  assert.deepEqual(
    await refused(saveEmailFormat({ signOffLine: "Example Law", footer: "", followUpTaskRule: "x", reminderDays: 0 })),
    ["invalid", "reminderDays"],
  );
  assert.deepEqual(await refused(saveClioSettings({ ...clio, gmailPollSeconds: 30 })), ["invalid", "gmailPollSeconds"]);
  assert.deepEqual(await refused(saveSending("c-1", "answers", "true")), ["invalid", "answers"]);
  assert.deepEqual(await refused(saveSending("c-1", "reminders", 1)), ["invalid", "reminders"]);
  assert.deepEqual(await refused(saveSending("c-1", "firmId", true)), ["invalid", "reminders"]);
  assert.deepEqual(await refused(saveAiProvider(local)), ["unreachable"]);
});
