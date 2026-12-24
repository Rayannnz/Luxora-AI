// Run with `npm test`. Node's own test runner, no extra dependency.

import { saveAiProvider, saveBusinessHours, saveClioSettings, saveEmailFormat, saveSending } from "./actions.ts";
import { aiProviderSchema, businessHoursSchema, clioSchema, isSameAiTarget, sendingSchema, withSavedKeyRule } from "./schema.ts";
import assert from "node:assert/strict";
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

  assert.deepEqual(await refused(