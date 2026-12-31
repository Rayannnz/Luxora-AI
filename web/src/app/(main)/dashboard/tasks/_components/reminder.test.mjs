// "In N days" of a custom reminder: counted from the firm's day, whatever day it is where the browser runs.
import { inDays, MOST_DAYS, reminderSchema } from "./reminder.ts";
import assert from "node:assert/strict";
import { afterEach, test } from "node:test";

const zone = process.env.TZ;
afterEach(() => {
  if (zone === undefined) delete process.env.TZ;
  else process.env.TZ = zone;
});

test("in N days is counted from the firm's day and not from the browser's", (t) => {
  // 11 PM on the 31st in New York: in Karachi and in Auckland it is the 1st, in Honolulu it is the 31st.
  t.mock.timers.enable({ apis: ["Date"], now: new Date("2027-01-01T04:00:00Z") });
  for (const place of ["Asia/Karachi", "Pacific/Auckland", "Pacific/Honolulu", "America/New_York", "UTC"]) {
    process.env.TZ = place;
    assert.equal(inDays("2026-12-31", "0"), "2026-12-31", place);
    assert.equal(inDays("2026-12-31", "5"), "2027-01-05", place);
  }
});

test("months, leap days and the nights the clocks change are counted as days", () => {
  process.env.TZ = "America/New_York";
  assert.equal(inDays("2027-03-13", "2"), "2027-03-15"); // the clocks go forward on the 14th
  assert.equal(inDays("2027-11-06", "2"), "2027-11-08"); // and back on the 7th
  assert.equal(inDays("2028-02-28", "1"), "2028-02-29");
  assert.equal(inDays("2026-12-31", String(MOST_DAYS)), "2027-12-31");
});

test("what is no number of days empties the date", () => {
  for (const text of ["", " ", "-1", "1.5", "1e2", "two", "366", "99999"]) assert.equal(inDays("2026-12-31", text), "");
});

test("the form takes a date and nothing else", () => {
  assert.ok(reminderSchema.safeParse({ on: "2027-01-05" }).success);
  for (const on of ["", "tomorrow", "2027-02-30", "2027-01-05T00:00:00Z", undefined]) {
    assert.equal(reminderSchema.safeParse({ on }).success, false, String(on));
  }
});
