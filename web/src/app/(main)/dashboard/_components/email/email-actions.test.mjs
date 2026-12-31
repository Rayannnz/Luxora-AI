// What a person does on the email screens: keep the three lists of contacts, of which two are taken from Clio, and
// look at one email. Each action
// sends the request that backend/internal/api/routes.go documents, and a form that the browser did not check is
// refused here, before anything is sent.
import {
  addFromClio,
  addLeadSource,
  previewEmail,
  removeContact,
  saveContact,
  searchClio,
  searchContacts,
} from "./actions.ts";
import { contactSchema } from "./schema.ts";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { createServer } from "node:http";
import { after, before, beforeEach, test } from "node:test";

const contract = (name) =>
  JSON.parse(readFileSync(new URL(`../../../../../../../backend/contract/${name}`, import.meta.url), "utf8"));
const preview = contract("email-preview.json");

/** What the API answers next, as [status, body]. */
let answer;
let requests;
const api = createServer(async (request, response) => {
  let body = "";
  for await (const chunk of request) body += chunk;
  requests.push([request.method, request.url, body && JSON.parse(body)]);
  response.writeHead(answer[0]).end(answer[1] && JSON.stringify(answer[1]));
});
before(async () => {
  await new Promise((resolve) => api.listen(0, "127.0.0.1", resolve));
  process.env.LUXORA_API_URL = `http://127.0.0.1:${api.address().port}`;
});
after(() => {
  api.closeAllConnections();
  api.close();
});
beforeEach(() => {
  answer = [204];
  requests = [];
});

const INVALID = { ok: false, code: "invalid", message: "Some fields need to be corrected.", fields: {} };
const NO_SUCH_LIST = { ok: false, message: "This list does not exist. Open the page again from the menu." };
const avery = { name: " Avery Stone ", email: " avery@stone-title.example " };
const tidy = { name: "Avery Stone", email: "avery@stone-title.example" };

test("a priority contact and a VIP client are taken from Clio by Clio's id, and nothing else is sent", async () => {
  for (const kind of ["priority", "vip"]) {
    requests = [];
    assert.deepEqual(await addFromClio(kind, "7001"), { ok: true });
    assert.deepEqual(requests, [["POST", "/v1/contacts", { kind, clioContactId: "7001" }]]);
  }
  requests = [];
  // A lead source is typed, so it is no contact of Clio. A browser can call the action with any word and any id.
  for (const kind of ["lead", "staff", "partners", "", undefined]) {
    assert.deepEqual(await addFromClio(kind, "7001"), INVALID, String(kind));
  }
  for (const id of [
    "",
    "0",
    "-5",
    "7001 or 1=1",
    "../users",
    "7e3",
    " 7001",
    7001,
    null,
    undefined,
    {},
    "1".repeat(19),
  ]) {
    assert.deepEqual(await addFromClio("vip", id), INVALID, JSON.stringify(id));
  }
  assert.deepEqual(requests, []);
});

test("a lead source is typed in, changed and removed, with the spaces around its fields taken off", async () => {
  assert.deepEqual(await addLeadSource(avery), { ok: true });
  assert.deepEqual(await saveContact("c/1", avery), { ok: true });
  assert.deepEqual(await removeContact("c/1"), { ok: true });
  assert.deepEqual(requests, [
    ["POST", "/v1/contacts", { kind: "lead", ...tidy }],
    ["PUT", "/v1/contacts/c%2F1", tidy],
    ["DELETE", "/v1/contacts/c%2F1", ""],
  ]);
});

test("a lead source the form would not have sent is refused before anything is sent", async () => {
  const wrong = [
    { ...avery, name: "   " },
    { ...avery, name: "x".repeat(101) },
    { ...avery, email: "avery" },
    { ...avery, email: "" },
    { name: "Avery Stone" },
    {},
  ];
  for (const values of wrong) {
    assert.deepEqual(await addLeadSource(values), INVALID, JSON.stringify(values));
    assert.deepEqual(await saveContact("c-1", values), INVALID, JSON.stringify(values));
  }
  // A kind that a browser adds to the fields does not make a lead source anything else.
  assert.deepEqual(await addLeadSource({ ...avery, kind: "vip", clioContactId: "7001" }), { ok: true });
  assert.deepEqual(requests, [["POST", "/v1/contacts", { kind: "lead", ...tidy }]]);
  // The sentences a person reads under a field.
  const said = (values) => contactSchema.safeParse(values).error.issues.map(({ message }) => message);
  assert.deepEqual(said({ name: "", email: "avery" }), [
    "Enter the person's name.",
    "Enter an email address, such as name@example.com.",
  ]);
  assert.deepEqual(said({ ...tidy, name: "x".repeat(101) }), ["Keep it under 100 characters."]);
});

test("what the API refuses about a contact is said in its words", async () => {
  const taken = {
    code: "invalid",
    message: "Some fields need to be corrected.",
    fields: { email: "This address is already on this list." },
  };
  answer = [422, { error: taken }];
  assert.deepEqual(await addLeadSource(avery), { ok: false, ...taken });
  const noAddress = {
    code: "invalid",
    message: "Some fields need to be corrected.",
    fields: { clioContactId: "Clio has no contact with an email address under this id." },
  };
  answer = [422, { error: noAddress }];
  assert.deepEqual(await addFromClio("vip", "7001"), { ok: false, ...noAddress });
  // A client that follows Clio is not removed here, and the person reads why.
  const follows = { code: "follows_clio", message: "This client is on the list because Clio has it as a client." };
  answer = [409, { error: follows }];
  assert.deepEqual(await removeContact("c-1"), { ok: false, ...follows, fields: {} });
  answer = [404, { error: { code: "not_found", message: "This record does not exist." } }];
  assert.deepEqual(await removeContact("gone"), {
    ok: false,
    code: "not_found",
    message: "This record does not exist.",
    fields: {},
  });
});

test("Clio and a list are searched with what a person typed, and a list that is not one is never asked for", async () => {
  const inClio = contract("clio-contacts.json");
  answer = [200, inClio];
  assert.deepEqual(await searchClio("vip", "  Ellis & Sons?kind=lead  "), { ok: true, found: inClio });
  assert.deepEqual(await searchClio("priority", ""), { ok: true, found: inClio });
  const listed = contract("contacts.json");
  answer = [200, listed];
  assert.deepEqual(await searchContacts("lead", "x".repeat(150)), { ok: true, found: listed });
  assert.deepEqual(requests, [
    // What was typed is one value of the request, whatever stands in it.
    ["GET", "/v1/clio-contacts?kind=vip&q=Ellis%20%26%20Sons%3Fkind%3Dlead", ""],
    ["GET", "/v1/clio-contacts?kind=priority&q=", ""],
    ["GET", `/v1/contacts?kind=lead&q=${"x".repeat(100)}`, ""],
  ]);

  requests = [];
  for (const kind of ["lead", "staff", "../users", "", undefined]) {
    assert.deepEqual(await searchClio(kind, "ellis"), NO_SUCH_LIST, String(kind));
  }
  for (const kind of ["staff", "vip&q=x", "", undefined]) {
    assert.deepEqual(await searchContacts(kind, "ellis"), NO_SUCH_LIST, String(kind));
  }
  // What is no text is no search.
  answer = [200, inClio];
  assert.deepEqual(await searchClio("vip", { toString: () => "x" }), { ok: true, found: inClio });
  assert.deepEqual(requests, [["GET", "/v1/clio-contacts?kind=vip&q=", ""]]);

  // Clio being away is said in the API's words, and an answer that is no list is never shown as an empty one.
  answer = [503, { error: { code: "clio_unavailable", message: "Clio is not connected." } }];
  assert.deepEqual(await searchClio("vip", "ellis"), { ok: false, message: "Clio is not connected." });
  answer = [200, { contacts: [{ ...inClio.contacts[0], emails: [] }], more: false }];
  const broken = await searchClio("vip", "ellis");
  assert.equal(broken.ok, false);
  assert.equal("found" in broken, false);
});

test("a search or a preview after the session has ended leads to the sign-in page", async () => {
  answer = [401, { error: { code: "not_signed_in", message: "Sign in to continue." } }];
  // The redirect must pass: caught as a failure, the window would show a sentence of Next.js.
  for (const ask of [
    () => searchClio("vip", "ellis"),
    () => searchContacts("lead", "ellis"),
    () => previewEmail("t-1"),
  ]) {
    await assert.rejects(ask(), { message: /^redirect \/auth\/sign-in\?to=/ });
  }
});

test("an email is read for a preview, and when it cannot be read the person is told why", async () => {
  answer = [200, preview];
  assert.deepEqual(await previewEmail("t/1"), { ok: true, email: preview });
  assert.deepEqual(requests, [["GET", "/v1/email-alerts/t%2F1/preview", ""]]);

  answer = [404, { error: { code: "not_found", message: "This email is no longer in the mailbox." } }];
  assert.deepEqual(await previewEmail("t-1"), { ok: false, message: "This email is no longer in the mailbox." });
  answer = [
    503,
    { error: { code: "gmail_unavailable", message: "Gmail could not be reached. Try again in a moment." } },
  ];
  assert.deepEqual(await previewEmail("t-1"), {
    ok: false,
    message: "Gmail could not be reached. Try again in a moment.",
  });

  // An answer that is no email is never shown as an empty email: the person reads that it could not be read.
  answer = [200, { ...preview, body: undefined }];
  const broken = await previewEmail("t-1");
  assert.equal(broken.ok, false);
  assert.match(broken.message, /unexpected|could not/i);
  assert.equal("email" in broken, false);
});
