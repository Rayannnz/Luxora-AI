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
