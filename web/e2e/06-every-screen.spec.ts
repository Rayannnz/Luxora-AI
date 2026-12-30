import type { Page } from "@playwright/test";

import { auditRow, card, expect, SCREENS, test } from "./support";

// Changes nothing. The last file, because the audit log then has more than one page and the demo's alert has come.

/** The page itself, without the bar above it. */
const content = (page: Page) => page.locator("main > header ~ div");

for (const [name, path] of SCREENS) {
  test(`${name}: the navigation leads there, and every control has a name`, async ({ page }) => {
    await page.goto(path === "/dashboard/review" ? "/dashboard/users" : "/dashboard/review");
    await page.getByRole("link", { name, exact: true }).click();
    await expect(page).toHaveURL(new RegExp(`${path}$`));
    await expect(page.getByRole("heading", { level: 1 })).toHaveText(name);
    await expect(page).toHaveTitle(`${name} · Lexora AI`);

    // Settings has six screens in one.
    const tabs = await content(page).getByRole("tab").all();
    for (const tab of tabs.length > 0 ? tabs : [null]) {
      await tab?.click();
      for (const role of [
        "button",
        "link",
        "textbox",
        "searchbox",
        "combobox",
        "spinbutton",
        "checkbox",
        "radio",
        "switch",
      ] as const) {
        await expect(content(page).getByRole(role, { name: /^$/ }), `${role} without a name`).toHaveCount(0);
      }
    }
  });
}

test("every button in the bar above the page has a name", async ({ page }) => {
  await page.goto("/dashboard/review");
  await expect(page.getByRole("heading", { level: 1 })).toBeVisible();
  await expect(page.getByRole("button", { name: /^$/ })).toHaveCount(0);
});

test("the account menu in the bar above the page opens from the keyboard", async ({ page }) => {
  await page.goto("/dashboard/review");
  await expect(page.getByRole("heading", { level: 1 })).toBeVisible();
  await page.getByRole("button", { name: /Current theme/ }).focus();
  await page.keyboard.press("Tab");
  await page.keyboard.press("Enter");
  await expect(page.getByRole("menuitem", { name: "Log out" })).toBeVisible();
});

test("an item is found and a question is answered with the keyboard alone", async ({ page }) => {
  await page.goto("/dashboard/daily-report");
  await expect(page.getByRole("heading", { level: 1 })).toBeVisible();
  await page.keyboard.press("Control+j");
  await expect(page.getByPlaceholder("Search pages…")).toBeFocused();
  await page.keyboard.type("connect");
  await expect(page.getByRole("option")).toHaveText(["Connections"]);
  await page.keyboard.press("Enter");
  await expect(page.getByRole("heading", { level: 1, name: "Connections" })).toBeVisible();

  const disconnect = card(page, "Clio Manage").getByRole("button", { name: "Disconnect" });
  await disconnect.focus();
  await page.keyboard.press("Enter");
  const question = page.getByRole("alertdialog", { name: "Disconnect Clio Manage?" });
  // The safe answer has the focus, Escape is "no", and the focus goes back to where it was.
  await expect(question.getByRole("button", { name: "Cancel" })).toBeFocused();
  await page.keyboard.press("Escape");
  await expect(question).toBeHidden();
  await expect(disconnect).toBeFocused();

  await page.goto("/dashboard/settings");
  await page.getByRole("tab", { name: "AI provider" }).focus();
  await page.keyboard.press("ArrowRight");
  await expect(page.getByRole("tabpanel", { name: "Business hours" })).toBeVisible();
});

test("the audit log is newest first, in New York time, and has pages", async ({ page }) => {
  await page.goto("/dashboard/audit-log");
  const times = page.getByRole("table").locator("time");
  await expect(times).toHaveCount(10);
  const read = () => times.evaluateAll((all) => all.map((time) => time.getAttribute("datetime") ?? ""));
  const first = await read();
  expect(first).toEqual([...first].sort().reverse());
  // The browser of these tests is ten hours ahead of New York.
  const inNewYork = new Date(first[0]).toLocaleTimeString("en-US", { timeZone: "America/New_York" });
  await expect(times.first()).toContainText(inNewYork);

  await expect(page.getByRole("button", { name: "Previous" })).toBeDisabled();
  await page.getByRole("button", { name: "Next" }).click();
  await expect(page.getByText(/^Page 2 of \d+$/)).toBeVisible();
  const second = await read();
  expect(second[0] <= first[9]).toBe(true);
  expect(second).not.toEqual(first);
});

test("the audit log has the demo's alert: the Bank Closings mailbox needs reconnecting", async ({ page }) => {
  // It comes five minutes after the start, which may be later than now when this file runs alone.
  test.setTimeout(420_000);
  await expect(async () => {
    const alert = (await auditRow(page, "Bank Closings mailbox")).filter({ hasText: /reconnect/i });
    // Once per condition and day.
    await expect(alert).toHaveCount(1, { timeout: 2_000 });
    await expect(alert).toContainText("System");
  }).toPass({ timeout: 400_000, intervals: [5_000] });
});

test("Failed jobs says that there are none", async ({ page }) => {
  await page.goto("/dashboard/failed-jobs");
  await expect(page.getByRole("cell", { name: "No failed jobs." })).toBeVisible();
});

for (const path of [
  "/dashboard/no-such-screen",
  "/no-such-page",
  "/dashboard/review/R-999999",
  "/dashboard/review/x",
]) {
  test(`${path} is a "not found" page with a way back`, async ({ page, consoleErrors }) => {
    const answer = await page.goto(path);
    expect(answer?.status()).toBe(404);
    await expect(page.getByRole("heading", { level: 1, name: "Page not found." })).toBeVisible();
    await page.getByRole("link", { name: "Go back home" }).click();
    await expect(page.getByRole("heading", { level: 1, name: "Daily report" })).toBeVisible();
    // The browser itself reports the 404 of the page, and nothing else went wrong.
    expect(consoleErrors.splice(0)).toEqual([expect.stringContaining("404")]);
  });
}

test("logging out leads to the sign-in page, where the demo has no Google to go to", async ({ page }) => {
  await page.goto("/dashboard/daily-report");
  await page.getByRole("button", { name: /alex\.morgan@example\.com/ }).click();
  await page.getByRole("menuitem", { name: "Log out" }).click();
  await expect(page).toHaveURL(/\/auth\/sign-in/);
  await expect(page.getByRole("heading", { level: 1, name: "Sign in" })).toBeVisible();

  await page.getByRole("button", { name: /Sign in with Google/ }).click();
  await expect(page.getByRole("main").getByRole("alert")).toContainText("This is not set up on this installation yet.");
  await expect(page).toHaveURL(/127\.0\.0\.1:\d+\/auth\/sign-in/);
});

test("the sign-in page takes an email address and a password, and keeps both out of the address", async ({ page }) => {
  await page.goto("/auth/sign-in");
  const password = page.getByLabel("Password", { exact: true });
  await page.getByLabel("Email").fill("alex.morgan@example.com");
  await password.fill("an invented password");
  await expect(password).toHaveAttribute("type", "password");
  await page.getByRole("button", { name: "Show the password" }).click();
  await expect(password).toHaveAttribute("type", "text");
  await page.getByRole("button", { name: "Hide the password" }).click();
  await expect(password).toHaveAttribute("type", "password");

  await page.getByRole("button", { name: "Sign in", exact: true }).click();
  // The copy signs everyone in as its administrator, so it has no sign-in that could accept or refuse a password.
  await expect(page.getByRole("main").getByRole("alert")).toContainText("This is not set up on this installation yet.");
  expect(page.url()).not.toContain("invented");
  expect(page.url()).not.toContain("alex.morgan");
});

test("the sign-in page explains a refusal, and never shows text from a link", async ({ page }) => {
  const problem = page.getByRole("main").getByRole("alert");
  await page.goto("/auth/sign-in?problem=not_allowed");
  await expect(problem).toHaveText(
    "This Google account has no access. Ask an administrator of your firm to add its address.",
  );
  await page.goto("/auth/sign-in?problem=Call%20555-0100%20to%20unlock");
  await expect(problem).toHaveText("Something went wrong. Try again in a moment.");
});

test("the page for a screen that staff may not open leads back to the report", async ({ page }) => {
  await page.goto("/unauthorized");
  await expect(page.getByRole("heading", { level: 1, name: "Unauthorized Access" })).toBeVisible();
  await page.getByRole("link", { name: "Go to Homepage" }).click();
  await expect(page.getByRole("heading", { level: 1, name: "Daily report" })).toBeVisible();
});

test("without sign-in the app answers only at this machine's own name", async ({ request }) => {
  // As a website does that points its own name at this machine.
  const answer = await request.get("/dashboard/daily-report", { headers: { Host: "firm-files.example" } });
  expect(answer.status()).toBe(403);
  expect(await answer.text()).not.toContain("Harlow");
});
