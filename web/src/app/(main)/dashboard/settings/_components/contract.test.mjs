// Every answer the API may give, checked against the schema of the screen that shows it.

import { authorizationSchema, sessionSchema } from "../../../../../lib/sign-in-schemas.ts";
import {
  clioContactsSchema,
  contactsSchema,
  emailAlertsSchema,
  emailPreviewSchema,
  emailRepliesSchema,
} from "../../_components/email/data.ts";
import { mailboxesSchema } from "../../_components/mailbox.ts";
import { meSchema } from "../../_components/me.ts";
import { auditEventsSchema } from "../../audit-log/_components/data.ts";
import { bankFilesSchema } from "../../bank-closing/_components/data.ts";
import { connectionsSchema } from "../../connections/_components/data.ts";
import { sendingSchema } from "../../connections/_components/schema.ts";
import { conversationDetailSchema, conversationsSchema } from "../../conversations/_components/data.ts";
import { dailyReportSchema } from "../../daily-report/_components/data.ts";
import { failedJobsSchema } from "../../failed-jobs/_components/data.ts";
import { matterDetailSchema, mattersSchema } from "../../matters/_components/data.ts";
import { reviewItemSchema, reviewItemsSchema } from "../../review/_components/data.ts";
import { tasksSchema } from "../../tasks/_components/data.ts";
import { usersSchema } from "../../users/_components/data.ts";
import { aiModelsSchema, settingsSchema } from "./data.ts";
import { aiProviderSchema, businessHoursSchema, clioSchema, emailFormatSchema } from "./schema.ts";
import assert from "node:assert/strict";
import { readdirSync, readFileSync } from "node:fs";
import { test } from "node:test";

const contract = new URL("../../../../../../../backend/contract/", import.meta.url);

const schemas = {
  "ai-models.json": aiModelsSchema,
  "audit-events.json": auditEventsSchema,
  "authorization.json": authorizationSchema,
  "bank-files.json": bankFilesSchema,
  "connections.json": connectionsSchema,
  "clio-contacts.json": clioContactsSchema,
  "contacts.json": contactsSchema,
  "conversation.json": conversationDetailSchema,
  "conversations.json": conversationsSchema,
  "daily-report.json": dailyReportSchema,
  "email-alerts.json": emailAlertsSchema,
  "email-preview.json": emailPreviewSchema,
  "email-replies.json": emailRepliesSchema,
  "failed-jobs.json": failedJobsSchema,
  "mailboxes.json": mailboxesSchema,
  "matter.json": matterDetailSchema,
  "matters.json": mattersSchema,
  "me.json": meSchema,
  "review-item.json": reviewItemSchema,
  "review-items.json": reviewItemsSchema,
  "session.json": sessionSchema,
  "settings.json": settingsSchema,
  "tasks.json": tasksSchema,
  "users.json": usersSchema,
};

/** Parses, then compares. A schema drops the keys it does not know, so an unknown key makes the two differ. */
const assertMatches = (schema, value) => assert.deepEqual(schema.parse(value), value);

test("every contract file has a schema", () => {
  const files = readdirSync(contract).filter((name) => name.endsWith(".json"));
  assert.deepEqual(files.sort(), Object.keys(schemas).sort());
});

for (const [name, schema] of Object.entries(schemas)) {
  test(`${name} matches its screen`, () => {
    assertMatches(schema, JSON.parse(readFileSync(new URL(name, contract), "utf8")));
  });
}

test("the settings of the contract file pass the rules of their forms", () => {
  const settings = JSON.parse(readFileSync(new URL("settings.json", contract), "utf8"));

  assertMatches(aiProviderSchema, settings.ai);
  assertMatches(businessHoursSchema, settings.businessHours);
  assertMatches(emailFormatSchema, settings.emailFormat);
  assertMatches(clioSchema, settings.clio);
});

test("the switches of every mailbox of the contract file pass the rules of their dialog", () => {
  const { connections } = JSON.parse(readFileSync(new URL("connections.json", contract), "utf8"));

  for (const { sendReminders, sendAnswers } of connections) {
    assertMatches(sendingSchema, { reminders: sendReminders, answers: sendAnswers });
  }
});

test("a new, missing or changed key is noticed", () => {
  const report = JSON.parse(readFileSync(new URL("daily-report.json", contract), "utf8"));
  const [first, ...rest] = report.reminders;
  const { label, ...unlabelled } = first;

  assert.throws(() => assertMatches(dailyReportSchema, { ...report, reminders: [{ ...first, extra: 1 }, ...rest] }));
  assert.throws(() => assertMatches(dailyReportSchema, { ...report, reminders: [unlabelled, ...rest] }));
  assert.throws(() => assertMatches(dailyReportSchema, { ...report, reminders: [{ ...first, label: label.length }] }));
});
