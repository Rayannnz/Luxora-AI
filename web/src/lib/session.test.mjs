import { visibleItems } from "../navigation/sidebar/sidebar-items.ts";
import { confirmPath, HOME, isCrossSite, isThisMachine, safePath, signInPath } from "./session.ts";
import { problemText } from "./sign-in-problems.ts";
import assert from "node:assert/strict";
import { test } from "node:test";

test("only a path on this site is a destination", () => {
  for (const to of ["/", "/dashboard/review/R-1042?date=2026-12-23&x=a%2Fb"]) assert.equal(safePath(to), to);
  const elsewhere = [
    "https://evil.example",
    "//evil.example",
    "/\\evil.example",
    "\\\\evil.example",
    "/\t/evil.example",
    "/\n/evil.example",
    " //evil.example",
    "javascript:alert(1)",
    "/.//evil.example",
    "/a/..//evil.example",
    "dashboard",
    "",
    `/${"a".repeat(1000)}`,
    ["/dashboard"],
    null,
    undefined,
  ];
  for (const to of elsewhere) assert.equal(safePath(to), HOME, JSON.stringify(to));
  assert.equal(confirmPath("//evil.example"), `/auth/confirm?to=${encodeURIComponent(HOME)}`);
  assert.equal(signInPath("//evil.example"), `/auth/sign-in?to=${encodeURIComponent(HOME)}`);
});

test("a request that another site caused is recognised", () => {
  const from = (site) =>
    isCrossSite(new Request("http://x.example", { headers: site ? { "sec-fetch-site": site } : {} }));
  assert.deepEqual(["cross-site", "same-site", "same-origin", "none", ""].map(from), [true, true, false, false, false]);
});

test("only this machine's own names are this machine", () => {
  for (const host of ["localhost", "localhost:3100", "LOCALHOST:3100", "127.0.0.1", "127.0.0.1:9"]) {
    assert.ok(isThisMachine(host), host);
  }
  const elsewhere = ["evil.example:3100", "localhost.evil.example", "127.0.0.1.evil.example", "evil.example#localhost"];
  for (const host of [...elsewhere, "xlocalhost", "127a0b0c1", "192.168.1.5:3100", "localhost:x", "", null]) {
    assert.ok(!isThisMachine(host), String(host));
  }
});

test("staff and unknown visitors get no administrator screens", () => {
  const urls = (role) => visibleItems(role).flatMap((group) => group.items.map((item) => item.url));
  const everyone = [
    "/dashboard/overview",
    "/dashboard/matters",
    "/dashboard/email-replies",
    "/dashboard/tasks",
    "/dashboard/bank-closing",
    "/dashboard/staff-responders",
    "/dashboard/priority-contacts",
    "/dashboard/vip-clients",
    "/dashboard/new-client-leads",
    "/dashboard/daily-report",
    "/dashboard/review",
    "/dashboard/conversations",
  ];
  assert.deepEqual(urls("staff"), everyone);
  assert.deepEqual(urls(undefined), everyone);
  assert.equal(urls("administrator").length, everyone.length + 5);
});

test("text from an address is never shown", () => {
  assert.equal(problemText(undefined), null);
  assert.match(problemText("not_allowed"), /no access/);
  for (const code of ["Call 555-0100", "constructor", "__proto__"]) assert.match(problemText(code), /went wrong/);
});
