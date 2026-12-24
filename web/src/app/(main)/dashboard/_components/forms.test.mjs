// The rules of the forms at their edges. The API has the same rules (backend/internal/api/settings.go, connections.go
// and auth/firm.go), so a form must not refuse what the API takes, nor promise what it refuses.

import { mailboxSchema } from "../connections/_components/schema.ts";
import {
  aiProviderSchema,
  businessHoursSchema,
  clioSchema,
  emailFormatSchema,
} from "../settings/_components/schema.ts";
import { newUserSchema } from "../users/_components/schema.ts";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { test } from "node:test";

const saved = JSON.parse(
  readFileSync(new URL("../../../../../../backend/contract/settings.json", import.meta.url), "utf8"),
);

/** Whether each value of one field is accepted, in otherwise good values. */
const accepted = (schema, good, field, values) => {
  assert.ok(schema.safeParse(good).success);
  return values.map((value) => {
    const result = schema.safeParse({ ...good, [field]: value });
    // A refusal is shown at the field it is about.
    if (!result.success) assert.deepEqual([...new Set(result.error.issues.map((issue) => issue.path[0]))], [field]);
    return result.success;
  });
};

test("the numbers of the AI settings are accepted up to their limits", () => {
  const limits = { timeoutSeconds: [5, 600], contextTokens: [1024, 1_000_000], concurrentJobs: [1, 32] };
  for (const [field, [low, high]] of Object.entries(limits)) {
    const got = accepted(aiProviderSchema, saved.ai, field, [low - 1, low, high, high + 1]);
    assert.deepEqual(got, [false, true, true, false], field);
  }
});

test("an AI address must be a web address, and a model must have a name", () => {
  const addresses = [
    "https://ai.example.com",
    "ftp://ai.example.com",
    "javascript:alert(1)",
    "file:///etc/hosts",
    "/v1",
  ];
  assert.deepEqual(accepted(aiProviderSchema, saved.ai, "endpoint", addresses), [true, false, false, false, false]);
  assert.deepEqual(accepted(aiProviderSchema, saved.ai, "model", ["m", " ", ""]), [true, false, false]);
});

test("business hours take times of a 24-hour clock and days of the week", () => {
  const hours = { ...saved.businessHours, opensAt: "00:00" };
  const times = ["00:01", "23:59", "24:00", "19:60", "9:00", "7 PM", ""];
  const got = accepted(businessHoursSchema, hours, "closesAt", times);
  assert.deepEqual(got, [true, true, false, false, false, false, false]);
  assert.deepEqual(accepted(businessHoursSchema, hours, "days", [["sat", "sun"], ["someday"]]), [true, false]);
});

test("the email format may leave out the footer, but not the sign-off or the follow-up rule", () => {
  const format = (field, values) => accepted(emailFormatSchema, saved.emailFormat, field, values);
  assert.deepEqual(format("signOffLine", ["x".repeat(100), "x".repeat(101), "  "]), [true, false, false]);
  assert.deepEqual(format("footer", ["", "x".repeat(2000), "x".repeat(2001)]), [true, true, false]);
  assert.deepEqual(format("followUpTaskRule", ["f/u", "  "]), [true, false]);
});

test("Clio settings allow fields the firm does not use, and at most 20 roles", () => {
  const unused = { ...saved.clio, dead: "", bankClosing: "", titleCompany: "" };
  assert.ok(clioSchema.safeParse(unused).success);
  const roles = (count) => Array.from({ length: count }, (_, index) => `Role ${index}`);
  const got = accepted(clioSchema, saved.clio, "attorneyRoles", [roles(20), roles(21), ["律师"]]);
  assert.deepEqual(got, [true, false, true]);
  assert.deepEqual(accepted(clioSchema, saved.clio, "gmailPollSeconds", [60, 3600]), [true, true]);
});

test("a user needs a name, an email address and one of the two roles", () => {
  const user = { name: "Riley Chen", email: "riley.chen@example.com", role: "staff" };
  const emails = [
    "r.o'brien+law@mail.example.com",
    " riley@example.com ",
    "riley@example",
    "Riley <r@example.com>",
    "",
  ];
  assert.deepEqual(accepted(newUserSchema, user, "email", emails), [true, true, false, false, false]);
  assert.deepEqual(accepted(newUserSchema, user, "name", ["x".repeat(100), "x".repeat(101), " "]), [
    true,
    false,
    false,
  ]);
  // "none" is what the database gives a removed user. Nobody can be added as one.
  assert.deepEqual(accepted(newUserSchema, user, "role", ["administrator", "none", "owner"]), [true, false, false]);
});

test("a mailbox needs a name that is not only spaces", () => {
  const names = ["Closings", "x".repeat(100), "x".repeat(101), "   "];
  assert.deepEqual(accepted(mailboxSchema, { name: "General" }, "name", names), [true, true, false, false]);
});
