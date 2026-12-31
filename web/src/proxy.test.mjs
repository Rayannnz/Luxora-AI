// Who may open a page: a signed-out visitor, a signed-in one, and anyone while the API needs no sign-in
// (SECURITY.md, section 5, "The development login").

import { unstable_doesMiddlewareMatch as covers } from "next/experimental/testing/server.js";
import { NextRequest } from "next/server.js";

import { SESSION_COOKIE } from "./lib/session.ts";
import assert from "node:assert/strict";
import { createServer } from "node:http";
import { registerHooks } from "node:module";
import { after, before, beforeEach, mock, test } from "node:test";

// The stand-in for next/server in test-hooks.mjs has no responses, and the proxy is about nothing else.
registerHooks({
  resolve(specifier, context, nextResolve) {
    const isProxy = context.parentURL?.includes("/src/proxy.ts");
    return nextResolve(isProxy && specifier === "next/server" ? "next/server.js" : specifier, context);
  },
});

/** What GET /v1/me answers someone without a session, and how often it was asked. */
let status;
let asked;
const api = createServer((request, response) => {
  assert.equal(request.url, "/v1/me");
  asked += 1;
  response.writeHead(status).end("{}");
});
before(async () => {
  await new Promise((resolve) => api.listen(0, "127.0.0.1", resolve));
  process.env.LUXORA_API_URL = `http://127.0.0.1:${api.address().port}`;
});
after(() => api.close());

const SIGN_IN_NEEDED = 401;
const NO_SIGN_IN_NEEDED = 200;

// The proxy remembers for a while that sign-in is needed, so every test starts an hour later than the one before. (A
// new copy of the module for each test would do too, but the coverage report then counts only one of the copies.)
const { proxy, config } = await import("./proxy.ts");
let now = Date.parse("2026-12-24T15:00:00Z");
beforeEach(() => {
  asked = 0;
  now += 3_600_000;
  mock.timers.reset();
  mock.timers.enable({ apis: ["Date"], now });
});
after(() => mock.timers.reset());

/** Asks the proxy for a page. Returns "goes on", or the status with the address or text of its own answer. */
async function visit(path, { host = "luxora.example", method = "GET", session = false, headers = {} } = {}) {
  const request = new NextRequest(`http://${host}${path}`, { method, headers: { host, ...headers } });
  if (session) request.cookies.set(SESSION_COOKIE, "a-token");
  const response = await proxy(request);
  if (response.headers.get("x-middleware-next")) return "goes on";
  const location = response.headers.get("location");
  return `${response.status} ${location ? location.replace(`http://${host}`, "") : ""}`.trim();
}

test("a signed-out visitor is sent to sign in, and back to the page they asked for", async () => {
  status = SIGN_IN_NEEDED;
  const signIn = `307 /auth/sign-in?to=${encodeURIComponent("/dashboard/review/R-1042?a=1&b=2")}`;
  assert.equal(await visit("/dashboard/review/R-1042?a=1&b=2"), signIn);
  assert.equal(await visit("/dashboard/review/R-1042?a=1&b=2", { method: "HEAD" }), signIn);
  assert.equal(await visit("/dashboard/review/R-1042?a=1&b=2", { host: "localhost:3100" }), signIn);
  // Pages whose names only begin like those of the way in are not part of it.
  for (const path of ["/authors", "/connections", "/unauthorized/more", "/"]) {
    assert.equal(await visit(path), `307 /auth/sign-in?to=${encodeURIComponent(path)}`);
  }
});

test("the way in is open to a signed-out visitor", async () => {
  status = SIGN_IN_NEEDED;
  for (const path of ["/auth/sign-in?to=%2F", "/auth/callback?code=c&state=s", "/connect/callback", "/unauthorized"]) {
    assert.equal(await visit(path), "goes on", path);
  }
});

test("a signed-in visitor goes on, and so does an action whose session has ended", async () => {
  status = SIGN_IN_NEEDED;
  assert.equal(await visit("/dashboard/settings", { session: true }), "goes on");
  // The API answers "Sign in to continue.", which then reaches the screen with what was typed in it.
  assert.equal(await visit("/dashboard/settings", { method: "POST" }), "goes on");
});

test("the page learns which address was asked for, and a browser cannot choose it", async () => {
  status = SIGN_IN_NEEDED;
  const request = new NextRequest("http://luxora.example/dashboard/review?a=1", {
    headers: { host: "luxora.example", "x-luxora-path": "/somewhere/else" },
  });
  request.cookies.set(SESSION_COOKIE, "a-token");
  const response = await proxy(request);
  assert.equal(response.headers.get("x-middleware-request-x-luxora-path"), "/dashboard/review?a=1");
});

test("without sign-in the app answers at this machine's own names only", async () => {
  status = NO_SIGN_IN_NEEDED;
  for (const host of ["localhost:3100", "127.0.0.1:3100"]) {
    assert.equal(await visit("/dashboard/settings", { host }), "goes on", host);
  }
  const requests = [
    ["/dashboard/settings", {}],
    ["/dashboard/settings", { method: "POST" }],
    ["/dashboard/settings", { session: true }], // such a site can send a cookie of its own
    ["/connect/start", { method: "POST" }],
    ["/auth/sign-in", {}],
  ];
  for (const host of ["evil.example:3100", "192.168.1.5:3100", "localhost.evil.example"]) {
    for (const [path, options] of requests) {
      assert.equal(await visit(path, { ...options, host }), "403", `${host} ${path} ${JSON.stringify(options)}`);
    }
  }
});

test("while the API is down nobody is sent to sign in, and once it answers everyone is", async () => {
  // The page itself then says that the server cannot be reached.
  status = 503;
  assert.equal(await visit("/dashboard/review"), "goes on");
  const address = process.env.LUXORA_API_URL;
  process.env.LUXORA_API_URL = "http://127.0.0.1:1";
  assert.equal(await visit("/dashboard/review"), "goes on");
  process.env.LUXORA_API_URL = address;
  status = SIGN_IN_NEEDED;
  assert.match(await visit("/dashboard/review"), /^307 \/auth\/sign-in/);
});

test("without an address in the settings the proxy asks the API on this machine", async (t) => {
  const address = process.env.LUXORA_API_URL;
  delete process.env.LUXORA_API_URL;
  const fetched = t.mock.method(globalThis, "fetch", async () => new Response("{}", { status: SIGN_IN_NEEDED }));
  try {
    assert.match(await visit("/dashboard/review"), /^307 \/auth\/sign-in/);
  } finally {
    process.env.LUXORA_API_URL = address;
  }
  assert.equal(fetched.mock.calls[0].arguments[0], "http://localhost:8080/v1/me");
});

test("a real installation does not ask the API again for every request, but does after a minute", async () => {
  status = SIGN_IN_NEEDED;
  for (let visits = 0; visits < 5; visits += 1) await visit("/dashboard/review", { session: true });
  assert.equal(asked, 1);

  // The installation was started again with the development login: the lock must close within a minute.
  status = NO_SIGN_IN_NEEDED;
  mock.timers.tick(61_000);
  assert.equal(await visit("/dashboard/review", { session: true }), "403");
});

test("the proxy sees every page, action and route handler", () => {
  const pages = ["/", "/dashboard/review/R-1", "/auth/start", "/connect/callback", "/unauthorized", "/no-such-page"];
  for (const url of pages) assert.ok(covers({ config, nextConfig: {}, url }), url);
  for (const url of ["/_next/static/chunks/a.js", "/robots.txt", "/icon"]) {
    assert.ok(!covers({ config, nextConfig: {}, url }), url);
  }
});
