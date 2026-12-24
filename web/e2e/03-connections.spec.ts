import { auditRow, card, expect, notice, test } from "./support";

// Changes the copy: the General mailbox gets another name. Nothing here can change an account, because the demo's Gmail
// and Clio are stand-ins (DECISIONS.md 12.2).
const CONNECTIONS = "/dashboard/connections";
const STAND_IN = /This installation uses a stand-in for this service, so there is no account to connect\./;

test("each connection shows its account, its state and what it may do", async ({ page }) => {
  await page.goto(CONNECTIONS);

  const closings = card(page, "Closings mailbox");
  await expect(closings).toContainText("closings@example.com");
  await expect(closings.getByText("Connected", { exact: true })).toBeVisible();
  await expect(closings.getByText("Sends reminders", { exact: true })).toBeVisible();
  await expect(closings.getByRole("listitem")).toHaveText([
    "Read messages and threads",
    "Create and update drafts",
    "Apply labels",
  ]);

  const bank = card(page, "Bank Closings mailbox");
  await expect(bank.getByText("Needs reconnecting", { exact: true })).toBeVisible();
  await expect(bank).toContainText("Google stopped accepting the saved access");
  await expect(card(page, "General mailbox").getByText("Not connected", { exact: true })).toBeVisible();
  await expect(card(page, "Clio Manage").getByText("Connected", { exact: true })).toBeVisible();

  // Reminders come from one mailbox, and only a connected one may be chosen for them.
  await expect(page.getByText("Sends reminders", { exact: true })).toHaveCount(1);
  await expect(page.getByRole("button", { name: "Send reminders from here" })).toHaveCount(0);

  // Both labels exist, so there is none to create.
  const labels = card(page, "Labels for drafts and sent email").getByRole("listitem");
  await expect(labels).toHaveCount(2);
  await expect(labels.filter({ hasText: "Task Draft (Clio)" })).toContainText(/closings@example\.com.*Found/);
  await expect(labels.filter({ hasText: "Email Replies" })).toContainText(/closings@example\.com.*Found/);
  await expect(page.getByRole("button", { name: "Create label" })).toHaveCount(0);
});

for (const [action, name, state] of [
  ["Connect", "General mailbox", "Not connected"],
  ["Reconnect", "Bank Closings mailbox", "Needs reconnecting"],
]) {
  test(`${action} says that the service is a stand-in and changes nothing`, async ({ page }) => {
    await page.goto(CONNECTIONS);
    await page.getByRole("button", { name: `${action} ${name}`, exact: true }).click();

    await expect(page.getByRole("alert").filter({ hasText: STAND_IN })).toBeVisible();
    await expect(page).toHaveURL(/127\.0\.0\.1:\d+\/dashboard\/connections/);
    await page.goto(CONNECTIONS);
    await expect(card(page, name).getByText(state, { exact: true })).toBeVisible();
  });
}

for (const name of ["Closings mailbox", "Clio Manage"]) {
  test(`Disconnect asks first, and then says that ${name} is a stand-in and changes nothing`, async ({ page }) => {
    await page.goto(CONNECTIONS);
    const connection = card(page, name);
    await connection.getByRole("button", { name: "Disconnect" }).click();
    const question = page.getByRole("alertdialog", { name: `Disconnect ${name}?` });
    await expect(question).toContainText("The system stops reading this account");
    await question.getByRole("button", { name: "Disconnect" }).click();

    await expect(page.getByRole("region", { name: /Notifications/ })).toContainText(/stand-in/);
    await page.reload();
    await expect(connection.getByText("Connected", { exact: true })).toBeVisible();
    await expect(connection.getByRole("button", { name: "Disconnect" })).toBeVisible();
  });
}

test("a mailbox is renamed, but not to nothing and not to another mailbox's name", async ({ page }) => {
  await page.goto(CONNECTIONS);
  await page.getByRole("button", { name: "Rename General mailbox" }).click();
  const dialog = page.getByRole("dialog", { name: "Rename mailbox" });
  const name = dialog.getByRole("textbox", { name: "Name" });
  await expect(name).toHaveValue("General mailbox");

  await name.fill("  ");
  await name.press("Enter");
  await expect(dialog.getByRole("alert")).toHaveText("Enter a name for the mailbox.");
  await name.fill("closings MAILBOX");
  await name.press("Enter");
  await expect(dialog.getByRole("alert")).toHaveText("Another mailbox has this name.");

  await name.fill("Intake mailbox");
  await dialog.getByRole("button", { name: "Rename mailbox" }).click();
  await expect(notice(page, "Renamed General mailbox to Intake mailbox")).toBeVisible();
  await expect(dialog).toBeHidden();
  await page.reload();
  await expect(card(page, "Intake mailbox")).toBeVisible();
  await expect(card(page, "General mailbox")).toHaveCount(0);
  await expect(await auditRow(page, "General mailbox was renamed to Intake mailbox.")).toContainText("Alex Morgan");
});

test("a mailbox is added without an account, and removed again after a question", async ({ page }) => {
  await page.goto(CONNECTIONS);
  await page.getByRole("button", { name: "Add mailbox" }).click();
  const dialog = page.getByRole("dialog", { name: "Add mailbox" });
  await dialog.getByRole("textbox", { name: "Name" }).fill("Surveys mailbox");
  await dialog.getByRole("button", { name: "Add mailbox" }).click();
  await expect(notice(page, "Added Surveys mailbox")).toBeVisible();

  await page.reload();
  const added = card(page, "Surveys mailbox");
  await expect(added).toContainText("No account connected");
  await expect(added.getByText("Does not send reminders", { exact: true })).toBeVisible();
  await expect(added.getByRole("button", { name: "Connect Surveys mailbox" })).toBeVisible();

  const question = page.getByRole("alertdialog", { name: "Remove Surveys mailbox?" });
  await added.getByRole("button", { name: "Remove" }).click();
  await question.getByRole("button", { name: "Cancel" }).click();
  await page.reload();
  await expect(added).toBeVisible();

  await added.getByRole("button", { name: "Remove" }).click();
  await question.getByRole("button", { name: "Remove" }).click();
  await expect(notice(page, "Removed Surveys mailbox")).toBeVisible();
  await page.reload();
  await expect(card(page, "Closings mailbox")).toBeVisible();
  await expect(added).toHaveCount(0);
});
