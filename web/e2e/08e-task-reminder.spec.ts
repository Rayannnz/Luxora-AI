import type { Page } from "@playwright/test";

import { auditRow, eventually, expect, firmDate, notice, printed, test } from "./support";

// Changes the copy: the custom reminder of one follow-up task is set, moved and removed again. While it is set, the
// daily report has a line for it. What stays are the three lines of the audit log. The task's reminder draft of today,
// which an earlier look of the monitor wrote, is left in Gmail all the time.

const TASK = "Follow up with seller attorney re: signed contract";
const TASKS = "/dashboard/tasks?view=pending&q=signed+contract";

const line = (page: Page) => page.getByRole("row").filter({ hasText: TASK }).first();
const dialog = (page: Page) => page.getByRole("dialog");

test.describe.configure({ mode: "serial" });

test("a reminder is set for a day from the calendar, and the monitor waits for it", async ({ page }) => {
  test.setTimeout(240_000);
  await page.goto(TASKS);
  await line(page)
    .getByRole("button", { name: `Set reminder for ${TASK}` })
    .click();
  await expect(dialog(page).getByText("one reminder, not a repeat", { exact: false })).toBeVisible();

  // Without a date nothing is saved, and the API's own answer about a past day stands at the field.
  await dialog(page).getByRole("button", { name: "Save reminder" }).click();
  await expect(dialog(page).getByText("Choose a date.")).toBeVisible();
  await dialog(page).getByLabel("Remind on").fill(firmDate(-1));
  await dialog(page).getByRole("button", { name: "Save reminder" }).click();
  await expect(dialog(page).getByText("Choose today or a later day.")).toBeVisible();

  await dialog(page).getByLabel("Remind on").fill(firmDate(3));
  await dialog(page).getByRole("button", { name: "Save reminder" }).click();
  await expect(notice(page, `Reminder set for ${printed(firmDate(3))}`)).toBeVisible();
  await expect(dialog(page)).toBeHidden();
  await expect(line(page)).toContainText(printed(firmDate(3)));
  await expect(line(page)).toContainText("Set by ");

  await eventually(page, "/dashboard/daily-report", 150_000, async () => {
    const waits = page.getByRole("row").filter({ hasText: "Waits for the custom reminder of" });
    await expect(waits).toContainText(`${printed(firmDate(3), false)}, set by `);
    await expect(waits).toContainText("Custom reminder");
    await expect(waits).toContainText(TASK);
  });
});

test("in N days fills in the date, counted from the firm's day", async ({ page }) => {
  await page.goto(TASKS);
  await line(page)
    .getByRole("button", { name: `Change reminder for ${TASK}` })
    .click();
  const date = dialog(page).getByLabel("Remind on");
  await expect(date).toHaveValue(firmDate(3));
  await dialog(page).getByLabel("Or in how many days").fill("10");
  await expect(date).toHaveValue(firmDate(10));
  // More than a year ahead is no day at all.
  await dialog(page).getByLabel("Or in how many days").fill("400");
  await expect(date).toHaveValue("");
  await dialog(page).getByLabel("Or in how many days").fill("10");
  await dialog(page).getByRole("button", { name: "Save reminder" }).click();
  await expect(notice(page, `Reminder set for ${printed(firmDate(10))}`)).toBeVisible();
  await expect(line(page)).toContainText(printed(firmDate(10)));

  // The matter's page shows the same task with the same reminder.
  await line(page).getByRole("link").first().click();
  await expect(page).toHaveURL(/\/dashboard\/matters\/\d+$/);
  await expect(line(page)).toContainText(printed(firmDate(10)));
});

test("the reminder is removed, and a task that Lexora does not follow never offers one", async ({ page }) => {
  await page.goto(TASKS);
  await line(page).getByRole("button", { name: "Remove", exact: true }).click();
  const question = page.getByRole("alertdialog");
  await expect(question).toContainText("The everyday reminders of this task go on from the next check.");
  await question.getByRole("button", { name: "Remove", exact: true }).click();
  await expect(notice(page, "Reminder removed")).toBeVisible();
  await expect(line(page).getByRole("button", { name: `Set reminder for ${TASK}` })).toBeVisible();

  await page.goto("/dashboard/tasks?q=closing+statement");
  const other = page.getByRole("row").filter({ hasText: "Prepare the closing statement" }).first();
  await expect(other).toBeVisible();
  await expect(other.getByRole("button")).toHaveCount(0);
});

test("the audit log has a line for each of the three changes", async ({ page }) => {
  for (const words of [
    `Set the custom reminder of the task “${TASK}” for ${printed(firmDate(3))}.`,
    `Moved the custom reminder of the task “${TASK}” from ${printed(firmDate(3))} to ${printed(firmDate(10))}.`,
    `Removed the custom reminder of the task “${TASK}” for ${printed(firmDate(10))}.`,
  ]) {
    await expect(await auditRow(page, words)).toHaveCount(1);
  }
});
