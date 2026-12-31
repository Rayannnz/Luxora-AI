// The route handlers of signing in, accepting the firm, signing out and connecting an account: what they ask the
// API, where they send the browser, and which cookies they set. Run as a production build, whose cookies are the
// "__Host-" ones of SECURITY.md, section 5.

import { RequestCookies, ResponseCookies } from "next/dist/compiled/@edge-runtime/cookies/index.js";
import { NextRequest } from "next/server.js";

import assert from "node:assert/strict";
import { readdirSync, readFileSync } from "node:fs";
import { createServer } from "node:http";
import { registerHooks } from "node:module";
import { after, before, test } from "node:test";

const SESSION = "__Host-luxora_session";
const SIGN_IN = "__Host-luxora_sign_in";
const CONNECT = "__Host-luxora_connect";
const REVIEW = "/dashboard/review?kind=manual";
const HOME = "/dashboard/overview";
const SECRET = "an invented password";
const GOOGLE = "https://accounts.google.com/o/oauth2/v2/auth?client_id=example&state=s";
const to = (path) => encodeURIComponent(path);

// The cookies of the request that is being answered. The stand-in of test-hooks.mjs keeps none.
let jar;
registerHooks({
  resolve(specifier, context, nextResolve) {
    if (specifier !== "next/headers") return nextResolve(specifier, context);
    const source = "export const cookies = async () => globalThis.cookieJar(); export const headers = async () => [];";
    return { url: `data:text/javascript,${encodeURIComponent(source)}`, shortCircuit: true };
  },
});
globalThis.cookieJar = () => jar;

/** What the API answers, by path, and what it was asked. */
let answers;
let asked;
const api = createServer(async (request, response) => {
  let body = "";
  for await (const chunk of request) body += chunk;
  const { method, url, headers } = request;
  asked.push({ request: `${method} ${url}`, body: body && JSON.parse(body), session: headers.authorization });
  const [status, answer] = answers[url] ?? [500, "no answer was prepared"];
  response.writeHead(status).end(answer && JSON.stringify(answer));
});

const refusal = (status, code) => [status, { error: { code, message: "A sentence from the API." } }];

let routes;
let problemText;
before(async () => {
  process.env.NODE_ENV = "production";
  await new Promise((resolve) => api.listen(0, "127.0.0.1", resolve));
  process.env.LUXORA_API_URL = `http://127.0.0.1:${api.address().port}`;
  routes = {
    "/auth/start": (await import("./start/route.ts")).POST,
    "/auth/callback": (await import("./callback/route.ts")).GET,
    "/auth/password": (await import("./password/route.ts")).POST,
    "/auth/accept": (await import("./accept/route.ts")).POST,
    "/auth/sign-out": (await import("./sign-out/route.ts")).POST,
    "/connect/start": (await import("../connect/start/route.ts")).POST,
    "/connect/callback": (await import("../connect/callback/route.ts")).GET,
  };
  ({ problemText } = await import("../../../lib/sign-in-problems.ts"));
});
after(() => api.close());

/**
 * Sends one browser request to its handler. A form makes it a POST, and "" one without a form in it. Returns the status, the address the browser is
 * sent to, and the cookies the answer sets, by name.
 */
async function send(path, { form, cookies = {}, site = "same-origin", apiAnswers = {} } = {}) {
  asked = [];
  answers = apiAnswers;
  const sent = new RequestCookies(new Headers());
  for (const [name, value] of Object.entries(cookies)) sent.set(name, value);
  const set = new ResponseCookies(new Headers());
  jar = {
    get: (name) => sent.get(name),
    set: (...cookie) => set.set(...cookie),
    delete: (cookie) => set.delete(cookie),
  };

  const request = new NextRequest(`http://luxora.example${path}`, {
    method: form === undefined ? "GET" : "POST",
    headers: { "sec-fetch-site": site },
    body: form && new URLSearchParams(form),
  });
  const response = await routes[request.nextUrl.pathname](request);
  return {
    status: response.status,
    location: response.headers.get("location"),
    cookies: Object.fromEntries(set.getAll().map((cookie) => [cookie.name, cookie])),
  };
}

/** What every cookie of sign-in must be, so that no page script and no other site gets it. */
function assertCookie(cookie, value) {
  const { httpOnly, secure, sameSite, path, domain } = cookie;
  assert.equal(cookie.value, value);
  assert.deepEqual(
    { httpOnly, secure, sameSite, path, domain },
    { httpOnly: true, secure: true, sameSite: "lax", path: "/", domain: undefined },
  );
}

/** A browser drops a "__Host-" cookie only when the answer that clears it is itself secure and for "/". */
function assertCleared(cookie) {
  assert.equal(cookie.value, "");
  assert.ok(cookie.maxAge === 0 || Number(cookie.expires) === 0);
  assert.equal(cookie.secure, true);
  assert.equal(cookie.path, "/");
}

test("a form that another site sent changes nothing", async () => {
  for (const path of ["/auth/start", "/auth/password", "/auth/accept", "/auth/sign-out", "/connect/start"]) {
    for (const site of ["cross-site", "same-site"]) {
      const form = { to: REVIEW, id: "gmail-1", email: "dana@example.com", password: SECRET };
      const answer = await send(path, { form, cookies: { [SESSION]: "token" }, site });
      assert.deepEqual(answer, { status: 403, location: null, cookies: {} }, `${path} ${site}`);
      assert.deepEqual(asked, []);
    }
  }
});

test("starting a sign-in goes to Google and keeps the flow in this browser", async () => {
  const apiAnswers = { "/v1/sign-in/start": [200, { url: GOOGLE, flow: "sealed-flow" }] };
  const { status, location, cookies } = await send("/auth/start", { form: { to: REVIEW }, apiAnswers });

  assert.deepEqual([status, location], [303, GOOGLE]);
  assert.deepEqual(asked, [{ request: "POST /v1/sign-in/start", body: { to: REVIEW }, session: undefined }]);
  assert.deepEqual(Object.keys(cookies), [SIGN_IN]);
  // The API accepts an answer for 10 minutes (SECURITY.md, section 4). The cookie must not end before that.
  assertCookie(cookies[SIGN_IN], "sealed-flow");
  assert.ok(cookies[SIGN_IN].maxAge >= 600);

  await send("/auth/start", { form: { to: "//evil.example" }, apiAnswers });
  assert.deepEqual(asked[0].body, { to: HOME });
});

test("a sign-in that cannot start returns to the sign-in page, with the page to end on", async () => {
  const refused = [
    [refusal(409, "not_configured"), "not_configured"],
    [refusal(503, "provider_unavailable"), "provider_unavailable"],
    // Only a web address is followed, whatever the API answers.
    [[200, { url: "javascript:alert(1)", flow: "sealed-flow" }], "unexpected_answer"],
  ];
  for (const [answer, problem] of refused) {
    const got = await send("/auth/start", { form: { to: REVIEW }, apiAnswers: { "/v1/sign-in/start": answer } });
    assert.deepEqual(got, {
      status: 303,
      location: `/auth/sign-in?to=${to(REVIEW)}&problem=${problem}`,
      cookies: {},
    });
  }
});

const signedIn = { token: "new-token", to: REVIEW, maxAgeSeconds: 604800 };

test("an email address and its password become a session", async () => {
  const form = { to: REVIEW, email: " dana@example.com ", password: ` ${SECRET} ` };
  const { status, location, cookies } = await send("/auth/password", {
    form,
    apiAnswers: { "/v1/sign-in/password": [200, signedIn] },
  });

  // The address is trimmed. The password goes on as it was typed: a space can be part of it.
  const body = { email: "dana@example.com", password: ` ${SECRET} `, to: REVIEW };
  assert.deepEqual(asked, [{ request: "POST /v1/sign-in/password", body, session: undefined }]);
  assert.deepEqual([status, location], [303, `/auth/confirm?to=${to(REVIEW)}`]);
  assert.deepEqual(Object.keys(cookies), [SESSION]);
  assertCookie(cookies[SESSION], "new-token");
  assert.equal(cookies[SESSION].maxAge, 604800);

  await send("/auth/password", { form: { ...form, to: "//evil.example" } });
  assert.equal(asked[0].body.to, HOME);
});

test("a refused password gives no session, and the address of the page tells nothing of what was typed", async () => {
  const form = { to: REVIEW, email: "dana@example.com", password: SECRET };
  const refused = [refusal(403, "wrong_password"), refusal(409, "not_configured"), [200, { ...signedIn, token: "" }]];
  for (const answer of refused) {
    const got = await send("/auth/password", { form, apiAnswers: { "/v1/sign-in/password": answer } });
    const problem = answer[1].error?.code ?? "unexpected_answer";
    assert.deepEqual(got, { status: 303, location: `/auth/sign-in?to=${to(REVIEW)}&problem=${problem}`, cookies: {} });
    assert.ok(!got.location.includes("dana") && !got.location.includes(SECRET));
  }
  // A form without its fields is a wrong password like any other, and is the API's to refuse.
  await send("/auth/password", { form: { to: REVIEW }, apiAnswers: { "/v1/sign-in/password": refused[0] } });
  assert.deepEqual(asked[0].body, { email: "", password: "", to: REVIEW });
});

test("Google's answer becomes a session, and the flow is used once", async () => {
  const { status, location, cookies } = await send("/auth/callback?code=c%2F1&state=s-1&scope=email", {
    cookies: { [SIGN_IN]: "sealed-flow", [CONNECT]: "another-flow" },
    site: "cross-site", // Google sends the browser here
    apiAnswers: { "/v1/sign-in/finish": [200, signedIn] },
  });

  assert.deepEqual(asked, [
    {
      request: "POST /v1/sign-in/finish",
      body: { code: "c/1", state: "s-1", flow: "sealed-flow" },
      session: undefined,
    },
  ]);
  assert.deepEqual([status, location], [303, `/auth/confirm?to=${to(REVIEW)}`]);
  assert.deepEqual(Object.keys(cookies).sort(), [SESSION, SIGN_IN]);
  assertCookie(cookies[SESSION], "new-token");
  assert.equal(cookies[SESSION].maxAge, 604800);
  assertCleared(cookies[SIGN_IN]);

  const elsewhere = await send("/auth/callback?code=c&state=s", {
    apiAnswers: { "/v1/sign-in/finish": [200, { ...signedIn, to: "https://evil.example" }] },
  });
  assert.equal(elsewhere.location, `/auth/confirm?to=${to(HOME)}`);
});

test("a refused sign-in gives no session, clears the flow and says why", async () => {
  const refused = [refusal(400, "expired"), refusal(403, "not_allowed"), refusal(503, "provider_unavailable")];
  for (const answer of refused) {
    const { code } = answer[1].error;
    const { status, location, cookies } = await send("/auth/callback?code=c&state=s", {
      cookies: { [SIGN_IN]: "sealed-flow" },
      apiAnswers: { "/v1/sign-in/finish": answer },
    });
    assert.deepEqual([status, location], [303, `/auth/sign-in?to=${to(HOME)}&problem=${code}`]);
    assert.deepEqual(Object.keys(cookies), [SIGN_IN], code);
    assertCleared(cookies[SIGN_IN]);
  }

  // Half an answer is not a session either.
  const { cookies } = await send("/auth/callback?code=c&state=s", {
    apiAnswers: { "/v1/sign-in/finish": [200, { ...signedIn, token: "" }] },
  });
  assert.equal(cookies[SESSION], undefined);
});

test("a person who declines at Google or Clio is told so, and the API is not asked", async () => {
  const signIn = await send("/auth/callback?error=access_denied&state=s", { cookies: { [SIGN_IN]: "sealed-flow" } });
  assert.equal(signIn.location, `/auth/sign-in?to=${to(HOME)}&problem=declined`);
  assertCleared(signIn.cookies[SIGN_IN]);
  assert.deepEqual(asked, []);

  const connect = await send("/connect/callback?error=access_denied&state=s", {
    cookies: { [CONNECT]: "sealed-flow" },
  });
  assert.equal(connect.location, "/dashboard/connections?problem=declined");
  assertCleared(connect.cookies[CONNECT]);
  assert.deepEqual(asked, []);
});

test("a request without its form, and an answer without its parts, go to a page that can say what to do", async () => {
  // Not from our pages: a POST with nothing in it, and Google's address opened by hand or cut off by a mail program.
  const session = { [SESSION]: "token" };
  const none = { form: "", cookies: session };
  await send("/auth/start", { ...none, apiAnswers: { "/v1/sign-in/start": refusal(409, "not_configured") } });
  assert.deepEqual(asked[0].body, { to: HOME });

  const password = await send("/auth/password", {
    ...none,
    apiAnswers: { "/v1/sign-in/password": refusal(403, "wrong_password") },
  });
  assert.deepEqual(asked[0].body, { email: "", password: "", to: HOME });
  assert.equal(password.location, `/auth/sign-in?to=${to(HOME)}&problem=wrong_password`);

  const accepted = await send("/auth/accept", { ...none, apiAnswers: { "/v1/me/accept-firm": [204] } });
  assert.equal(accepted.location, HOME);

  const connect = await send("/connect/start", {
    ...none,
    apiAnswers: { "/v1/connections/undefined/authorize": refusal(404, "not_found") },
  });
  assert.equal(connect.location, "/dashboard/connections?problem=not_found");

  const finished = await send("/auth/callback", { apiAnswers: { "/v1/sign-in/finish": refusal(400, "expired") } });
  assert.deepEqual(asked[0].body, { code: "", state: "", flow: "" });
  assert.equal(finished.location, `/auth/sign-in?to=${to(HOME)}&problem=expired`);
  assert.equal(finished.cookies[SESSION], undefined);

  const connected = await send("/connect/callback", {
    cookies: session,
    apiAnswers: { "/v1/connections/finish": refusal(400, "expired") },
  });
  assert.deepEqual(asked[0].body, { code: "", state: "", flow: "" });
  assert.equal(connected.location, "/dashboard/connections?problem=expired");
});

test("a session cookie that is damaged does not keep a person from signing in or out", async () => {
  const cookies = { [SESSION]: "da\nmaged" };
  const form = { to: REVIEW, email: "dana@example.com", password: SECRET };
  const inAgain = await send("/auth/password", {
    form,
    cookies,
    apiAnswers: { "/v1/sign-in/password": [200, signedIn] },
  });
  assert.deepEqual([inAgain.status, inAgain.location], [303, `/auth/confirm?to=${to(REVIEW)}`]);
  assertCookie(inAgain.cookies[SESSION], "new-token");

  const out = await send("/auth/sign-out", {
    form: {},
    cookies,
    apiAnswers: { "/v1/sign-out": refusal(401, "not_signed_in") },
  });
  assert.deepEqual([out.status, out.location], [303, "/auth/sign-in"]);
  assertCleared(out.cookies[SESSION]);
});

test("accepting the firm goes on to the page that was asked for", async () => {
  const accept = (answer, form = { to: REVIEW }) =>
    send("/auth/accept", { form, cookies: { [SESSION]: "token" }, apiAnswers: { "/v1/me/accept-firm": answer } });

  assert.deepEqual(await accept([204]), { status: 303, location: REVIEW, cookies: {} });
  assert.deepEqual(asked, [{ request: "POST /v1/me/accept-firm", body: "", session: "Bearer token" }]);
  assert.equal((await accept([204], { to: "/\\evil.example" })).location, HOME);
  assert.equal((await accept(refusal(401, "not_signed_in"))).location, `/auth/sign-in?to=${to(REVIEW)}`);
  // Not accepted: the person stays where they can try again, and does not get past the question.
  assert.equal(
    (await accept(refusal(503, "database_unavailable"))).location,
    `/auth/confirm?to=${to(REVIEW)}&problem=database_unavailable`,
  );
});

test("signing out ends the session at the API and in this browser, even when the API fails", async () => {
  for (const answer of [[204], refusal(401, "not_signed_in"), [502, "Bad gateway"]]) {
    const { status, location, cookies } = await send("/auth/sign-out", {
      form: {},
      cookies: { [SESSION]: "token" },
      apiAnswers: { "/v1/sign-out": answer },
    });
    assert.deepEqual(asked, [{ request: "POST /v1/sign-out", body: "", session: "Bearer token" }]);
    assert.deepEqual([status, location], [303, "/auth/sign-in"]);
    assertCleared(cookies[SESSION]);
  }
});

test("connecting an account goes to the provider and leaves the session and a started sign-in alone", async () => {
  const { status, location, cookies } = await send("/connect/start", {
    form: { id: "gmail-1" },
    cookies: { [SESSION]: "token", [SIGN_IN]: "sign-in-flow" },
    apiAnswers: { "/v1/connections/gmail-1/authorize": [200, { url: GOOGLE, flow: "sealed-flow" }] },
  });
  assert.deepEqual([status, location], [303, GOOGLE]);
  assert.deepEqual(asked, [{ request: "POST /v1/connections/gmail-1/authorize", body: "", session: "Bearer token" }]);
  assert.deepEqual(Object.keys(cookies), [CONNECT]);
  assertCookie(cookies[CONNECT], "sealed-flow");
  assert.ok(cookies[CONNECT].maxAge >= 600);
});

test("a form cannot make connecting reach another endpoint", async () => {
  await send("/connect/start", { form: { id: "../users/u-1?x=" }, cookies: { [SESSION]: "token" } });
  assert.deepEqual(
    asked.map(({ request }) => request),
    ["POST /v1/connections/..%2Fusers%2Fu-1%3Fx%3D/authorize"],
  );
  await send("/connect/start", { form: { id: ".." }, cookies: { [SESSION]: "token" } });
  assert.deepEqual(asked, []);
});

test("the provider's answer finishes the connection in the session that started it", async () => {
  const { status, location, cookies } = await send("/connect/callback?code=c-1&state=s-1", {
    cookies: { [SESSION]: "token", [CONNECT]: "sealed-flow", [SIGN_IN]: "another-flow" },
    site: "cross-site",
    apiAnswers: { "/v1/connections/finish": [204] },
  });
  assert.deepEqual(asked, [
    {
      request: "POST /v1/connections/finish",
      body: { code: "c-1", state: "s-1", flow: "sealed-flow" },
      session: "Bearer token",
    },
  ]);
  assert.deepEqual([status, location], [303, "/dashboard/connections"]);
  assert.deepEqual(Object.keys(cookies), [CONNECT]);
  assertCleared(cookies[CONNECT]);
});

test("a connection that did not work returns to a page that can say why", async () => {
  const connections = "/dashboard/connections";
  const cases = [
    ["expired", 400, `${connections}?problem=expired`],
    ["access_not_granted", 409, `${connections}?problem=access_not_granted`],
    ["wrong_account", 409, `${connections}?problem=wrong_account`],
    ["stand_in", 409, `${connections}?problem=stand_in`],
    ["provider_unavailable", 503, `${connections}?problem=provider_unavailable`],
    ["not_signed_in", 401, `/auth/sign-in?to=${to(connections)}`],
    ["administrators_only", 403, "/unauthorized"],
  ];
  for (const [code, status, expected] of cases) {
    const apiAnswers = {
      "/v1/connections/gmail-1/authorize": refusal(status, code),
      "/v1/connections/finish": refusal(status, code),
    };
    const start = await send("/connect/start", { form: { id: "gmail-1" }, apiAnswers });
    assert.deepEqual(start, { status: 303, location: expected, cookies: {} }, code);
    const callback = await send("/connect/callback?code=c&state=s", { apiAnswers });
    assert.deepEqual([callback.status, callback.location], [303, expected], code);
  }
});

test("every refusal of the API's sign-in and connecting has a sentence of its own", () => {
  const auth = new URL("../../../../../backend/internal/auth/", import.meta.url);
  const source = readdirSync(auth)
    .filter((name) => name.endsWith(".go") && !name.endsWith("_test.go"))
    .map((name) => readFileSync(new URL(name, auth), "utf8"))
    .join("\n");
  const codes = new Set([...source.matchAll(/Refusal\{\s*http\.\w+,\s*"(\w+)"/g)].map((match) => match[1]));
  // The web app sends no destination that the API refuses, and "try again" is all there is to say about a lost record.
  codes.delete("invalid_destination");
  codes.delete("not_found");
  // Two that do not come from that package: the API's stand_in, and the web app's own "declined".
  for (const code of ["stand_in", "declined"]) codes.add(code);
  assert.ok(codes.size >= 10, `only ${[...codes]}`);

  const general = problemText("no_such_code");
  const sentences = [...codes].map((code) => problemText(code));
  for (const [index, code] of [...codes].entries()) assert.notEqual(sentences[index], general, code);
  assert.equal(new Set(sentences).size, codes.size);
});
