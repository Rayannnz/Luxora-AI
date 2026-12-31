// The sentences the screens build from what the API says: who sent an email (PRD FR-16), and what is held back.

import { hiddenText } from "../conversations/_components/words.ts";
import { sentBySchema, sentByText } from "./sent-by.ts";
import assert from "node:assert/strict";
import { test } from "node:test";

test("an email of the firm says who sent it, and names nobody without proof", () => {
  const by = (how, name = "Jordan Lee") => sentByText({ how, name, address: "jordan.lee@example.com" });
  assert.equal(by("approved"), "Approved by Jordan Lee, sent by Lexora");
  // The person was removed from the firm since.
  assert.equal(by("approved", ""), "Approved by jordan.lee@example.com, sent by Lexora");
  assert.equal(by("automatic"), "Sent by Lexora (automatic)");
  assert.equal(by("delegation"), "Sent by Jordan Lee (Gmail delegation)");
  assert.equal(by("delegation", ""), "Sent by jordan.lee@example.com (Gmail delegation, not a user of this workspace)");
  assert.equal(by("own_mailbox"), "Sent by Jordan Lee (own mailbox)");
  // Even when a name comes along, it is not said: it is proven by nothing.
  assert.equal(by("unknown"), "Sent from jordan.lee@example.com — individual sender unknown");
  for (const how of sentBySchema.shape.how.options) assert.doesNotMatch(by(how, ""), /undefined|by \(|by ,/, how);
});

test("of conversations in other mailboxes only the number is told", () => {
  assert.equal(hiddenText(1), "1 more in another mailbox");
  assert.equal(hiddenText(3), "3 more in other mailboxes");
});
