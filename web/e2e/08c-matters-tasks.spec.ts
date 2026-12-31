import type { Page } from "@playwright/test";

import { clioTasks, expect, firmDate, printed, test } from "./support";

// The Matters and Tasks screens, which read the stand-in Clio. Changes nothing.

const row = (page: Page, text: string) => page.getByRole("row").filter({ hasText: text });
const headings = (page: Page) => page.getByRole("columnheader");

async function search(page: Page, text: string) {
  await page.getByRole("searchbox").fill(text);
  await page.getByRole("button", { name: "Search", exact: true }).click();
}

test("the matters are listed as Clio has them, and the search and the status ask Clio", async ({ page }) => {
  await page.goto("/dashboard/matters");
  await expect(page.getByRole("heading", { level: 1 })).toHaveText("Matters");
  const harlow = row(page, "Harlow purchase").first();
  await expect(harlow).toContainText("Open");

  const link = harlow.getByRole("link", { name: /^Open in Clio/ });
  await expect(link).toHaveAttribute("target", "_blank");
  await expect(link).toHaveAttribute("href", /\/nc\/#\/matters\/\d+$/);

  await search(page, "Okafor");
  await expect(page).toHaveURL(/[?&]q=Okafor/);
  await expect(row(page, "Okafor sale").first()).toBeVisible();
  await expect(row(page, "Harlow purchase")).toHaveCount(0);

  const statuses = page.getByRole("navigation", { name: "Status" });
  await statuses.getByRole("link", { name: "Closed", exact: true }).click();
  await expect(page).toHaveURL(/status=closed/);
  await expect(statuses.getByRole("link", { name: "Closed", exact: true })).toHaveAttribute("aria-current", "page");
  await expect(page.getByText("Clio has no matter like this.")).toBeVisible();
});

test("the matters are sorted by a column's heading, in both directions", async ({ page }) => {
  await page.goto("/dashboard/matters");
  const number = headings(page).filter({ hasText: "Number" });
  await number.getByRole("link").click();
  await expect(page).toHaveURL(/sort=number/);
  await expect(number).toHaveAttribute("aria-sort", "ascending");
  await number.getByRole("link").click();
  await expect(page).toHaveURL(/sort=-number/);
  await expect(number).toHaveAttribute("aria-sort", "descending");
});

test("a matter's page shows its fields, its contacts and its tasks", async ({ page }) => {
  await page.goto("/dashboard/matters?q=Harlow");
  await row(page, "Harlow purchase").first().getByRole("link").first().click();
  await expect(page).toHaveURL(/\/dashboard\/matters\/\d+$/);
  await expect(page.getByRole("heading", { level: 1 })).toContainText("Harlow purchase");
  await expect(page.getByText("LAW FIRM TELEPHONE", { exact: true })).toBeVisible();
  await expect(page.getByRole("listitem").filter({ hasText: "Dana Reyes" })).toContainText("Seller Attorney");
  await expect(row(page, "Follow up with seller attorney re: signed contract")).toHaveCount(1);
  await expect(page.getByRole("link", { name: /^Open in Clio/ })).toBeVisible();
});

test("an unknown matter is a real 404", async ({ page, consoleErrors }) => {
  for (const id of ["999999999", "nonsense"]) {
    const answer = await page.goto(`/dashboard/matters/${id}`);
    expect(answer?.status(), id).toBe(404);
  }
  // The browser itself reports each page that was not found.
  expect(consoleErrors.every((error) => error.includes("404"))).toBe(true);
  consoleErrors.length = 0;
});

test("the tasks show Clio's status as Clio sends it, and what Lexora did beside it", async ({ page }) => {
  // The matter is marked dead in Clio, so Lexora leaves its task out. Clio still calls the task pending.
  const task = "Follow up with buyer attorney re: deposit receipt";
  const inClio = clioTasks().find(({ name, due_at }) => name === task && due_at <= firmDate());
  expect(inClio?.status).toBe("pending");

  await page.goto(`/dashboard/tasks?q=${encodeURIComponent("deposit receipt")}`);
  await expect(page.getByRole("heading", { level: 1 })).toHaveText("Tasks");
  for (const name of ["Clio status", "What Lexora did"]) {
    await expect(page.getByRole("columnheader", { name, exact: true })).toBeVisible();
  }
  const line = row(page, task).first();
  await expect(line.getByText("pending", { exact: true })).toBeVisible();
  await expect(line).toContainText("Skipped: the matter's DEAD field is Yes.");
  await expect(line).toContainText("Jordan Lee");

  // Left out by Lexora is not completed.
  const views = page.getByRole("navigation", { name: "Tasks to show" });
  await views.getByRole("link", { name: "Completed", exact: true }).click();
  await expect(page).toHaveURL(/view=completed/);
  await expect(page.getByText("Clio has no task like this.")).toBeVisible();
});

test("the overdue view holds what was due before today in New York, and nothing due today", async ({ page }) => {
  await page.goto("/dashboard/tasks?view=overdue");
  const late = row(page, "Follow up with buyer attorney re: contract rider").first();
  await expect(late).toContainText(printed(firmDate(-1)));
  await expect(late.getByText("Overdue", { exact: true })).toBeVisible();
  await expect(row(page, "Follow up with seller attorney re: signed contract")).toHaveCount(0);

  await page.goto("/dashboard/tasks?view=pending&q=signed+contract");
  const today = row(page, "Follow up with seller attorney re: signed contract").first();
  await expect(today).toContainText(printed(firmDate()));
  await expect(today.getByText("Overdue", { exact: true })).toHaveCount(0);
});

test("a hand-written address outside the lists shows the usual one", async ({ page }) => {
  await page.goto("/dashboard/tasks?view=skipped&page=0");
  await expect(page.getByRole("link", { name: "All", exact: true })).toHaveAttribute("aria-current", "page");
  await expect(page.getByText("Page 1", { exact: true })).toBeVisible();
});
