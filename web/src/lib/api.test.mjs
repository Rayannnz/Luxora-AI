import { z } from "zod";

import { ApiError, apiAsk, apiGet, apiSend, runAction } from "./api.ts";
import { SESSION_COOKIE } from "./session.ts";
import assert from "node:assert/strict";
import { createServer } from "node:http";
import { after, before, test } from "node:test";

const okSchema = z.object({ ok: z.boolean() });
const requests = [];
let authorization;
const answers = {
  "/ok": [200, '{"ok":true,"later":1}'],
  "/odd": [200, '{"ok":"yes"}'],
  "/html": [502, "<html>Bad gateway</html>"],
  "/invalid": [
    422,
    '{"error":{"code":"invalid","message":"Check the form.","fields":{"model":"Enter the model name."}}}',
  ],
  "/staff": [403, '{"error":{"code":"administrators_only","message":"Only an administrator can do this."}}'],
  "/ended": [401, '{"error":{"code":"not_signed_in","message":"Sign in to continue."}}'],
  "/new": [403, '{"error":{"code":"confirm_firm","message":"Confirm your firm first."}}'],
  "/done": [204, undefined],
};

const server = createServer(async (request, response) => {
  let body = "";
  for await (const chunk of request) body += chunk;
  requests.push([request.method, request.url, body]);
  authorization = request.headers.authorization;
  const [status, answer] = answers[request.url] ?? [404, "404 page not found"];
  response.writeHead(status).end(answer);
});

before(async () => {
  await new Promise((resolve) => server.listen(0, "127.0.0.1", resolve));
  process.env.LUXORA_API_URL = `http://127.0.0.1:${server.address().port}`;
});
after(() => server.close());

test("a GET is parsed, and an answer of the wrong shape is an error", async () => {
  assert.deepEqual(await apiGet("/ok", okSchema), { ok: true });
  await assert.rejects(apiGet("/odd", okSchema), { name: "ApiError", code: "unexpected_answer" });
});

test("an error keeps the API's status, code, message and fields", async () => {
  await assert.rejects(apiSend("PUT", "/invalid", { model: "" }), {
    status: 422,
    code: "invalid",
    message: "Check the form.",
    fields: { model: "Enter the model name." },
  });
  assert.deepEqual(requests.at(-1), ["PUT", "/invalid", '{"model":""}']);
  await assert.rejects(apiGet("/html", okSchema), { status: 502, code: "unexpected_answer" });
  await assert.rejects(apiGet("/staff", okSchema), /redirect \/unauthorized/);
});

test("the session goes with every request, and a visitor without one is sent to sign in and back", async () => {
  await apiGet("/ok", okSchema);
  assert.equal(authorization, undefined);
  globalThis.testCookies = [[SESSION_COOKIE, { value: "a-token" }]];
  globalThis.testHeaders = { "x-luxora-path": "/dashboard/review?a=1&b=2" };
  for (const send of [
    () => apiGet("/ok", okSchema),
    () => apiAsk("/ok", {}, okSchema),
    () => apiSend("DELETE", "/done"),
  ]) {
    await send();
    assert.equal(authorization, "Bearer a-token");
  }
  await assert.rejects(apiGet("/ended", okSchema), {
    message: "redirect /auth/sign-in?to=%2Fdashboard%2Freview%3Fa%3D1%26b%3D2",
  });
  await assert.rejects(apiGet("/new", okSchema), {
    message: "redirect /auth/confirm?to=%2Fdashboard%2Freview%3Fa%3D1%26b%3D2",
  });
  // An action does not leave the screen, where something may have been typed.
  assert.equal((await runAction("POST", "/ended")).code, "not_signed_in");
  globalThis.testCookies = undefined;
  globalThis.testHeaders = undefined;
});

test("a cookie that is no session of ours counts as none, so that the person can sign in again", async () => {
  // Anyone can write a cookie. Of these, fetch() takes none as a header, and would fail each screen and the sign-in.
  for (const value of ["a\nb", "a\r\nX-Other: 1", "ключ", "\u0000", "a token", "two, tokens", ""]) {
    globalThis.testCookies = [[SESSION_COOKIE, { value }]];
    authorization = "nothing was asked";
    assert.deepEqual(await apiGet("/ok", okSchema), { ok: true }, JSON.stringify(value));
    assert.equal(authorization, undefined, JSON.stringify(value));
    assert.deepEqual(await runAction("DELETE", "/done"), { ok: true });
  }
  // What the API gives out: 32 random bytes as base64url.
  const token = Buffer.alloc(32, 0xfb).toString("base64url");
  assert.match(token, /[-_]/);
  globalThis.testCookies = [[SESSION_COOKIE, { value: token }]];
  await apiGet("/ok", okSchema);
  assert.equal(authorization, `Bearer ${token}`);
  globalThis.testCookies = undefined;
});

test("a screen waits ten seconds for the API and an action thirty, and each says what a person can do", async (t) => {
  const waits = [];
  t.mock.method(AbortSignal, "timeout", (milliseconds) => {
    waits.push(milliseconds);
    return AbortSignal.abort(new DOMException("The operation timed out.", "TimeoutError"));
  });
  // A screen changes nothing, so there is nothing to check before it is read again.
  await assert.rejects(apiGet("/ok", okSchema), {
    status: 0,
    code: "no_answer",
    message: "The server could not be reached. Try again in a moment.",
  });
  const { message } = await runAction("POST", "/done");
  assert.match(message, /Check whether the change was made/);
  assert.deepEqual(waits, [10_000, 30_000]);
});

test("without an address in the settings the API is asked on this machine", async (t) => {
  const address = process.env.LUXORA_API_URL;
  delete process.env.LUXORA_API_URL;
  const fetched = t.mock.method(globalThis, "fetch", async () => new Response('{"ok":true}'));
  try {
    assert.deepEqual(await apiGet("/ok", okSchema), { ok: true });
  } finally {
    process.env.LUXORA_API_URL = address;
  }
  assert.equal(fetched.mock.calls[0].arguments[0], "http://localhost:8080/ok");
});

test("an action reports its result instead of throwing", async () => {
  assert.deepEqual(await runAction("POST", "/done"), { ok: true });
  assert.deepEqual(await runAction("POST", "/invalid"), {
    ok: false,
    code: "invalid",
    message: "Check the form.",
    fields: { model: "Enter the model name." },
  });
});

test("an id cannot climb to another endpoint", async () => {
  const sent = requests.length;
  await assert.rejects(apiSend("POST", `/v1/users/${encodeURIComponent("..")}/role`), { status: 404 });
  assert.equal(requests.length, sent);
});

test("an unreachable API is a plain message without its address", async () => {
  const address = process.env.LUXORA_API_URL;
  process.env.LUXORA_API_URL = "http://127.0.0.1:1";
  const error = await apiGet("/ok", okSchema).catch((reason) => reason);
  process.env.LUXORA_API_URL = address;

  assert.ok(error instanceof ApiError);
  assert.equal(error.status, 0);
  assert.doesNotMatch(`${error.stack} ${error.cause}`, /127\.0\.0\.1/);
});
