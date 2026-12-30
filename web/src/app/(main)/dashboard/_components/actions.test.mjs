// The Server Actions: the request each one sends, what the person sees of the answer, and that a browser, which can
// call every one of them with any arguments, reaches nothing else through them.

import * as connections from "../connections/_components/actions.ts";
import {
  askForContext,
  decideConversations,
  startNewThread,
  takeOffMatter,
} from "../conversations/_components/actions.ts";
import { replayJob } from "../failed-jobs/_components/actions.ts";
import { decide } from "../review/_components/actions.ts";
import * as settings from "../settings/_components/actions.ts";
import { addUser, changeRole, removeUser, setMailboxes, setPassword } from "../users/_components/actions.ts";
import { changePassword } from "./sidebar/password-actions.ts";
import assert from "node:assert/strict";
import { readdirSync, readFileSync } from "node:fs";
import { createServer } from "node:http";
import { registerHooks } from "node:module";
import { after, before, beforeEach, test } from "node:test";

const src = new URL("../../../../", import.meta.url);

/** What the API answers, as [status, body], or "none" when it never does. */
let answer;
let requests;
const api = createServer(async (request, response) => {
  let body = "";
  for await (const chunk of request) body += chunk;
  requests.push([request.method, request.url, body && JSON.parse(body)]);
  if (answer === "none") return;
  response.writeHead(answer[0]).end(answer[1] && JSON.stringify(answer[1]));
});
before(async () => {
  await new Promise((resolve) => api.listen(0, "127.0.0.1", resolve));
  process.env.LUXORA_API_URL = `http://127.0.0.1:${api.address().port}`;
});
after(() => {
  api.closeAllConnections();
  api.close();
});
beforeEach(() => {
  answer = [204];
  requests = [];
});

test("each action sends the request that the API documents", async () => {
  const ai = {
    provider: "openai",
    endpoint: " https://ai.example.com/v1 ",
    model: "gpt-model",
    apiKey: " sk-test ",
    hasSavedKey: true,
    timeoutSeconds: 120,
    contextTokens: 16384,
    concurrentJobs: 2,
  };
  const { hasSavedKey: _, ...aiBody } = { ...ai, endpoint: "https://ai.example.com/v1", apiKey: "sk-test" };
  const hours = { timezone: "America/Chicago", opensAt: "08:00", closesAt: "18:00", days: ["mon", "fri"] };
  const format = { signOffLine: "Example Law", footer: "", followUpTaskRule: "follow up", reminderDays: 3 };
  const contract = new URL("../../backend/contract/settings.json", src);
  const { clio } = JSON.parse(readFileSync(contract, "utf8"));
  const user = { name: " Riley Chen ", email: " riley.chen@example.com ", role: "staff" };

  // The bodies are those of the comments in backend/internal/api/routes.go. The API refuses a body with any other key.
  const cases = [
    [
      () => decide("R-1", { action: "approve", draft: "Hi" }),
      "POST",
      "/v1/review-items/R-1/decision",
      { action: "approve", draft: "Hi" },
    ],
    [
      () => decide("R-2", { action: "match", candidateId: "cand-1" }),
      "POST",
      "/v1/review-items/R-2/decision",
      { action: "match", candidateId: "cand-1" },
    ],
    [
      () => decide("R-3", { action: "approve" }, "18e91b0000000007"),
      "POST",
      "/v1/review-items/R-3/decision",
      { action: "approve", seenMessageId: "18e91b0000000007" },
    ],
    // What the screen said about sending goes with an approval, and with nothing else.
    [
      () => decide("R-4", { action: "approve" }, "18e91b0000000007", true),
      "POST",
      "/v1/review-items/R-4/decision",
      { action: "approve", seenMessageId: "18e91b0000000007", sends: true },
    ],
    [
      () => decide("R-5", { action: "reject" }, "18e91b0000000007", true),
      "POST",
      "/v1/review-items/R-5/decision",
      { action: "reject", seenMessageId: "18e91b0000000007" },
    ],
    [
      () => decide("R-6", { action: "approve" }, "18e91b0000000007", "yes"),
      "POST",
      "/v1/review-items/R-6/decision",
      { action: "approve", seenMessageId: "18e91b0000000007" },
    ],
    [() => connections.disconnect("c-1"), "POST", "/v1/connections/c-1/disconnect", ""],
    [() => connections.addMailbox({ name: "Closings" }), "POST", "/v1/connections", { name: "Closings" }],
    [
      () => connections.renameMailbox("c-1", { name: "General" }),
      "PUT",
      "/v1/connections/c-1/name",
      { name: "General" },
    ],
    [() => connections.makeDefault("c-1"), "POST", "/v1/connections/c-1/make-default", ""],
    [
      () => connections.saveMatters("c-1", ["BANK CLOSING"]),
      "PUT",
      "/v1/connections/c-1/matters",
      { fields: ["BANK CLOSING"] },
    ],
    [
      () => connections.saveSending("c-1", "reminders", true),
      "PUT",
      "/v1/connections/c-1/sending",
      { reminders: true },
    ],
    [
      () => connections.saveSending("c/2", "answers", false),
      "PUT",
      "/v1/connections/c%2F2/sending",
      { answers: false },
    ],
    [() => connections.removeMailbox("c-1"), "DELETE", "/v1/connections/c-1", ""],
    [
      () => connections.createGmailLabel("closings@example.com", "Email Replies"),
      "POST",
      "/v1/gmail-labels",
      { mailbox: "closings@example.com", label: "Email Replies" },
    ],
    [() => settings.saveAiProvider(ai), "PUT", "/v1/settings/ai", aiBody],
    [() => settings.checkAiModel(ai), "POST", "/v1/settings/ai/check", aiBody],
    [() => settings.startEvaluation(), "POST", "/v1/settings/ai/evaluation", ""],
    [() => settings.resetData(), "POST", "/v1/settings/reset-data", ""],
    [() => settings.saveClioSettings(clio), "PUT", "/v1/settings/clio", clio],
    [() => settings.saveBusinessHours(hours), "PUT", "/v1/settings/business-hours", hours],
    [() => settings.saveEmailFormat(format), "PUT", "/v1/settings/email-format", format],
    [() => settings.saveInstructions("Be brief."), "POST", "/v1/instructions", { text: "Be brief." }],
    [() => settings.activateInstructions("v4"), "POST", "/v1/instructions/v4/activate", ""],
    [() => addUser(user), "POST", "/v1/users", { name: "Riley Chen", email: "riley.chen@example.com", role: "staff" }],
    [() => removeUser("u-1"), "DELETE", "/v1/users/u-1", ""],
    [() => changeRole("u-1", "administrator"), "PUT", "/v1/users/u-1/role", { role: "administrator" }],
    [
      () => setPassword("u/2", { password: "an invented one" }),
      "PUT",
      "/v1/users/u%2F2/password",
      { password: "an invented one" },
    ],
    [
      () => changePassword({ current: "the old one", password: "an invented one" }),
      "PUT",
      "/v1/me/password",
      { current: "the old one", password: "an invented one" },
    ],
    [() => setMailboxes("u-1", false, ["m-1"]), "PUT", "/v1/users/u-1/mailboxes", { all: false, mailboxes: ["m-1"] }],
    // Every mailbox means no list: a list left on the screen is not sent along.
    [() => setMailboxes("u/2", true, ["m-1"]), "PUT", "/v1/users/u%2F2/mailboxes", { all: true, mailboxes: [] }],
    [
      () => decideConversations("m-1", "keep_separate"),
      "POST",
      "/v1/conversations/m-1/decision",
      { action: "keep_separate" },
    ],
    [
      () => takeOffMatter("m/2", ["t-1", "t-2"]),
      "POST",
      "/v1/conversations/m%2F2/decision",
      { action: "not_related", conversations: ["t-1", "t-2"] },
    ],
    [() => askForContext("m/2", ["t-1"]), "POST", "/v1/conversations/m%2F2/context", { conversations: ["t-1"] }],
    // What a browser adds to the form is not sent along, and the text goes as the person wrote it.
    [
      () =>
        startNewThread("m-1", ["t-1", "t-2"], {
          to: ["dana@pike-law.example"],
          mailboxId: "box-1",
          subject: " One conversation ",
          text: "Dear all,\n\nPlease write here.",
          bcc: ["stranger@elsewhere.example"],
        }),
      "POST",
      "/v1/conversations/m-1/new-thread",
      {
        conversations: ["t-1", "t-2"],
        cc: [],
        to: ["dana@pike-law.example"],
        mailboxId: "box-1",
        subject: "One conversation",
        text: "Dear all,\n\nPlease write here.",
      },
    ],
    [() => replayJob("J-7"), "POST", "/v1/failed-jobs/J-7/replay", ""],
  ];
  for (const [act, method, path, body] of cases) {
    requests = [];
    assert.deepEqual(await act(), { ok: true }, path);
    assert.deepEqual(requests, [[method, path, body]]);
  }
});

test("switching automatic sending sends the one switch and nothing else that a browser adds", async () => {
  await connections.saveSending("c-1", "answers", true, "/v1/users/u-1", "DELETE");
  assert.deepEqual(requests, [["PUT", "/v1/connections/c-1/sending", { answers: true }]]);

  // A name that is no switch, or a value that is no clear on or off, is refused before anything reaches the API.
  requests = [];
  for (const [name, on] of [
    ["firmId", true],
    ["__proto__", true],
    [{ reminders: true, answers: true }, true],
    ["answers", "true"],
    ["reminders", 1],
    ["reminders", undefined],
  ]) {
    const result = await connections.saveSending("c-1", name, on);
    assert.deepEqual([result.ok, result.code], [false, "invalid"]);
  }
  assert.deepEqual(requests, []);
});

test("a key typed before switching to the local model does not leave the web app", async () => {
  await settings.saveAiProvider({
    provider: "local",
    endpoint: "http://ollama:11434/v1",
    model: "a-model",
    apiKey: "sk-typed-before",
    hasSavedKey: false,
    timeoutSeconds: 120,
    contextTokens: 16384,
    concurrentJobs: 1,
  });
  assert.equal(requests[0][2].apiKey, "");
});

test("the models of a provider are asked with the three values the API reads, and a refusal is one sentence", async () => {
  const models = JSON.parse(readFileSync(new URL("../../backend/contract/ai-models.json", src), "utf8"));
  answer = [200, models];
  const form = { provider: "openrouter", endpoint: "", apiKey: "sk-test", model: "typed", timeoutSeconds: 120 };
  assert.deepEqual(await settings.listAiModels(form), { ok: true, ...models });
  // A key typed before switching to the local model does not leave the web app here either.
  await settings.listAiModels({ ...form, provider: "local", endpoint: "http://ollama:11434/v1" });
  assert.deepEqual(requests, [
    ["POST", "/v1/settings/ai/models", { provider: "openrouter", endpoint: "", apiKey: "sk-test" }],
    ["POST", "/v1/settings/ai/models", { provider: "local", endpoint: "http://ollama:11434/v1", apiKey: "" }],
  ]);

  // The picker has no fields: what the API says about the key is the message.
  const invalid = {
    code: "invalid",
    message: "Some fields need to be corrected.",
    fields: { apiKey: "Paste the key." },
  };
  answer = [422, { error: invalid }];
  assert.deepEqual(await settings.listAiModels(form), { ok: false, message: "Paste the key." });
  answer = [409, { error: { code: "no_model_list", message: "This provider gave no list of models." } }];
  assert.deepEqual(await settings.listAiModels(form), { ok: false, message: "This provider gave no list of models." });
  // An answer of another shape is not shown as a list.
  answer = [200, { models: [{ id: 7 }] }];
  assert.equal((await settings.listAiModels(form)).ok, false);

  // A refused check names the field, as a refused save does.
  answer = [422, { error: invalid }];
  const ai = { ...form, model: "m", hasSavedKey: false, contextTokens: 16384, concurrentJobs: 1 };
  assert.deepEqual(await settings.checkAiModel(ai), { ok: false, ...invalid });
});

test("a refused action says what the API said, and refreshes the screen only when it is out of date", async () => {
  let refreshed = 0;
  // `runAction` of a second copy of the module, whose refresh can be counted.
  const hook = registerHooks({
    resolve(specifier, context, nextResolve) {
      if (specifier !== "next/cache" || !context.parentURL?.includes("?counted")) {
        return nextResolve(specifier, context);
      }
      return { url: "data:text/javascript,export const refresh = () => globalThis.onRefresh();", shortCircuit: true };
    },
  });
  globalThis.onRefresh = () => {
    refreshed += 1;
  };
  const { runAction } = await import("../../../../lib/api.ts?counted");
  hook.deregister();

  const refused = [
    [409, "already_decided", 1], // someone else was first
    [404, "not_found", 1],
    [422, "invalid", 0], // what was typed must stay
    [401, "not_signed_in", 0],
    [503, "provider_unavailable", 0],
  ];
  for (const [status, code, times] of refused) {
    refreshed = 0;
    answer = [status, { error: { code, message: `The API's sentence for ${code}.` } }];
    const result = await runAction("POST", "/v1/anything");
    assert.deepEqual(result, { ok: false, code, message: `The API's sentence for ${code}.`, fields: {} });
    assert.equal(refreshed, times, code);
  }
  answer = [204];
  refreshed = 0;
  assert.deepEqual(await runAction("POST", "/v1/anything"), { ok: true });
  assert.equal(refreshed, 1);
});

test("an action that got no answer tells the person to check before trying again", async (t) => {
  const waits = [];
  const timeout = AbortSignal.timeout.bind(AbortSignal);
  t.mock.method(AbortSignal, "timeout", (milliseconds) => {
    waits.push(milliseconds);
    return timeout(100);
  });
  answer = "none";
  const result = await replayJob("J-7");
  assert.equal(result.code, "no_answer");
  // The change may have been made: "try again" alone would have it made twice.
  assert.match(result.message, /Check whether the change was made/);
  assert.equal(waits.length, 1);

  // Nothing was sent at all, so there is nothing to check.
  const address = process.env.LUXORA_API_URL;
  process.env.LUXORA_API_URL = "http://127.0.0.1:1";
  const unsent = await replayJob("J-7");
  process.env.LUXORA_API_URL = address;
  assert.equal(unsent.code, "unreachable");
  assert.doesNotMatch(unsent.message, /Check whether/);
});

test("the development server does not write what a Server Action was given into its log", async () => {
  // It would otherwise log each call with its arguments, and this installation runs the development server:
  // a password set on the Users screen stood in .dev/web.log in clear (found on 30 December 2026).
  const { default: config } = await import("../../../../../next.config.mjs");
  assert.equal(config.logging?.serverFunctions, false);
});

test("no Server Action lets a browser choose an API path or a cookie", async () => {
  // Fonts exist only in a build. server-actions.ts needs their names, not the fonts.
  registerHooks({
    resolve(specifier, context, nextResolve) {
      if (specifier === "@/lib/fonts/registry") {
        return { url: "data:text/javascript,export const fontKeys = ['geist'];", shortCircuit: true };
      }
      if (specifier === "next/headers" && context.parentURL?.includes("/src/server/")) {
        const source = "export const cookies = async () => globalThis.browserCookies;";
        return { url: `data:text/javascript,${encodeURIComponent(source)}`, shortCircuit: true };
      }
      return nextResolve(specifier, context);
    },
  });
  const cookiesSet = [];
  globalThis.browserCookies = {
    get: (name) => ({ name, value: "the-session-token" }),
    set: (name) => cookiesSet.push(name),
    delete: (name) => cookiesSet.push(name),
  };

  // Every module that a browser can call, now and later.
  const modules = readdirSync(src, { recursive: true })
    .filter((name) => /\.tsx?$/.test(name))
    .map((name) => new URL(encodeURI(name.replaceAll("\\", "/")), src))
    .filter((url) => /^\s*["']use server["']/m.test(readFileSync(url, "utf8")));
  assert.ok(modules.length >= 6);

  const routes = readFileSync(new URL("../../backend/internal/api/routes.go", src), "utf8");
  const patterns = [...routes.matchAll(/\{pattern: "(\w+) (\S+)"/g)].map(([, method, path]) => ({
    route: `${method} ${path}`,
    matches: new RegExp(`^${method} ${path.replaceAll(/\{\w+\}/g, "[^/?#]+")}$`),
  }));
  const names = ["../../users/u-1", "/v1/users", "x?role=staff", "a#b", "..", "%2e%2e", "http://evil.example/"];
  names.push("__Host-luxora_session", "luxora_session", "luxora_connect", "__proto__", "constructor");

  // An action that takes a path would reach more than one endpoint with these, and none may.
  const paths = ["/v1/sign-out", "/v1/instructions", "/v1/settings/ai", "/v1/settings/clio", "/v1/users/a"];
  paths.push("/v1/connections/a");
  const attempts = [
    ...[...names, ...paths].map((name) => [name, name]),
    ...paths.flatMap((path) => ["POST", "PUT", "DELETE"].map((method) => [method, path])),
  ];

  let called = 0;
  for (const url of modules) {
    for (const [name, act] of Object.entries(await import(url.href))) {
      const reached = new Set();
      for (const hostile of attempts) {
        requests = [];
        // What a refusal looks like does not matter here, only what was sent and what came back.
        const result = await act(...hostile).catch(() => undefined);
        called += 1;
        assert.doesNotMatch(JSON.stringify([result]), /the-session-token/, name);
        for (const [method, path] of requests) {
          const route = patterns.find(({ matches }) => matches.test(`${method} ${path}`));
          assert.ok(route, `${name} sent ${method} ${path}`);
          reached.add(route.route);
        }
      }
      assert.ok(reached.size <= 1, `${name} reached ${[...reached].join(" and ")}`);
    }
  }
  assert.ok(called > 200);
  assert.deepEqual(cookiesSet, []);
});

test("the message of each field a form got wrong is put on that field", async () => {
  // The two hooks without React: one that runs the transition at once, and toasts that are written down.
  registerHooks({
    resolve(specifier, context, nextResolve) {
      const stubs = {
        react: "export const useTransition = () => [false, (run) => { globalThis.transition = run(); }];",
        sonner:
          "const say = (kind) => (text) => globalThis.toasts.push([kind, text]);" +
          "export const toast = { success: say('success'), error: say('error') };",
      };
      if (!context.parentURL?.endsWith("/use-action.ts") || !(specifier in stubs))
        return nextResolve(specifier, context);
      return { url: `data:text/javascript,${encodeURIComponent(stubs[specifier])}`, shortCircuit: true };
    },
  });
  const { useSave } = await import("../settings/_components/use-save.ts");
  const save = async (action) => {
    const errors = {};
    let saved = false;
    globalThis.toasts = [];
    const form = {
      setError: (name, { message }) => {
        errors[name] = message;
      },
    };
    useSave(form).save(action, "Saved", () => {
      saved = true;
    });
    await globalThis.transition;
    return { errors, saved, toasts: globalThis.toasts };
  };

  const fields = { apiKey: "A cloud provider needs a key.", model: "Enter the model name." };
  answer = [422, { error: { code: "invalid", message: "Some fields need to be corrected.", fields } }];
  assert.deepEqual(await save(() => settings.saveInstructions("x")), {
    errors: fields,
    saved: false,
    toasts: [["error", "Some fields need to be corrected."]],
  });

  answer = [204];
  assert.deepEqual(await save(() => settings.saveInstructions("x")), {
    errors: {},
    saved: true,
    toasts: [["success", "Saved"]],
  });

  // The web app itself cannot be reached, so the action never ran. It must not look saved.
  const lost = await save(() => Promise.reject(new TypeError("Failed to fetch")));
  assert.equal(lost.saved, false);
  assert.deepEqual(lost.toasts, [["error", "The server could not be reached. Reload the page and try again."]]);
});
