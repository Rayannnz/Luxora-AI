// The rules of the forms at their edges. The API has the same rules (backend/internal/api/settings.go, connections.go
// and auth/firm.go), so a form must not refuse what the API takes, nor promise what it refuses.

import { mailboxSchema, matterFields, mattersSchema } from "../connections/_components/schema.ts";
import {
  addFiles,
  fileSize,
  neverTogether,
  newThreadDialogSchema,
  newThreadFormSchema,
  peopleOf,
} from "../conversations/_components/new-thread-form.ts";
import {
  aiProviderSchema,
  businessHoursSchema,
  clioSchema,
  emailFormatSchema,
} from "../settings/_components/schema.ts";
import { newUserSchema, passwordSchema } from "../users/_components/schema.ts";
import { ownPasswordSchema } from "./shared-schemas.ts";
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

test("a call task replaces the next reminder after 1 to 10 reminder days, a whole number", () => {
  const format = (values) => accepted(emailFormatSchema, saved.emailFormat, "reminderDays", values);
  assert.deepEqual(format([1, 3, 10, 0, 11, -2, 2.5, Number.NaN, "3"]), [
    true,
    true,
    true,
    false,
    false,
    false,
    false,
    false,
    false,
  ]);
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

test("a password is 10 to 72 characters, and one's own needs the current one", () => {
  const ok = (password) => passwordSchema.safeParse({ password }).success;
  assert.deepEqual(["", "123456789", "1234567890", "a".repeat(72), "a".repeat(73)].map(ok), [
    false,
    false,
    true,
    true,
    false,
  ]);
  // Nothing is trimmed: a space can be part of a password.
  assert.equal(passwordSchema.parse({ password: " ten chars " }).password, " ten chars ");

  const own = (current, password) => ownPasswordSchema.safeParse({ current, password }).success;
  assert.deepEqual(
    [own("the old one", "1234567890"), own("", "1234567890"), own("the old one", "short")],
    [true, false, false],
  );
});

test("a mailbox needs a name that is not only spaces", () => {
  const names = ["Closings", "x".repeat(100), "x".repeat(101), "   "];
  assert.deepEqual(accepted(mailboxSchema, { name: "General" }, "name", names), [true, true, false, false]);
});

test("the matters of a mailbox are Clio fields, one on each line, and each once", () => {
  assert.deepEqual(matterFields(" BANK CLOSING \r\n\n  \nRefinance\n"), ["BANK CLOSING", "Refinance"]);
  assert.deepEqual(matterFields(""), []);

  const lines = (count) => Array.from({ length: count }, (_, i) => `Field ${i}`).join("\n");
  const problems = (fields) => mattersSchema.safeParse({ fields }).error?.issues.map((issue) => issue.message) ?? [];
  // No field at all is how a mailbox stops handling matters of its own.
  for (const fine of ["", "BANK CLOSING", `${lines(20)}\n\n`, "x".repeat(200)]) assert.deepEqual(problems(fine), []);
  assert.deepEqual(problems(lines(21)), ["Keep it to 20 fields."]);
  assert.deepEqual(problems("x".repeat(201)), ["Keep each field name under 200 characters."]);
  // Clio's names count without their case, as the API compares them.
  assert.deepEqual(problems("BANK CLOSING\n bank closing "), ["A field is in the list twice."]);
});

test("one new conversation needs somebody to write to, a mailbox, one line of subject and a text", () => {
  const good = {
    to: ["dana@pike-law.example"],
    mailboxId: "box-1",
    subject: "2026-0377 Harlow purchase",
    text: "Dear all,",
  };
  assert.deepEqual(
    accepted(newThreadFormSchema, good, "to", [[], Array(20).fill("a@b.example"), Array(21).fill("a@b.example")]),
    [false, true, false],
  );
  assert.deepEqual(accepted(newThreadFormSchema, good, "mailboxId", ["", "box-2"]), [false, true]);
  assert.deepEqual(
    accepted(newThreadFormSchema, good, "subject", [
      " ",
      "x".repeat(200),
      "x".repeat(201),
      "One\nBcc: x@elsewhere.example",
    ]),
    [false, true, false, false],
  );
  assert.deepEqual(accepted(newThreadFormSchema, good, "text", ["  ", "x".repeat(4000), "x".repeat(4001)]), [
    false,
    true,
    false,
  ]);
});

test("a new conversation takes ten files and 20 MB in all, and says which limit was passed", () => {
  const file = (name, size = 1) => new File([new Uint8Array(size)], name, { lastModified: 1 });
  const problem = (files) => newThreadDialogSchema.shape.files.safeParse(files).error?.issues.map((one) => one.message);
  const names = Array.from({ length: 11 }, (_, i) => file(`${i}.txt`));
  assert.equal(problem([]), undefined);
  assert.equal(problem(names.slice(1)), undefined);
  assert.deepEqual(problem(names), ["Attach at most 10 files. Remove some and try again."]);
  const half = 10 * 1024 * 1024;
  assert.equal(problem([file("a", half), file("b", half)]), undefined);
  const large = problem([file("a", half), file("b", half + 1)]);
  assert.deepEqual(large, ["The files may be 20 MB in all. Remove some and try again."]);

  // The same file chosen twice is attached once. Two files with one name are two.
  const chosen = addFiles([names[0]], [file("0.txt"), file("0.txt", 2)]);
  assert.deepEqual(
    chosen.map((one) => one.size),
    [1, 2],
  );
  assert.deepEqual([0, 1, 1023, 2048, 1024 * 1024 * 1.5].map(fileSize), [
    "0 bytes",
    "1 byte",
    "1023 bytes",
    "2 KB",
    "1.5 MB",
  ]);
});

test("the warning comes when the chosen people were never in one conversation together", () => {
  const person = (email) => ({ email, name: "", role: "" });
  const conversations = [
    { people: [person("attorney@example.com"), person("client@example.com")] },
    { people: [person("attorney@example.com"), person("bank@example.com")] },
  ];
  assert.deepEqual(
    peopleOf(conversations).map((one) => one.email),
    ["attorney@example.com", "client@example.com", "bank@example.com"],
  );
  assert.equal(neverTogether(conversations, ["attorney@example.com", "client@example.com"]), false);
  assert.equal(neverTogether(conversations, ["attorney@example.com", "bank@example.com"]), false);
  // The client and the bank never saw each other's address.
  assert.equal(neverTogether(conversations, ["client@example.com", "bank@example.com"]), true);
  assert.equal(neverTogether(conversations, ["attorney@example.com", "client@example.com", "bank@example.com"]), true);
  assert.equal(neverTogether(conversations, ["client@example.com"]), false);
});
