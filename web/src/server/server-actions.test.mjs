// The preferences of the layout: each is a cookie, and a cookie is whatever a browser sends.

import assert from "node:assert/strict";
import { registerHooks } from "node:module";
import { beforeEach, test } from "node:test";

// Fonts exist only in a build. The preferences need their names, not the fonts.
registerHooks({
  resolve(specifier, context, nextResolve) {
    if (specifier !== "@/lib/fonts/registry") return nextResolve(specifier, context);
    return { url: "data:text/javascript,export const fontKeys = ['inter', 'geist'];", shortCircuit: true };
  },
});
const { getPreference, setValueToCookie } = await import("./server-actions.ts");

let sent;
let written;
beforeEach(() => {
  sent = {};
  written = [];
  globalThis.testCookieStore = {
    get: (name) => (Object.hasOwn(sent, name) ? { name, value: sent[name] } : undefined),
    set: (...cookie) => written.push(cookie),
  };
});

test("a preference comes from its cookie, and is the usual one when the cookie is missing or says something else", async () => {
  sent = { theme_mode: "dark", sidebar_variant: " inset ", font: "geist" };
  assert.deepEqual(await Promise.all(["theme_mode", "sidebar_variant", "font"].map(getPreference)), [
    "dark",
    "inset",
    "geist",
  ]);
  // The value stands in an attribute of the page's first element, so only a known word may get there.
  for (const value of ["", "  ", "purple", '"><script>', "DARK", "constructor"]) {
    sent = { theme_mode: value, sidebar_collapsible: value, theme_preset: value };
    assert.equal(await getPreference("theme_mode"), "light", value);
    assert.equal(await getPreference("sidebar_collapsible"), "icon", value);
    assert.equal(await getPreference("theme_preset"), "default", value);
  }
  sent = {};
  assert.equal(await getPreference("navbar_style"), "sticky");
  assert.equal(await getPreference("content_layout"), "centered");
});

test("a preference is kept for a week, and no other cookie can be written", async () => {
  await setValueToCookie("theme_mode", "dark");
  await setValueToCookie("font", "geist", { path: "/dashboard", maxAge: 60 });
  assert.deepEqual(written, [
    ["theme_mode", "dark", { path: "/", maxAge: 604800 }],
    ["font", "geist", { path: "/dashboard", maxAge: 60 }],
  ]);
  written = [];
  for (const name of ["luxora_session", "__Host-luxora_session", "mailbox", "toString", ""]) {
    await setValueToCookie(name, "x");
  }
  assert.deepEqual(written, []);
});
