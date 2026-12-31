import { auditRow, card, expect, notice, test } from "./support";

// Runs last but for 09b-staff.spec.ts, because it empties the copy: the reports, the review queue, the conversations and the audit log are
// deleted. No test after this file finds the demo's work. The worker goes on and reads Clio again, so what a screen
// shows a minute later is new work, and this test looks only at what cannot come back: the audit log's old lines.

const CONNECTIONS = "/dashboard/connections";

test("resetting the data empties the audit log too, and keeps the connections", async ({ page }) => {
  // Something that is in the audit log and on the Connections screen before the reset.
  await page.goto(CONNECTIONS);
  await page.getByRole("button", { name: "Add mailbox" }).click();
  const dialog = page.getByRole("dialog", { name: "Add mailbox" });
  await dialog.getByRole("textbox", { name: "Name" }).fill("Archive mailbox");
  await dialog.getByRole("button", { name: "Add mailbox" }).click();
  await expect(notice(page, "Added Archive mailbox")).toBeVisible();
  await expect(await auditRow(page, "Archive mailbox was added")).toHaveCount(1);

  await page.goto("/dashboard/settings");
  await page.getByRole("tab", { name: "Data" }).click();
  const panel = page.getByRole("tabpanel", { name: "Data" });
  await expect(panel).toContainText("Automatic sending is switched off for every mailbox.");

  const question = page.getByRole("alertdialog", { name: "Reset this firm's data?" });
  await panel.getByRole("button", { name: "Reset data" }).click();
  await expect(question).toContainText("This cannot be undone.");
  await question.getByRole("button", { name: "Cancel" }).click();
  await expect(await auditRow(page, "Archive mailbox was added")).toHaveCount(1);

  await page.goto("/dashboard/settings");
  await page.getByRole("tab", { name: "Data" }).click();
  await panel.getByRole("button", { name: "Reset data" }).click();
  await question.getByRole("button", { name: "Reset data" }).click();
  await expect(notice(page, "The data was reset")).toBeVisible();

  // The log holds the reset, and no longer what was in it before.
  await expect(await auditRow(page, "The firm's data was reset")).toHaveCount(1);
  await expect(await auditRow(page, "Archive mailbox was added")).toHaveCount(0);

  // The mailbox is still there. It is not connected, so it can be deleted, and the question says what goes with it.
  await page.goto(CONNECTIONS);
  const added = card(page, "Archive mailbox");
  await expect(added).toBeVisible();
  await added.getByRole("button", { name: "Delete" }).click();
  const sure = page.getByRole("alertdialog", { name: "Delete Archive mailbox?" });
  await expect(sure).toContainText("Deleting the mailbox deletes its data");
  await sure.getByRole("button", { name: "Delete mailbox and its data" }).click();
  await expect(notice(page, "Deleted Archive mailbox")).toBeVisible();
  await page.reload();
  await expect(added).toHaveCount(0);
});
