// What each screen reads: from which endpoint, what it accepts, and what it refuses instead of showing. The contract
// files, and the lists below, are the API's side (backend/internal/api/routes.go, backend/internal/core).

import { authorizationSchema, sessionSchema } from "../../../../lib/sign-in-schemas.ts";
import { visibleItems } from "../../../../navigation/sidebar/sidebar-items.ts";
import { auditEventsSchema, getAuditEvents } from "../audit-log/_components/data.ts";
import { connectionsSchema, getConnections } from "../connections/_components/data.ts";
import {
  conversationDetailSchema,
  conversationsSchema,
  getConversation,
  getConversations,
} from "../conversations/_components/data.ts";
import { dailyReportSchema, getDailyReport } from "../daily-report/_components/data.ts";
import { failedJobsSchema, getFailedJobs } from "../failed-jobs/_components/data.ts";
import { getReviewItem, getReviewItems, reviewItemSchema, reviewItemsSchema } from "../review/_components/data.ts";
import { aiModelsSchema, getSettings, settingsSchema } from "../settings/_components/data.ts";
import { getUsers, usersSchema } from "../users/_components/data.ts";
import { getMailboxes, mailboxesSchema } from "./mailbox.ts";
import { getMe, meSchema } from "./me.ts";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { createServer } from "node:http";
import { after, before, test } from "node:test";

const backend = new URL("../../../../../../backend/", import.meta.url);
const contract = (name) => JSON.parse(readFileSync(new URL(`contract/${name}`, backend), "utf8"));

/** Every endpoint of routes.go. */
const routes = [
  ...readFileSync(new URL("internal/api/routes.go", backend), "utf8").matchAll(/\{pattern: "(\w+) (\S+)"(.*)\}/g),
].map(([, method, path, rest]) => ({
  method,
  path,
  stub: /stub: "([\w.-]+)"/.exec(rest)?.[1],
  adminOnly: rest.includes("adminOnly: true"),
}));

// Answers as the API's stub mode does, or with `failure`.
let failure;
let asked;
const api = createServer((request, response) => {
  asked = request.url;
  const route = routes.find(({ method, path }) => method === request.method && path === request.url);
  const one = { "/v1/review-items/R-1042": "review-item.json", "/v1/conversations/m-1": "conversation.json" };
  const stub = route?.stub ?? one[request.url];
  if (failure) response.writeHead(failure.status).end(JSON.stringify({ error: { message: "No.", ...failure } }));
  else if (stub) response.writeHead(200).end(JSON.stringify(contract(stub)));
  else response.writeHead(404).end();
});
before(async () => {
  await new Promise((resolve) => api.listen(0, "127.0.0.1", resolve));
  process.env.LUXORA_API_URL = `http://127.0.0.1:${api.address().port}`;
});
after(() => api.close());

test("each screen shows the answer of its own endpoint, unchanged", async () => {
  const screens = {
    "me.json": getMe,
    "mailboxes.json": getMailboxes,
    "daily-report.json": getDailyReport,
    "review-items.json": getReviewItems,
    "review-item.json": () => getReviewItem("R-1042"),
    "conversations.json": getConversations,
    "conversation.json": () => getConversation("m-1"),
    "connections.json": getConnections,
    "settings.json": getSettings,
    "users.json": getUsers,
    "audit-events.json": getAuditEvents,
    "failed-jobs.json": getFailedJobs,
  };
  const read = routes.filter(({ method }) => method === "GET").map(({ stub }) => stub);
  assert.deepEqual(Object.keys(screens).sort(), read.sort());
  for (const [file, get] of Object.entries(screens)) assert.deepEqual(await get(), contract(file), file);
});

test("a day without a report is an empty screen, and any other failure is not", async () => {
  failure = { status: 404, code: "no_report" };
  assert.equal(await getDailyReport(), null);
  for (const other of [
    { status: 503, code: "database_unavailable" },
    { status: 404, code: "not_found" },
  ]) {
    failure = other;
    await assert.rejects(getDailyReport(), { code: other.code });
  }
  failure = undefined;
});

test("an unknown review item is not found, and one whose conversation cannot be read is an error", async () => {
  failure = { status: 404, code: "not_found" };
  assert.equal(await getReviewItem("R-9"), undefined);
  // Shown as missing, a person would think that somebody had already decided it.
  failure = { status: 503, code: "gmail_unavailable", message: "Gmail could not be reached." };
  await assert.rejects(getReviewItem("R-1042"), { status: 503, message: "Gmail could not be reached." });
  failure = undefined;
});

test("the id in the address of a review item cannot reach another endpoint", async () => {
  await getReviewItem("../users?x=");
  assert.equal(asked, "/v1/review-items/..%2Fusers%3Fx%3D");
  asked = undefined;
  assert.equal(await getReviewItem(".."), undefined);
  assert.equal(asked, undefined);
});

test("the navigation hides from staff exactly the screens whose data the API refuses them", () => {
  const endpoints = {
    "/dashboard/daily-report": "/v1/daily-report",
    "/dashboard/review": "/v1/review-items",
    "/dashboard/conversations": "/v1/conversations",
    "/dashboard/connections": "/v1/connections",
    "/dashboard/settings": "/v1/settings",
    "/dashboard/users": "/v1/users",
    "/dashboard/audit-log": "/v1/audit-events",
    "/dashboard/failed-jobs": "/v1/failed-jobs",
  };
  const urls = (role) => visibleItems(role).flatMap((group) => group.items.map((item) => item.url));
  const allowed = urls("administrator").filter((url) => {
    const route = routes.find(({ method, path }) => method === "GET" && path === endpoints[url]);
    assert.ok(route, `${url} has no endpoint in this test`);
    return !route.adminOnly;
  });
  assert.deepEqual(urls("staff"), allowed);
});

/** Every value inside a JSON value: how to change it in a copy, and its place, such as "labels[].found". */
function* places(value, place = "", keys = []) {
  if (keys.length > 0) yield { value, place, keys };
  if (value === null || typeof value !== "object") return;
  for (const [key, child] of Object.entries(value)) {
    const name = Array.isArray(value) ? `${place}[]` : `${place}${place && "."}${key}`;
    yield* places(child, name, [...keys, key]);
  }
}

function changed(whole, keys, change) {
  const copy = structuredClone(whole);
  change(
    keys.slice(0, -1).reduce((value, key) => value[key], copy),
    keys.at(-1),
  );
  return copy;
}

/** A value of another type than the given one, whatever that is. */
function ofAnotherType(value) {
  if (Array.isArray(value)) return "text";
  return { string: 7, number: "7", boolean: "true", object: [] }[typeof value];
}

const REVIEW = {
  nullable: [
    "matter",
    "person",
    "task",
    "dueStatus",
    "label",
    "confidence",
    "instructionVersion",
    "model",
    "draft",
    "proposedChange",
    "mailboxId",
    "thread[].sentBy",
  ],
  closed: ["kind", "dueStatus", "label", "createdAt", "thread[].sentAt", "thread[].sentBy.how", "evidence[].source"],
};
const CONVERSATION = {
  nullable: ["lastMessageAt"],
  closed: ["lastMessageAt", "confidence", "status", "senders[].how"],
};
const inList = ({ nullable, closed }) => ({
  nullable: nullable.map((name) => `[].${name}`),
  closed: closed.map((name) => `[].${name}`),
});

// What each answer allows, from the Go types that write it: `optional` is "omitempty", `nullable` a pointer, and
// `closed` a time, a date, an address or one of a fixed list of words. Anything else is text, a number or a list
// that must be there.
const allowed = {
  "ai-models.json": [aiModelsSchema, {}],
  "authorization.json": [authorizationSchema, { closed: ["url"] }],
  "session.json": [sessionSchema, {}],
  "me.json": [meSchema, { closed: ["role"] }],
  "mailboxes.json": [mailboxesSchema, { nullable: ["[].account"], closed: ["[].status"] }],
  "users.json": [usersSchema, { nullable: ["[].lastSignInAt"], closed: ["[].role", "[].lastSignInAt"] }],
  "audit-events.json": [auditEventsSchema, { closed: ["[].createdAt", "[].actorType"] }],
  "failed-jobs.json": [failedJobsSchema, { closed: ["[].failedAt"] }],
  "connections.json": [
    connectionsSchema,
    {
      nullable: ["connections[].account", "connections[].note", "connections[].lastCheckedAt"],
      closed: ["connections[].provider", "connections[].status", "connections[].lastCheckedAt", "labels[].label"],
    },
  ],
  "daily-report.json": [
    dailyReportSchema,
    {
      optional: ["callTasks[].reviewId", "exceptions[].reviewId"],
      closed: [
        "date",
        "startedAt",
        "checkedAt",
        "errors[].source",
        "reminders[].label",
        "callTasks[].state",
        "exceptions[].kind",
      ],
    },
  ],
  "conversations.json": [conversationsSchema, inList(CONVERSATION)],
  "conversation.json": [
    conversationDetailSchema,
    {
      nullable: [
        ...CONVERSATION.nullable,
        "decidedAt",
        "conversations[].firstMessageAt",
        "conversations[].lastMessageAt",
        "conversations[].thread[].sentBy",
      ],
      closed: [
        ...CONVERSATION.closed,
        "decidedAt",
        "conversations[].firstMessageAt",
        "conversations[].lastMessageAt",
        "conversations[].senders[].how",
        "conversations[].thread[].sentAt",
        "conversations[].thread[].sentBy.how",
        "context.state",
        "newThread.state",
      ],
    },
  ],
  "review-item.json": [reviewItemSchema, { ...REVIEW, closed: REVIEW.closed.filter((name) => name !== "label") }],
  "review-items.json": [reviewItemsSchema, inList(REVIEW)],
  "settings.json": [
    settingsSchema,
    {
      nullable: ["aiEvaluations[].finishedAt"],
      closed: [
        "ai.provider",
        "aiEvaluations[].status",
        "aiEvaluations[].provider",
        "aiEvaluations[].startedAt",
        "aiEvaluations[].finishedAt",
        "businessHours.days[]",
        "instructions[].createdAt",
      ],
    },
  ],
};

for (const [file, [schema, { optional = [], nullable = [], closed = [] }]] of Object.entries(allowed)) {
  test(`${file}: a missing field, a wrong type or an unknown word is refused`, () => {
    const answer = contract(file);
    const accepts = (value) => schema.safeParse(value).success;
    const found = { optional: new Set(), nullable: new Set(), closed: new Set() };

    for (const { value, place, keys } of places(answer)) {
      const isField = !place.endsWith("[]");
      if (isField && accepts(changed(answer, keys, (parent, key) => delete parent[key]))) found.optional.add(place);
      const becomes = (other) =>
        changed(answer, keys, (parent, key) => {
          parent[key] = other;
        });
      if (accepts(becomes(null))) found.nullable.add(place);
      if (typeof value === "string" && !accepts(becomes("something_new"))) found.closed.add(place);
      assert.ok(!accepts(becomes(ofAnotherType(value))), `${place} may have another type`);
    }

    // Whether a timezone that the form does not offer may be shown is the question of the last test.
    found.closed.delete("businessHours.timezone");

    const sorted = (names) => [...names].sort();
    assert.deepEqual(sorted(found.optional), sorted(optional), "fields that may be missing");
    assert.deepEqual(sorted(found.nullable), sorted(nullable), "fields that may be null");
    assert.deepEqual(sorted(found.closed), sorted(closed), "fields with a fixed list of values");
  });
}

test("every status the API can give is one the screens know", () => {
  const accepts = (file, change) => {
    const answer = contract(file);
    change(answer);
    allowed[file][0].parse(answer);
  };
  const report = (change) => accepts("daily-report.json", change);
  const item = (change) => accepts("review-item.json", change);

  // The comments of backend/internal/core/report.go.
  for (const kind of ["no_thread", "person_unclear", "missing_clio_data", "excluded_matter", "integration_error"]) {
    report((answer) => Object.assign(answer.exceptions[0], { kind }));
  }
  for (const state of ["proposed", "created", "already_open"]) {
    report((answer) => Object.assign(answer.callTasks[0], { state }));
  }
  for (const source of ["Gmail", "Clio", "AI"]) report((answer) => Object.assign(answer.errors[0], { source }));

  // The checks of the database (backend/migrations/0001_schema.sql and 0410_settings.sql) and core/types.go.
  for (const dueStatus of ["due_today", "overdue", "upcoming", "completed", "inactive", "needs_review", null]) {
    item((answer) => Object.assign(answer, { dueStatus }));
  }
  for (const kind of ["clio_change", "draft_check", "unclear_match", "manual"]) {
    item((answer) => Object.assign(answer, { kind }));
  }
  for (const label of ["Task Draft (Clio)", "Email Replies"]) item((answer) => Object.assign(answer, { label }));
  for (const status of ["connected", "needs_reconnecting", "not_connected"]) {
    accepts("connections.json", (answer) => Object.assign(answer.connections[0], { status }));
  }
  for (const status of ["running", "finished", "failed"]) {
    accepts("settings.json", (answer) => Object.assign(answer.aiEvaluations[0], { status, finishedAt: null }));
  }
  for (const provider of ["local", "bedrock", "openai", "openrouter"]) {
    accepts("settings.json", (answer) => Object.assign(answer.ai, { provider }));
  }
});

test("times are accepted as the API prints them, and a time without an offset is not", () => {
  const at = (createdAt) => auditEventsSchema.safeParse([{ ...contract("audit-events.json")[0], createdAt }]).success;
  // Go prints as many digits of a second as there are.
  for (const time of ["2026-12-23T14:41:55Z", "2026-12-23T14:41:55.1Z", "2026-12-23T14:41:55.123456789Z"]) {
    assert.ok(at(time), time);
  }
  for (const time of ["2026-12-23T14:41:55", "2026-12-23", "2026-13-23T14:41:55Z", ""]) assert.ok(!at(time), time);
  const report = (date) => dailyReportSchema.safeParse({ ...contract("daily-report.json"), date }).success;
  assert.deepEqual(["2026-12-23", "2026-02-30", "2026-12-23T00:00:00Z"].map(report), [true, false, false]);
});

test("a new firm can open its screens before anything is filled in", () => {
  const settings = contract("settings.json");
  const empty = (group) => Object.fromEntries(Object.keys(group).map((key) => [key, ""]));
  settingsSchema.parse({
    ...settings,
    ai: { ...settings.ai, endpoint: "", model: "" },
    aiEvaluations: [],
    businessHours: { ...settings.businessHours, days: [] },
    emailFormat: { ...empty(settings.emailFormat), reminderDays: 3 },
    clio: { ...empty(settings.clio), attorneyRoles: [], gmailPollSeconds: 60 },
    instructions: [],
  });

  const report = contract("daily-report.json");
  for (const [key, value] of Object.entries(report)) if (Array.isArray(value)) report[key] = [];
  dailyReportSchema.parse(report);
  connectionsSchema.parse({ connections: [], labels: [] });
});

test("a firm in a timezone that the form does not offer can still open its settings", () => {
  // `luxora add-firm -timezone` takes an "IANA name" (backend/cmd/luxora/main.go). data.ts says of its schema: "This
  // checks the shape only", because an administrator must be able to open the screen to correct what is in it.
  const settings = contract("settings.json");
  settings.businessHours.timezone = "America/Detroit";
  assert.equal(settingsSchema.parse(settings).businessHours.timezone, "America/Detroit");
});
