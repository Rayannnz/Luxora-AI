// What the Dashboard says about its lists: the order of the rows, the note under each count and each mailbox.
// The emails are those of backend/contract/email-alerts.json, so the test reads what the API really answers.
import { ageText } from "../../_components/email/age.ts";
import { alertsOf, CATEGORIES, categoryOf } from "../../_components/email/categories.ts";
import { emailAlertsSchema } from "../../_components/email/data.ts";
import { checkedNote, longestFirst, mailFigures, rowDetails, SHOWN, shownNote, waitNote } from "./queue.ts";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { test } from "node:test";

const contract = new URL("../../../../../../../backend/contract/email-alerts.json", import.meta.url);
const answer = emailAlertsSchema.parse(JSON.parse(readFileSync(contract, "utf8")));
const waiting = (id, ageMinutes, kinds = []) => ({ ...answer.alerts[0], id, ageMinutes, kinds });

test("how long an email has waited is said in minutes, hours and days", () => {
  const cases = { 0: "0m", 45: "45m", 60: "1h 0m", 523: "8h 43m", 1439: "23h 59m", 1440: "1d 0h", 1560: "1d 2h" };
  for (const [minutes, text] of Object.entries(cases)) assert.equal(ageText(Number(minutes)), text);
});

test("the email that has waited longest comes first, and the list it came from is left as it was", () => {
  const rows = [waiting("b", 120), waiting("a", 180), waiting("c", 61)];
  assert.deepEqual(
    longestFirst(rows).map(({ id }) => id),
    ["a", "b", "c"],
  );
  assert.deepEqual(
    rows.map(({ id }) => id),
    ["b", "a", "c"],
  );
  assert.deepEqual(longestFirst([]), []);
});

test("each of the four lists counts its own emails, and every email is in the staff's list", () => {
  const rows = [waiting("v", 180, ["vip"]), waiting("l", 120, ["lead"]), waiting("both", 90, ["vip", "priority"])];
  const ids = (key) => alertsOf(key, rows).map(({ id }) => id);
  assert.deepEqual(ids("staff"), ["v", "l", "both"]);
  assert.deepEqual(ids("vip"), ["v", "both"]);
  assert.deepEqual(ids("priority"), ["both"]);
  assert.deepEqual(ids("lead"), ["l"]);
  // The four lists are the menu's four screens, and an unknown one is a fault of the code.
  assert.deepEqual(
    CATEGORIES.map(({ key, url }) => [key, url]),
    [
      ["staff", "/dashboard/staff-responders"],
      ["priority", "/dashboard/priority-contacts"],
      ["vip", "/dashboard/vip-clients"],
      ["lead", "/dashboard/new-client-leads"],
    ],
  );
  assert.equal(categoryOf("vip").title, "VIP Clients");
  assert.throws(() => categoryOf("partners"), /There is no email list "partners"/);
  for (const category of CATEGORIES) assert.match(category.describe(60), /60 minutes/);
});

test("under a list's count stands its longest wait, or that nothing waits", () => {
  assert.equal(waitNote([]), "None waiting");
  assert.equal(waitNote([waiting("a", 61)]), "Longest wait 1h 1m");
  assert.equal(waitNote([waiting("a", 120), waiting("b", 1099), waiting("c", 83)]), "Longest wait 18h 19m");
});

test("under the rows stands how they are ordered, and that a long list has more than are shown", () => {
  assert.equal(SHOWN, 8);
  assert.equal(shownNote(0), "");
  assert.equal(shownNote(1), "");
  assert.equal(shownNote(2), "Longest wait first");
  assert.equal(shownNote(8), "Longest wait first");
  assert.equal(shownNote(9), "The 8 that have waited longest, of 9");
  assert.equal(shownNote(14), "The 8 that have waited longest, of 14");
  // The eight that are shown of a long list are its oldest.
  const many = Array.from({ length: 12 }, (_, at) => waiting(`m${at}`, 100 + at));
  assert.deepEqual(
    longestFirst(many)
      .slice(0, SHOWN)
      .map(({ id }) => id),
    ["m11", "m10", "m9", "m8", "m7", "m6", "m5", "m4"],
  );
});

test("a mailbox says when Gmail was last asked, in New York time, or that nobody asks", () => {
  assert.equal(checkedNote({ connected: true, lastCheckedAt: "2026-12-30T18:41:07Z" }), "Checked 1:41:07 PM");
  assert.equal(checkedNote({ connected: true, lastCheckedAt: null }), "No check has finished yet");
  // A mailbox that is not connected is not checked, whenever it was checked last.
  assert.equal(checkedNote({ connected: false, lastCheckedAt: "2026-12-30T18:41:07Z" }), "Not being checked");
  assert.equal(checkedNote({ connected: false, lastCheckedAt: null }), "Not being checked");
});

test("a row names its mailbox, and the address only when a name leads the row", () => {
  const row = { mailbox: "Closings mailbox", fromName: "Morgan Ellis", fromEmail: "morgan.ellis@ellis-family.example" };
  assert.equal(rowDetails(row), "Closings mailbox · morgan.ellis@ellis-family.example");
  assert.equal(rowDetails({ ...row, fromName: "" }), "Closings mailbox");
});

test("the contract's own answer is one the dashboard can show", () => {
  assert.ok(answer.alerts.length > 0);
  for (const category of CATEGORIES) {
    assert.equal(alertsOf(category.key, answer.alerts).length, answer.counts[category.key], category.key);
  }
  for (const mailbox of answer.mailboxes)
    assert.match(checkedNote(mailbox), /^(Checked \d|Not being checked|No check)/);
});

test("the strip above the list says how many mailboxes are read and what arrived in the last day", () => {
  const figures = (changes) =>
    mailFigures({ ...answer, ...changes }).map(({ label, figure, note }) => [label, figure, note]);
  const totals = { mailboxes: 2, received: 14, unread: 5 };
  const up = { connected: true };
  assert.deepEqual(figures({ totals, mailboxes: [up, up], windowHours: 24 }), [
    ["Mailboxes attached", 2, "Connected and checked."],
    ["Total mails", 14, "Received in the last 24 hours."],
    ["Unread", 5, "Of them, not read yet in Gmail."],
  ]);
  // A mailbox that is not read is named beside the number of those that are: it must not look like fewer mailboxes.
  const down = { connected: false };
  assert.equal(
    figures({ totals, mailboxes: [up, up, down] })[0][2],
    "Connected and checked. 1 more is not being checked.",
  );
  assert.equal(
    figures({ totals: { ...totals, mailboxes: 0 }, mailboxes: [down, down] })[0][2],
    "Connected and checked. 2 more are not being checked.",
  );
  // The contract's own answer has the three numbers, and no more is unread than arrived.
  const [attached, received, unread] = mailFigures(answer).map(({ figure }) => figure);
  assert.equal(attached, answer.mailboxes.filter((mailbox) => mailbox.connected).length);
  assert.ok(unread <= received);
});
