// What each screen reads: from which endpoint, what it accepts, and what it refuses instead of showing. The contract
// files, and the lists below, are the API's side (backend/internal/api/routes.go, backend/internal/core).

import { authorizationSchema, sessionSchema } from "../../../../lib/sign-in-schemas.ts";
import { visibleItems } from "../../../../navigation/sidebar/sidebar-items.ts";
import { auditEventsSchema, getAuditEvents } from "../audit-log/_components/data.ts";
import { bankFilesSchema, getBankFiles } from "../bank-closing/_components/data.ts";
import { connectionsSchema, getConnections } from "../connections/_components/data.ts";
import {
  conversationDetailSchema,
  conversationsSchema,
  getConversation,
  getConversations,
} from "../conversations/_components/data.ts";
import { dailyReportSchema, getDailyReport } from "../daily-report/_components/data.ts";
import { failedJobsSchema, getFailedJobs } from "../failed-jobs/_components/data.ts";
import { getMatter, getMatters, matterDetailSchema, mattersSchema, orProblem } from "../matters/_components/data.ts";
import { getReviewItem, getReviewItems, reviewItemSchema, reviewItemsSchema } from "../review/_components/data.ts";
import { aiModelsSchema, getSettings, settingsSchema } from "../settings/_components/data.ts";
import { getTasks, tasksSchema } from "../tasks/_components/data.ts";
import { getUsers, usersSchema } from "../users/_components/data.ts";
import {
  emailAlertsSchema,
  getClioContacts,
  getContacts,
  getEmailAlerts,
  getEmailPreview,
  getEmailReplies,
} from "./email/data.ts";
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
/** Instead of the contract file: an answer that is a success and has another shape. */
let odd;
let asked;
const api = createServer((request, response) => {
  asked = request.url;
  // A list of contacts is asked for by its kind, which stands behind the path.
  const route = routes.find(({ method, path }) => method === request.method && path === request.url.split("?kind=")[0]);
  const one = {
    "/v1/review-items/R-1042": "review-item.json",
    "/v1/conversations/m-1": "conversation.json",
    "/v1/matters/363101": "matter.json",
    "/v1/email-alerts/e-1/preview": "email-preview.json",
  };
  const stub = route?.stub ?? one[request.url];
  if (failure) response.writeHead(failure.status).end(JSON.stringify({ error: { message: "No.", ...failure } }));
  else if (odd) response.writeHead(200).end(JSON.stringify(odd.body));
  else if (stub) response.writeHead(200).end(JSON.stringify(contract(stub)));
  else response.writeHead(404).end();
});
before(async () => {
  await new Promise((resolve) => api.listen(0, "127.0.0.1", resolve));
  process.env.LUXORA_API_URL = `http://127.0.0.1:${api.address().port}`;
});
after(() => api.close());

/** What each screen reads, by the contract file of the answer. */
const screens = {
  "me.json": getMe,
  "mailboxes.json": getMailboxes,
  "daily-report.json": getDailyReport,
  "review-items.json": getReviewItems,
  "review-item.json": () => getReviewItem("R-1042"),
  "conversations.json": getConversations,
  "conversation.json": () => getConversation("m-1"),
  "matters.json": getMatters,
  "matter.json": () => getMatter("363101"),
  "tasks.json": getTasks,
  "bank-files.json": getBankFiles,
  "email-alerts.json": getEmailAlerts,
  "email-preview.json": () => getEmailPreview("e-1"),
  "email-replies.json": getEmailReplies,
  "contacts.json": () => getContacts("vip"),
  "clio-contacts.json": () => getClioContacts("vip", "ellis & sons"),
  "connections.json": getConnections,
  "settings.json": getSettings,
  "users.json": getUsers,
  "audit-events.json": getAuditEvents,
  "failed-jobs.json": getFailedJobs,
};

test("each screen shows the answer of its own endpoint, unchanged", async () => {
  const read = routes.filter(({ method }) => method === "GET").map(({ stub }) => stub);
  assert.deepEqual(Object.keys(screens).sort(), read.sort());
  for (const [file, get] of Object.entries(screens)) assert.deepEqual(await get(), contract(file), file);
});

test("a screen whose reading is refused says so, leads to sign-in, or is not for this person: it is never empty", async () => {
  // None of these codes is a state of a screen of its own (those have the tests below).
  const failures = [
    [{ status: 401, code: "not_signed_in" }, { message: /^redirect \/auth\/sign-in\?to=/ }],
    [{ status: 403, code: "confirm_firm" }, { message: /^redirect \/auth\/confirm\?to=/ }],
    [{ status: 403, code: "administrators_only" }, { message: "redirect /unauthorized" }],
    [
      { status: 503, code: "database_unavailable", message: "Try again in a moment." },
      { name: "ApiError", status: 503, message: "Try again in a moment." },
    ],
    [
      { status: 500, code: "internal" },
      { name: "ApiError", status: 500 },
    ],
  ];
  for (const [file, get] of Object.entries(screens)) {
    for (const [refused, expected] of failures) {
      failure = refused;
      await assert.rejects(get(), expected, `${file} ${refused.code}`);
    }
  }
  failure = undefined;
});

test("an answer of the wrong shape is an error on every screen, and never an empty one", async () => {
  for (const [file, get] of Object.entries(screens)) {
    // Nothing at all, a list where there is none or the other way round, and a list that holds something else.
    for (const wrong of [null, Array.isArray(contract(file)) ? {} : [], [{ id: 7 }], "an HTML page"]) {
      odd = { body: wrong };
      await assert.rejects(get(), { name: "ApiError", code: "unexpected_answer" }, `${file} ${JSON.stringify(wrong)}`);
    }
  }
  odd = undefined;
});

test("the mailbox chosen in the sidebar goes with each request it narrows, as one value", async () => {
  const mailbox = { id: "box/2&all=1", name: "Closings mailbox", account: null, status: "connected", isDefault: true };
  const query = "?mailbox=box%2F2%26all%3D1";
  for (const [get, path] of [
    [getDailyReport, "/v1/daily-report"],
    [getReviewItems, "/v1/review-items"],
    [getConversations, "/v1/conversations"],
    [getEmailAlerts, "/v1/email-alerts"],
    [getEmailReplies, "/v1/email-replies"],
  ]) {
    // The server of this test knows only the paths of routes.go: what it was asked is what counts here.
    await get(mailbox).catch(() => undefined);
    assert.equal(asked, path + query);
    await get(null);
    assert.equal(asked, path);
  }
});

test("a matter whose conversations are gone is not found, and one that cannot be read is an error", async () => {
  // Another mailbox's, fewer than two by now, or never one: the API says the same of all three.
  failure = { status: 404, code: "not_found" };
  assert.equal(await getConversation("m-9"), undefined);
  failure = { status: 503, code: "gmail_unavailable", message: "Gmail could not be reached." };
  await assert.rejects(getConversation("m-1"), { status: 503, message: "Gmail could not be reached." });
  failure = { status: 503, code: "clio_unavailable", message: "Clio is not connected." };
  await assert.rejects(getMatter("363101"), { status: 503, message: "Clio is not connected." });
  failure = undefined;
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

test("the lists of Clio ask for what the address says, and Clio being away is a state of the screen", async () => {
  // The server of this test knows only the paths of routes.go: what it was asked is what counts here.
  await getMatters({ status: "open", q: "a&b", sort: "client", page: 2 }).catch(() => undefined);
  assert.equal(asked, "/v1/matters?status=open&q=a%26b&sort=client&page=2");
  await getTasks({ view: "overdue", page: 3 }).catch(() => undefined);
  assert.equal(asked, "/v1/tasks?view=overdue&page=3");

  failure = { status: 503, code: "clio_unavailable", message: "Clio is not connected." };
  assert.deepEqual(await orProblem(getMatters()), { problem: "Clio is not connected." });
  assert.deepEqual(await orProblem(getMatter("363101")), { problem: "Clio is not connected." });
  failure = { status: 409, code: "view_not_available", message: "Choose another tab." };
  assert.deepEqual(await orProblem(getTasks({ view: "in_progress" })), { problem: "Choose another tab." });
  failure = { status: 500, code: "internal" };
  await assert.rejects(orProblem(getTasks()), { status: 500 });
  failure = { status: 404, code: "not_found" };
  assert.deepEqual(await orProblem(getMatter("9")), { data: undefined });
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
    "/dashboard/matters": "/v1/matters",
    "/dashboard/tasks": "/v1/tasks",
    "/dashboard/bank-closing": "/v1/bank-files",
    "/dashboard/overview": "/v1/email-alerts",
    "/dashboard/email-replies": "/v1/email-replies",
    "/dashboard/staff-responders": "/v1/email-alerts",
    "/dashboard/priority-contacts": "/v1/email-alerts",
    "/dashboard/vip-clients": "/v1/email-alerts",
    "/dashboard/new-client-leads": "/v1/email-alerts",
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
const TASK = {
  nullable: ["dueOn", "createdAt", "lexora", "reminder", "clioUrl"],
  closed: ["dueOn", "createdAt", "lexora.on", "reminder.on", "clioUrl"],
};
const MATTER = {
  nullable: ["openedOn", "pendingOn", "closedOn"],
  closed: ["openedOn", "pendingOn", "closedOn", "clioUrl"],
};
const inside = (list, names) => names.map((name) => `${list}[].${name}`);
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
  "bank-files.json": [
    bankFilesSchema,
    {
      nullable: ["[].receivedOn", "[].closedOn", "[].monthYear"],
      closed: ["[].status", "[].receivedOn", "[].closedOn", "[].monthYear"],
    },
  ],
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
  "matters.json": [
    mattersSchema,
    { nullable: inside("matters", MATTER.nullable), closed: inside("matters", MATTER.closed) },
  ],
  "matter.json": [
    matterDetailSchema,
    {
      nullable: [...MATTER.nullable, ...inside("tasks", TASK.nullable)],
      // The other two dates are null in this file.
      closed: ["openedOn", "clioUrl", "today", ...inside("tasks", TASK.closed)],
    },
  ],
  "tasks.json": [
    tasksSchema,
    { nullable: inside("tasks", TASK.nullable), closed: ["today", ...inside("tasks", TASK.closed)] },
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
  const problems = ["no_thread", "person_unclear", "missing_clio_data", "excluded_matter", "integration_error"];
  for (const kind of [...problems, "custom_reminder"]) {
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

test("a link into Gmail is taken only when it leads to Gmail or to Google's account chooser", () => {
  const answer = contract("email-alerts.json");
  const link = (gmailUrl) =>
    emailAlertsSchema.safeParse({ ...answer, alerts: [{ ...answer.alerts[0], gmailUrl }] }).success;
  // What the API builds: the chooser with the mailbox's address, which goes on to the conversation in that mailbox.
  const built = new URL(answer.alerts[0].gmailUrl);
  assert.equal(built.origin + built.pathname, "https://accounts.google.com/AccountChooser");
  assert.equal(built.searchParams.get("Email"), "closings@example.com");
  assert.match(
    built.searchParams.get("continue"),
    /^https:\/\/mail\.google\.com\/mail\/\?authuser=closings%40example\.com#all\//,
  );
  assert.ok(link(answer.alerts[0].gmailUrl));
  // A mailbox whose address is not known gets the plain link.
  assert.ok(link("https://mail.google.com/mail/?authuser=#all/18c2f0a1b2c3d4e5"));
  for (const elsewhere of [
    "https://accounts.google.com.evil.example/AccountChooser?Email=a%40example.com",
    "https://accounts.google.com/o/oauth2/auth?client_id=x",
    "https://evil.example/?https://mail.google.com/",
    "http://mail.google.com/mail/",
    "javascript:alert(1)",
    "",
  ]) {
    assert.ok(!link(elsewhere), elsewhere);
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
