import { defineConfig } from "@playwright/test";

// The browser tests in e2e/ drive the real screens against a throwaway copy of the demo, which
// e2e/stack starts at this address. They use the Chrome that is installed on the machine, so no
// browser is downloaded.
export default defineConfig({
  testDir: "./e2e",
  outputDir: "./e2e/.results",
  // One demo, one firm, one day: the tests share its data, so they run one after another.
  fullyParallel: false,
  workers: 1,
  retries: 0,
  forbidOnly: true,
  reporter: [["list"]],
  timeout: 30_000,
  use: {
    baseURL: process.env.LUXORA_E2E_URL ?? "http://127.0.0.1:3199",
    channel: "chrome",
    trace: "retain-on-failure",
  },
});
