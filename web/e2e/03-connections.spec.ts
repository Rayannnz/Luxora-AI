import type { Page } from "@playwright/test";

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
  await expect(closings.getByText("Default mailbox", { exact: true })).toBeVisible();
  await expect(closings.getByText("Sends reminders", { exact: true })).toBeVisible();
  await expect(closings).toContainText("Every matter that no other mailbox handles.");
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

  // One mailbox is the default, and only a connected one may be made the default.
  await expect(page.getByText("Default mailbox", { exact: true })).toHaveCount(1);
  await expect(page.getByText("Sends reminders", { exact: true })).toHaveCount(1);
  await expect(page.getByRole("button", { name: "Make default" })).toHaveCount(0);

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
    await question.getByRole("button", { name: "Disconnect", exact: true }).click();

    await expect(page.getByRole("region", { name: /Notifications/ })).toContainText(/stand-in/);
    await page.reload();
    await expect(connection.getByText("Connected", { exact: true })).toBeVisible();
    await expect(connection.getByRole("button", { name: "Disconnect" })).toBeVisible();
  });
}

test("Disconnect offers to delete the mailbox with its data in the same step, and says what that means", async ({
  page,
}) => {
  await page.goto(CONNECTIONS);
  // A mailbox that is not linked has nothing to disconnect, and Clio is no mailbox.
  await expect(card(page, "General mailbox").getByRole("button", { name: "Disconnect" })).toBeHidden();
  await card(page, "Clio Manage").getByRole("button", { name: "Disconnect" }).click();
  const clio = page.getByRole("alertdialog", { name: "Disconnect Clio Manage?" });
  await expect(clio.getByRole("button", { name: "Disconnect and delete data" })).toBeHidden();
  await clio.getByRole("button", { name: "Cancel" }).click();

  const connection = card(page, "Bank Closings mailbox");
  await connection.getByRole("button", { name: "Disconnect" }).click();
  const question = page.getByRole("alertdialog", { name: "Disconnect Bank Closings mailbox?" });
  await expect(question).toContainText("You can connect it again at any time.");
  await expect(question).toContainText("Deleting the mailbox deletes its data");
  await expect(question).toContainText("Nothing is changed in Gmail. This cannot be undone.");
  await expect(question.getByRole("button", { name: "Disconnect", exact: true })).toBeVisible();
  // Three answers stand in the question, and none of them or of its words hangs out of it.
  expect(await question.evaluate((box) => box.scrollWidth <= box.clientWidth)).toBe(true);
  const edge = (await question.boundingBox())?.x ?? 0;
  const width = (await question.boundingBox())?.width ?? 0;
  for (const answer of await question.getByRole("button").all()) {
    const button = await answer.boundingBox();
    expect((button?.x ?? 0) + (button?.width ?? 0)).toBeLessThanOrEqual(edge + width);
  }

  // Saying no changes nothing.
  await question.getByRole("button", { name: "Cancel" }).click();
  await expect(connection.getByText("Needs reconnecting", { exact: true })).toBeVisible();

  // The demo's mailboxes are stand-ins, so the disconnect is refused. Then nothing is deleted either: the
  // mailbox is still there with everything about it, and the person reads why.
  await connection.getByRole("button", { name: "Disconnect" }).click();
  await question.getByRole("button", { name: "Disconnect and delete data" }).click();
  await expect(page.getByRole("region", { name: /Notifications/ })).toContainText(/stand-in/);
  await page.reload();
  await expect(connection.getByText("Needs reconnecting", { exact: true })).toBeVisible();
  await expect(connection.getByRole("button", { name: "Disconnect" })).toBeVisible();
});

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

  // A mailbox that is not connected can be deleted, and the question says that its data goes with it.
  const question = page.getByRole("alertdialog", { name: "Delete Surveys mailbox?" });
  await added.getByRole("button", { name: "Delete" }).click();
  await expect(question).toContainText("Deleting the mailbox deletes its data");
  await expect(question).toContainText("Nothing is changed in Gmail");
  await question.getByRole("button", { name: "Cancel" }).click();
  await page.reload();
  await expect(added).toBeVisible();

  await added.getByRole("button", { name: "Delete" }).click();
  await question.getByRole("button", { name: "Delete mailbox and its data" }).click();
  await expect(notice(page, "Deleted Surveys mailbox")).toBeVisible();
  await page.reload();
  await expect(card(page, "Closings mailbox")).toBeVisible();
  await expect(added).toHaveCount(0);
});

// REFINANCE is a field no matter of the demo has, so the daily report stays as the other tests expect it.
test("a mailbox is given the matters of a Clio field, and no second mailbox can take the same field", async ({
  page,
}) => {
  await page.goto(CONNECTIONS);
  const bank = card(page, "Bank Closings mailbox");
  await expect(bank).toContainText("None. This mailbox only answers the email that arrives in it.");
  await expect(bank.getByText("Does not send reminders", { exact: true })).toBeVisible();

  await bank.getByRole("button", { name: "Matters handled by Bank Closings mailbox" }).click();
  const dialog = page.getByRole("dialog", { name: "Matters handled by Bank Closings mailbox" });
  const fields = dialog.getByRole("textbox", { name: "Clio matter fields" });
  await fields.fill("REFINANCE\nrefinance");
  await dialog.getByRole("button", { name: "Save matters" }).click();
  await expect(dialog.getByRole("alert")).toHaveText("A field is in the list twice.");
  await fields.fill("REFINANCE");
  await dialog.getByRole("button", { name: "Save matters" }).click();
  await expect(notice(page, "Saved the matters of Bank Closings mailbox")).toBeVisible();
  await expect(dialog).toBeHidden();

  await page.reload();
  await expect(bank).toContainText("Matters with Yes in: REFINANCE.");
  await expect(bank.getByText("Sends reminders", { exact: true })).toBeVisible();

  // One field, one mailbox: the API refuses it for a second one.
  await card(page, "Closings mailbox").getByRole("button", { name: "Matters handled by Closings mailbox" }).click();
  const other = page.getByRole("dialog", { name: "Matters handled by Closings mailbox" });
  await other.getByRole("textbox", { name: "Clio matter fields" }).fill("refinance");
  await other.getByRole("button", { name: "Save matters" }).click();
  await expect(other.getByRole("alert")).toHaveText("Another mailbox already handles REFINANCE.");
  await page.keyboard.press("Escape");
  await expect(other).toBeHidden();

  // Taken away again.
  await bank.getByRole("button", { name: "Matters handled by Bank Closings mailbox" }).click();
  await expect(fields).toHaveValue("REFINANCE");
  await fields.fill("");
  await dialog.getByRole("button", { name: "Save matters" }).click();
  await expect(notice(page, "Saved the matters of Bank Closings mailbox")).toBeVisible();
  await page.reload();
  await expect(bank).toContainText("None. This mailbox only answers the email that arrives in it.");
  await expect(
    await auditRow(page, "Bank Closings mailbox now handles the matters with Yes in: REFINANCE."),
  ).toContainText("Alex Morgan");
});

// Each mailbox has its own two switches (PRD FR-09). They are switched off again here: the other files need a
// firm that sends nothing.
test.describe("Automatic sending from a mailbox", () => {
  const reminders = (page: Page) => page.getByRole("switch", { name: "Send reminders" });
  const answers = (page: Page) => page.getByRole("switch", { name: "Send answers" });
  const open = async (page: Page) => {
    await page.goto(CONNECTIONS);
    await page.getByRole("button", { name: "Automatic sending from Closings mailbox" }).click();
    await expect(page.getByRole("dialog", { name: "Automatic sending from Closings mailbox" })).toBeVisible();
  };

  test("is off, and saying no to the question leaves it off", async ({ page }) => {
    await open(page);
    await expect(reminders(page)).not.toBeChecked();
    await expect(answers(page)).not.toBeChecked();

    await reminders(page).click();
    const question = page.getByRole("alertdialog", { name: "Send reminders automatically?" });
    await expect(question).toContainText("without a person reading them first");
    await expect(question).toContainText("do not know public holidays");
    await expect(question).toContainText("A draft that is already waiting in Gmail stays a draft.");
    await question.getByRole("button", { name: "Cancel" }).click();
    await expect(question).toBeHidden();
    await expect(reminders(page)).not.toBeChecked();

    // The same with the keyboard: the safe answer has the focus, and it goes back to the switch.
    await answers(page).focus();
    await page.keyboard.press("Space");
    const second = page.getByRole("alertdialog", { name: "Send answers automatically?" });
    await expect(second).toContainText("without a person reading them first");
    await expect(second).toContainText("do not know public holidays");
    await expect(second).toContainText(
      "looks automatic, is more than two days old, has attachments, was not addressed to the firm, or mentions payments or bank details",
    );
    await expect(second.getByRole("button", { name: "Cancel" })).toBeFocused();
    await page.keyboard.press("Escape");
    await expect(second).toBeHidden();
    await expect(answers(page)).toBeFocused();

    await open(page);
    await expect(reminders(page)).not.toBeChecked();
    await expect(answers(page)).not.toBeChecked();
    await expect(await auditRow(page, "settings.sending_changed")).toHaveCount(0);
  });

  test("each switch asks before it goes on, is kept, and goes off without a question", async ({ page }) => {
    await open(page);
    await answers(page).click();
    await page
      .getByRole("alertdialog", { name: "Send answers automatically?" })
      .getByRole("button", { name: "Switch on" })
      .click();
    await expect(notice(page, "Send answers: switched on")).toBeVisible();
    await expect(answers(page)).toBeChecked();
    // Only the switch that was asked about went on.
    await open(page);
    await expect(answers(page)).toBeChecked();
    await expect(reminders(page)).not.toBeChecked();

    // With the keyboard, which keeps its place while the change is saved.
    await reminders(page).focus();
    await page.keyboard.press("Space");
    await page.getByRole("button", { name: "Switch on" }).focus();
    await page.keyboard.press("Enter");
    await expect(notice(page, "Send reminders: switched on")).toBeVisible();
    await expect(reminders(page)).toBeChecked();
    await expect(reminders(page)).toBeFocused();

    await reminders(page).click();
    await expect(notice(page, "Send reminders: switched off")).toBeVisible();
    await expect(page.getByRole("alertdialog")).toHaveCount(0);
    await expect(reminders(page)).not.toBeChecked();
    await answers(page).click();
    await expect(notice(page, "Send answers: switched off")).toBeVisible();
    await open(page);
    await expect(reminders(page)).not.toBeChecked();
    await expect(answers(page)).not.toBeChecked();
    // The card says it too, and no other mailbox was switched.
    await page.goto(CONNECTIONS);
    await expect(page.getByText("Reminders off · answers off", { exact: true })).toHaveCount(3);

    // Who switched what, each time.
    const log = await auditRow(page, "Automatic sending from Closings mailbox set:");
    await expect(log).toHaveCount(4);
    await expect(log.filter({ hasText: "Alex Morgan" })).toHaveCount(4);
    await expect(log.filter({ hasText: "settings.sending_changed" })).toHaveCount(4);
    await expect(log.filter({ hasText: "reminders on, answers on." })).toHaveCount(1);
    await expect(log.filter({ hasText: "reminders off, answers off." })).toHaveCount(1);
  });
});
