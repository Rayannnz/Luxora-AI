import { expect, tableWith, test } from "./support";

// Changes nothing in the copy: the chosen mailbox is kept in a cookie of the browser.
//
// The demo has three mailboxes. Only the Closings mailbox is connected, and it is the default mailbox, so all of
// the day's work is its work.

test("the mailbox switcher narrows the daily report and the review queue, and the choice stays", async ({ page }) => {
  await page.goto("/dashboard/daily-report");
  const main = page.getByRole("main");
  const choose = async (from: string, to: RegExp) => {
    await page.getByRole("button", { name: `Mailbox: ${from}` }).click();
    await page.getByRole("menuitemradio", { name: to }).click();
  };

  // Every mailbox at first, and each line says whose it is.
  await expect(main.getByText("All mailboxes", { exact: true })).toBeVisible();
  const reminders = tableWith(page, "Reminder day");
  const whose = main.getByRole("cell", { name: "Closings mailbox", exact: true });
  await expect(reminders.getByRole("columnheader", { name: "Mailbox", exact: true })).toBeVisible();
  await expect(whose.first()).toBeVisible();
  // How many lines the day has, in all its tables.
  const lines = () => main.getByRole("row").count();
  const everything = await lines();

  // An administrator can go on to the mailboxes themselves.
  await page.getByRole("button", { name: "Mailbox: All mailboxes" }).click();
  await expect(page.getByRole("menuitemradio", { name: "All mailboxes" })).toBeChecked();
  await expect(page.getByRole("menuitem", { name: "Manage mailboxes" })).toHaveAttribute(
    "href",
    "/dashboard/connections",
  );

  // A mailbox with no work of its own: nothing of the other mailbox is shown under its name.
  await page.getByRole("menuitemradio", { name: /^Bank Closings mailbox/ }).click();
  await expect(main.getByText("Mailbox: Bank Closings mailbox", { exact: true })).toBeVisible();
  await expect(reminders.getByRole("columnheader", { name: "Mailbox", exact: true })).toHaveCount(0);
  await expect(whose).toHaveCount(0);
  for (const column of ["Reminder day", "What they said", "How we know"]) {
    await expect(tableWith(page, column)).toContainText("None today.");
  }
  expect(await lines()).toBeLessThan(everything);
  await expect(main).toContainText("in the whole firm");

  // The choice stays on the next screen, and after the page is loaded again.
  await page.goto("/dashboard/review");
  await expect(main.getByText("Mailbox: Bank Closings mailbox", { exact: true })).toBeVisible();
  await expect(main.getByText("Nothing needs review.", { exact: true })).toBeVisible();
  await page.reload();
  await expect(main.getByText("Mailbox: Bank Closings mailbox", { exact: true })).toBeVisible();

  // The default mailbox has the day's work.
  await choose("Bank Closings mailbox", /^Closings mailbox/);
  await expect(main.getByText("Mailbox: Closings mailbox", { exact: true })).toBeVisible();
  await page.goto("/dashboard/daily-report");
  await expect(main.getByText("Mailbox: Closings mailbox", { exact: true })).toBeVisible();
  await expect(reminders.getByRole("columnheader", { name: "Mailbox", exact: true })).toHaveCount(0);
  await expect(tableWith(page, "What they said")).not.toContainText("None today.");
  await expect.poll(lines).toBe(everything);

  // Back to every mailbox.
  await choose("Closings mailbox", /^All mailboxes/);
  await expect(main.getByText("All mailboxes", { exact: true })).toBeVisible();
  await expect(reminders.getByRole("columnheader", { name: "Mailbox", exact: true })).toBeVisible();
  await page.goto("/dashboard/review");
  await expect(page.getByRole("columnheader", { name: "Mailbox", exact: true })).toBeVisible();
});
