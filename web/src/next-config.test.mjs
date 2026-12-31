// The settings of the web server that decide who may use it and where a visitor lands (next.config.mjs).

import { HOME } from "./lib/session.ts";
import assert from "node:assert/strict";
import { test } from "node:test";

// scripts/dev passes it when the installation is reached through a tunnel. It is read when the file is loaded.
process.env.LUXORA_DEV_ORIGIN = "lexora.example";
const { default: config } = await import("../next.config.mjs");

test("the site's own address leads to the first screen, and a browser does not remember that for good", async () => {
  assert.deepEqual(await config.redirects(), [
    { source: "/", destination: HOME, permanent: false },
    { source: "/dashboard", destination: HOME, permanent: false },
  ]);
});

test("one other name may send actions, and only the one that was passed", () => {
  assert.deepEqual(config.allowedDevOrigins, ["lexora.example"]);
  assert.deepEqual(config.experimental.serverActions.allowedOrigins, ["lexora.example"]);
});
