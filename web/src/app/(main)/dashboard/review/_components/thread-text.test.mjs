// Run with `npm test`. Node's own test runner, no extra dependency.

import { splitQuoted } from "./thread-text.ts";
import assert from "node:assert/strict";
import test from "node:test";

test("what the sender wrote is kept, and the repeated conversation is set apart", () => {
  for (const [name, quoted] of [
    ["Gmail", "On Mon, Dec 21, 2026 at 1:13 PM Sam Example <sam@example.com> wrote:\n> Please send the rider."],
    [
      "Gmail, wrapped",
      "On Mon, Dec 21, 2026 at 1:13 PM Sam Example <sam@example.com>\nwrote:\n> Please send the rider.",
    ],
    [
      "Outlook",
      "From: Sam Example <sam@example.com>\nSent: Monday, December 21, 2026 1:13 PM\nTo: Closings\n\nPlease send the rider.",
    ],
    ["a marked line", "> Please send the rider."],
    ["Outlook's line", "________________________________\nPlease send the rider."],
    ["an original message", "-----Original Message-----\nPlease send the rider."],
  ]) {
    const got = splitQuoted(`The rider is attached.\n\nRegards,\nDana\n\n${quoted}`);
    assert.deepEqual(got, { text: "The rider is attached.\n\nRegards,\nDana", quoted }, name);
  }
});

test("a message without a quotation, or that is only one, is shown whole", () => {
  for (const body of [
    "The rider is attached.",
    "On our side nothing is outstanding.\nFrom: here on we wait for you.",
    "> Please send the rider.",
    "On Mon, Dec 21, 2026 at 1:13 PM Sam Example <sam@example.com> wrote:\n> Please send the rider.",
    "",
  ]) {
    assert.deepEqual(splitQuoted(body), { text: body, quoted: "" }, body);
  }
});
