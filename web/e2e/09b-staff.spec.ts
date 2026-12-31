import type { Page } from "@playwright/test";

import { expect, notice, patient, SCREENS, test } from "./support";

// Runs after the reset, as the very last file, because it cannot be undone in the copy: the copy signs everyone in as
// Alex Morgan, and Alex Morgan becomes a staff member here. The last administrator is then Riley Chen, whom nobody can
// sign in as. It also adds one bank closing file.
test.describe.configure({ mode: "serial" });

const ADMINISTRATORS = ["Connections", "Settings", "Users", "Audit log", "Failed jobs"];
const NO_ACCESS = (page: Page) => page.getByRole("heading", { level: 1, name: "Unauthorized Access" });

test("an administrator who becomes staff loses the administrators' screens at once, and an open page can do nothing", async ({
  page,
  context,
}) => {
  const open = patient(await context.newPage());
  await open.goto("/dashboard/connections");
  await expect(open.getByRole("button", { name: "Add mailbox" })).toBeVisible();

  await page.goto("/dashboard/users");
  // The screen lets nobody change their own role. In a firm Riley Chen would do it; nobody can sign in as them here.
  const own = page.getByRole("combobox", { name: "Role of Alex Morgan" });
  await expect(own).toBeDisabled();
  await own.evaluate((select: HTMLSelectElement) => {
    select.disabled = false;
  });
  await own.selectOption("Staff");
  await expect(NO_ACCESS(page)).toBeVisible();

  // The page from before still shows its buttons. The server refuses what they ask.
  await open.getByRole("button", { name: "Add mailbox" }).click();
  const dialog = open.getByRole("dialog", { name: "Add mailbox" });
  await dialog.getByRole("textbox", { name: "Name" }).fill("Added by staff");
  await dialog.getByRole("button", { name: "Add mailbox" }).click();
  await expect(notice(open, "Only an administrator can do this.")).toBeVisible();
  await page.goto("/dashboard/overview");
  await page.getByRole("button", { name: /^Mailbox: / }).click();
  await expect(page.getByRole("menuitemradio", { name: /^All mailboxes/ })).toBeVisible();
  await expect(page.getByRole("menuitemradio", { name: /Added by staff/ })).toHaveCount(0);
});

test("staff see the daily work, and neither menu nor search nor address leads to an administrator's screen", async ({
  page,
}) => {
  test.setTimeout(90_000);
  await page.goto("/dashboard/overview");
  const menu = page.getByRole("link");
  for (const [name, path] of SCREENS) {
    const theirs = !ADMINISTRATORS.includes(name);
    await expect(menu.filter({ hasText: new RegExp(`^${name}$`) }), name).toHaveCount(theirs ? 1 : 0);
    await page.goto(path);
    if (theirs) await expect(page.getByRole("heading", { level: 1 }), name).toHaveText(name);
    else await expect(NO_ACCESS(page), name).toBeVisible();
    await page.goto("/dashboard/overview");
  }

  await page.keyboard.press("Control+j");
  const search = page.getByPlaceholder("Search pages…");
  await search.fill("set");
  await expect(page.getByRole("option", { name: "Settings" })).toHaveCount(0);
  await search.fill("users");
  await expect(page.getByText("No results found.")).toBeVisible();
  await page.keyboard.press("Escape");

  await page.getByRole("button", { name: /^Mailbox: / }).click();
  await expect(page.getByRole("menuitemradio", { name: /^All mailboxes/ })).toBeVisible();
  await expect(page.getByRole("menuitem", { name: "Manage mailboxes" })).toHaveCount(0);
  await page.keyboard.press("Escape");
  await page.getByRole("button", { name: "Account menu" }).click();
  await expect(page.getByRole("menuitem", { name: /Alex Morgan/ })).toContainText(/staff/i);
});

test("staff do the daily work: a bank closing file, and a contact of the firm's lists", async ({ page }) => {
  await page.goto("/dashboard/bank-closing");
  await page.getByRole("button", { name: "New File" }).first().click();
  const dialog = page.getByRole("dialog", { name: "Create a new bank closing file" });
  await dialog.getByLabel("Received on *").fill("2026-12-08");
  await dialog.getByLabel("Property address *").fill("77 Pine Invented Road");
  await dialog.getByLabel("Client *").fill("Sasha Quill");
  await dialog.getByLabel("Lender *").fill("Third Example Bank");
  await dialog.getByRole("button", { name: "Create file" }).click();
  await expect(notice(page, "File created")).toBeVisible();
  await expect(page.getByRole("row").filter({ hasText: "77 Pine Invented Road" })).toContainText("Sasha Quill");

  await page.goto("/dashboard/new-client-leads");
  await page.getByRole("button", { name: "Add lead source" }).click();
  const lead = page.getByRole("dialog", { name: "Add lead source" });
  await lead.getByLabel("Name").fill("Open day list");
  await lead.getByLabel("Email address").fill("open-day@example.com");
  await lead.getByRole("button", { name: "Add lead source" }).click();
  await expect(notice(page, "Added Open day list")).toBeVisible();
});
