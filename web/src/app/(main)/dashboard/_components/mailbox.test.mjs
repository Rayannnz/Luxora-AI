// The mailbox switcher: which mailbox the Work screens show, and what the browser may choose (PRD FR-15). What a person
// may see is the API's to decide (backend/internal/api/mailbox_access_test.go). This is only the filter.

import { activeMailbox } from "./mailbox.ts";
import { selectMailbox } from "./mailbox-actions.ts";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { createServer } from "node:http";
import { after, before, beforeEach, test } from "node:test";

const contract = (name) =>
  JSON.parse(readFileSync(new URL(`../../../../../../backend/contract/${name}`, import.meta.url), "utf8"));
const [closings, bank] = contract("mailboxes.json");
const administrator = contract("me.json");

/** What the API says of the signed-in person and of the mailboxes they may see. */
let me;
let mailboxes;
const api = createServer((request, response) => {
  const answer = { "/v1/me": me, "/v1/mailboxes": mailboxes }[request.url];
  response.writeHead(answer.error ? 503 : 200).end(JSON.stringify(answer));
});
before(async () => {
  await new Promise((resolve) => api.listen(0, "127.0.0.1", resolve));
  process.env.LUXORA_API_URL = `http://127.0.0.1:${api.address().port}`;
});
after(() => api.close());

/** What was done with the browser's cookies, and how often the screen was read again. */
let written;
let refreshed;
beforeEach(() => {
  me = administrator;
  mailboxes = [closings, bank];
  written = [];
  refreshed = 0;
  globalThis.onRefresh = () => {
    refreshed += 1;
  };
  chosen(undefined);
});

function chosen(value) {
  globalThis.testCookieStore = {
    get: (name) => (name === "mailbox" && value !== undefined ? { name, value } : undefined),
    set: (...cookie) => written.push(["set", ...cookie]),
    delete: (name) => written.push(["delete", name]),
  };
}

test("a mailbox of the firm is kept as the choice, and page scripts cannot read it", async () => {
  await selectMailbox(bank.id);
  const year = 60 * 60 * 24 * 365;
  assert.deepEqual(written, [
    ["set", "mailbox", bank.id, { path: "/", maxAge: year, sameSite: "lax", httpOnly: true }],
  ]);
  assert.equal(refreshed, 1);
});

test("all mailboxes is no choice, and what is no mailbox of this person changes nothing", async () => {
  await selectMailbox("");
  assert.deepEqual(written, [["delete", "mailbox"]]);
  written = [];
  for (const id of ["another-firms-mailbox", "__proto__", `${bank.id} `, undefined, { id: bank.id }]) {
    await selectMailbox(id);
  }
  assert.deepEqual(written, []);
});

test("while the API is away the choice stays as it was, and is no success", async () => {
  mailboxes = { error: { code: "database_unavailable", message: "Try again in a moment." } };
  await assert.rejects(selectMailbox(bank.id), { status: 503 });
  assert.deepEqual([written, refreshed], [[], 0]);
});

test("the screens show the chosen mailbox, and all of them when the choice is not one of the person's", async () => {
  assert.equal(await activeMailbox(), null);
  chosen(bank.id);
  assert.deepEqual(await activeMailbox(), bank);
  // Removed, no longer this person's, or written by hand.
  for (const value of ["removed", "", "../users"]) {
    chosen(value);
    assert.equal(await activeMailbox(), null, value);
  }
});

test("with one mailbox there is nothing to choose, but a person limited to it is told whose work it is", async () => {
  mailboxes = [closings];
  // From the time when there were two.
  chosen(closings.id);
  assert.equal(await activeMailbox(), null);
  me = { ...administrator, role: "staff", allMailboxes: false };
  assert.deepEqual(await activeMailbox(), closings);
  // Limited to two of three: the switcher works as for everyone.
  mailboxes = [closings, bank];
  chosen(undefined);
  assert.equal(await activeMailbox(), null);
  chosen(bank.id);
  assert.deepEqual(await activeMailbox(), bank);
  // Limited to a mailbox that is gone.
  mailboxes = [];
  assert.equal(await activeMailbox(), null);
});
