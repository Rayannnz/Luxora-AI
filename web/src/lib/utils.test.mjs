// Dates and times as the screens print them: New York time (DECISIONS.md, 10.5), whatever timezone the server or the
// browser runs in, and a date without a time never moves by a day (web/AGENTS.md, "Creating or extending a screen").

import { formatDate, formatDateTime, getInitials } from "./utils.ts";
import assert from "node:assert/strict";
import { after, test } from "node:test";

const own = process.env.TZ;
after(() => {
  if (own === undefined) delete process.env.TZ;
  else process.env.TZ = own;
});

/** Runs the check on machines far behind, at, and far ahead of UTC. */
function onEveryMachine(check) {
  const offsets = new Set();
  for (const zone of ["Pacific/Honolulu", "America/New_York", "UTC", "Asia/Karachi", "Pacific/Kiritimati"]) {
    process.env.TZ = zone;
    offsets.add(new Date("2026-12-24T00:00:00Z").getTimezoneOffset());
    check(zone);
  }
  assert.equal(offsets.size, 5, "the timezone of this process did not change");
}

test("a date without a time is the same day on every machine", () => {
  onEveryMachine((zone) => {
    assert.equal(formatDate("2026-12-24"), "Dec 24, 2026", zone);
    assert.equal(formatDate("2027-01-01"), "Jan 1, 2027", zone);
    assert.equal(formatDate("2028-02-29"), "Feb 29, 2028", zone);
    // The days on which the clocks change.
    assert.equal(formatDate("2026-03-08"), "Mar 8, 2026", zone);
    assert.equal(formatDate("2026-11-01"), "Nov 1, 2026", zone);
  });
});

test("a time is New York time on every machine, on the right day", () => {
  onEveryMachine((zone) => {
    assert.equal(formatDateTime("2026-12-23T14:04:10Z"), "Dec 23, 2026, 9:04 AM", zone);
    // Late in the evening in New York it is already the next day in UTC.
    assert.equal(formatDateTime("2026-12-24T04:59:59Z"), "Dec 23, 2026, 11:59 PM", zone);
    assert.equal(formatDateTime("2026-12-24T05:00:00Z"), "Dec 24, 2026, 12:00 AM", zone);
    assert.equal(formatDateTime("2026-07-01T14:04:10Z"), "Jul 1, 2026, 10:04 AM", zone);
    // The same moment, written with an offset.
    assert.equal(formatDateTime("2026-12-23T19:04:10+05:00"), "Dec 23, 2026, 9:04 AM", zone);
  });
});

test("the hour that daylight saving skips and the hour it repeats are printed right", () => {
  const time = (iso) => formatDateTime(iso, undefined, { timeStyle: "short" });
  assert.deepEqual(["2026-03-08T06:59:00Z", "2026-03-08T07:00:00Z"].map(time), ["1:59 AM", "3:00 AM"]);
  assert.deepEqual(["2026-11-01T05:59:00Z", "2026-11-01T06:00:00Z", "2026-11-01T07:00:00Z"].map(time), [
    "1:59 AM",
    "1:00 AM",
    "2:00 AM",
  ]);
});

test("a person without a picture is shown by the first letters of their name", () => {
  const names = ["Alex Morgan", "  dana   maria reyes ", "Prince", "élodie Ng", "", "   ", undefined, null];
  assert.deepEqual(names.map(getInitials), ["AM", "DMR", "P", "ÉN", "?", "?", "?", "?"]);
});
