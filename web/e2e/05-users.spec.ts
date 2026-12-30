import type { Page } from "@playwright/test";

import { auditRow, expect, notice, patient, test } from "./support";

// Changes the copy: Sam Patel is removed. Riley Chen's role is changed and put back. Jordan Lee and Alex Morgan get a
// password.
// Many steps in one test: on a busy machine they need more than the usual half minute.
test.describe.configure({ timeout: 60_000 });

const row = (page: Page, person: string) => page.getByRole("row").filter({ hasText: person });
const role = (page: Page, person: string) => page.getByRole("combobox", { name: `Role of ${person}` });

test("the list shows who may do what, and can be searched and sorted", async ({ page }) => {
  await page.goto("/dashboard/users");
  const rows = page.getByRole("table").getByRole("row");
  await expect(rows).toHaveCount(6);
  await expect(role(page, "Alex Morgan")).toHaveValue("administrator");
  await expect(role(page, "Riley Chen")).toHaveValue("administrator");
  await expect(role(page, "Jordan Lee")).toHaveValue("staff");
  await expect(row(page, "Morgan Diaz")).toContainText("Never");
  // 15:10 UTC, in New York time.
  await expect(row(page, "Riley Chen")).toContainText("Dec 22, 2026 10:10 AM");

  const name = page.getByRole("columnheader", { name: "Name" });
  await name.getByRole("button").click();
  await expect(name).toHaveAttribute("aria-sort", "ascending");
  await expect(rows.nth(1)).toContainText("Alex Morgan");
  await name.getByRole("button").click();
  await expect(name).toHaveAttribute("aria-sort", "descending");
  await expect(rows.nth(1)).toContainText("Sam Patel");

  await page.getByRole("searchbox", { name: "Search users…" }).fill("DIAZ");
  await expect(rows).toHaveCount(2);
  await expect(rows.nth(1)).toContainText("morgan.diaz@example.com");
});

test("a user is added, gets another role and is removed", async ({ page }) => {
  await page.goto("/dashboard/users");
  await page.getByRole("button", { name: "Add user" }).click();
  const dialog = page.getByRole("dialog", { name: "Add user" });
  const submit = dialog.getByRole("button", { name: "Add user" });
  await submit.click();
  await expect(dialog.getByRole("alert")).toHaveText([
    "Enter the person's name.",
    "Enter an email address, such as name@example.com.",
  ]);
  await dialog.getByRole("textbox", { name: "Name" }).fill("Noor Haddad");
  // An address belongs to one user, however it is written.
  await dialog.getByRole("textbox", { name: "Email address" }).fill("Jordan.Lee@example.com");
  await submit.click();
  await expect(dialog.getByRole("alert")).toHaveCount(1);
  await expect(dialog.getByRole("textbox", { name: "Email address" })).toHaveAttribute("aria-invalid", "true");
  await dialog.getByRole("textbox", { name: "Email address" }).fill("noor.haddad@example.com");
  await submit.click();
  await expect(notice(page, "Added Noor Haddad")).toBeVisible();
  await expect(dialog).toBeHidden();

  await page.reload();
  await expect(row(page, "Noor Haddad")).toContainText("noor.haddad@example.com");
  await expect(row(page, "Noor Haddad")).toContainText("Never");
  await expect(role(page, "Noor Haddad")).toHaveValue("staff");
  await role(page, "Noor Haddad").selectOption("Administrator");
  await expect(notice(page, "Changed Noor Haddad to Administrator")).toBeVisible();
  await page.reload();
  await expect(role(page, "Noor Haddad")).toHaveValue("administrator");
  await expect(await auditRow(page, "Role of Noor Haddad changed from staff to administrator.")).toContainText(
    "Alex Morgan",
  );

  await page.goto("/dashboard/users");
  await row(page, "Noor Haddad").getByRole("button", { name: "Remove" }).click();
  const question = page.getByRole("alertdialog", { name: "Remove Noor Haddad?" });
  await question.getByRole("button", { name: "Cancel" }).click();
  await expect(question).toBeHidden();
  await expect(row(page, "Noor Haddad")).toBeVisible();
  await row(page, "Noor Haddad").getByRole("button", { name: "Remove" }).click();
  await question.getByRole("button", { name: "Remove" }).click();
  await expect(notice(page, "Removed Noor Haddad")).toBeVisible();
  await page.reload();
  await expect(row(page, "Alex Morgan")).toBeVisible();
  await expect(row(page, "Noor Haddad")).toHaveCount(0);
});

// The copy signs everyone in as its administrator, so signing in with a password is the backend's to test
// (TestPasswordsThroughTheAPI, TestFiveWrongPasswordsLockAnAddress). These are the two forms.
test("an administrator gives a person a password, and changes their own", async ({ page }) => {
  await page.goto("/dashboard/users");
  const theirs = page.getByRole("button", { name: "Password of Jordan Lee" });
  await expect(theirs).toHaveText("Set password");
  await theirs.click();
  const dialog = page.getByRole("dialog", { name: "Password of Jordan Lee" });
  await expect(dialog).toContainText("No email is sent, so tell them yourself.");
  await dialog.getByLabel("Password", { exact: true }).fill("too short");
  await dialog.getByRole("button", { name: "Save password" }).click();
  await expect(dialog.getByRole("alert")).toHaveText("Use at least 10 characters.");
  await dialog.getByLabel("Password", { exact: true }).fill("an invented password");
  await dialog.getByRole("button", { name: "Save password" }).click();
  await expect(notice(page, "Password set for Jordan Lee")).toBeVisible();
  await expect(dialog).toBeHidden();
  await page.reload();
  await expect(theirs).toHaveText("New password");
  // The audit log names the person and never the password.
  await expect(await auditRow(page, "A password was set for Jordan Lee, who was signed out.")).toContainText(
    "Alex Morgan",
  );
  await expect(page.getByRole("main")).not.toContainText("an invented password");

  // Only someone who has a password can change it, so the menu offers it after the first one.
  await page.goto("/dashboard/users");
  const menu = page.getByRole("button", { name: /alex\.morgan@example\.com/ });
  await menu.click();
  await expect(page.getByRole("menuitem", { name: "Log out" })).toBeVisible();
  await expect(page.getByRole("menuitem", { name: "Change password" })).toHaveCount(0);
  await page.keyboard.press("Escape");
  await page.getByRole("button", { name: "Password of Alex Morgan" }).click();
  const own = page.getByRole("dialog", { name: "Password of Alex Morgan" });
  await expect(own).toContainText("You stay signed in.");
  await own.getByLabel("Password", { exact: true }).fill("the first invented one");
  await own.getByRole("button", { name: "Save password" }).click();
  await expect(notice(page, "Password set for Alex Morgan")).toBeVisible();

  await page.reload();
  await menu.click();
  await page.getByRole("menuitem", { name: "Change password" }).click();
  const change = page.getByRole("dialog", { name: "Change password" });
  await change.getByLabel("Current password").fill("not the password");
  await change.getByLabel("New password").fill("the second invented one");
  await change.getByRole("button", { name: "Change password" }).click();
  await expect(change.getByRole("alert")).toContainText("This is not your current password.");
  await change.getByLabel("Current password").fill("the first invented one");
  await change.getByRole("button", { name: "Change password" }).click();
  await expect(notice(page, "Password changed")).toBeVisible();
  await expect(change).toBeHidden();
  await expect(await auditRow(page, "Alex Morgan changed their own password.")).toBeVisible();
});

// The server holds the rest back from a limited staff member (TestAStaffMemberSeesOnlyTheirMailboxes in the
// backend). The copy signs everyone in as the administrator, so this is the administrator's side of it.
test("a staff member is limited to chosen mailboxes, and gets every mailbox back", async ({ page }) => {
  await page.goto("/dashboard/users");
  await expect(row(page, "Jordan Lee")).toContainText("All mailboxes");
  // An administrator always sees every mailbox, so there is nothing to choose for one.
  await expect(row(page, "Alex Morgan")).toContainText("All mailboxes");
  await expect(page.getByRole("button", { name: "Mailboxes of Alex Morgan" })).toHaveCount(0);

  await page.getByRole("button", { name: "Mailboxes of Jordan Lee" }).click();
  const dialog = page.getByRole("dialog", { name: "Mailboxes of Jordan Lee" });
  await expect(dialog.getByRole("radio", { name: /^Every mailbox/ })).toBeChecked();
  await expect(dialog.getByRole("checkbox")).toHaveCount(0);
  await dialog.getByRole("radio", { name: /^Only these mailboxes/ }).click();
  await expect(dialog.getByRole("checkbox")).toHaveCount(3);
  await dialog.getByRole("checkbox", { name: "Bank Closings mailbox" }).click();
  await dialog.getByRole("button", { name: "Save mailboxes" }).click();
  await expect(notice(page, "Jordan Lee sees only the chosen mailboxes")).toBeVisible();
  await expect(dialog).toBeHidden();
  await page.reload();
  await expect(row(page, "Jordan Lee")).toContainText("Bank Closings mailbox");
  await expect(row(page, "Jordan Lee")).not.toContainText("All mailboxes");
  await expect(await auditRow(page, "Jordan Lee sees only: Bank Closings mailbox.")).toContainText("Alex Morgan");

  // The dialog opens with what is saved, and every mailbox is one choice away.
  await page.goto("/dashboard/users");
  await page.getByRole("button", { name: "Mailboxes of Jordan Lee" }).click();
  await expect(dialog.getByRole("checkbox", { name: "Bank Closings mailbox" })).toBeChecked();
  await expect(dialog.getByRole("checkbox", { name: "Closings mailbox", exact: true })).not.toBeChecked();
  await dialog.getByRole("radio", { name: /^Every mailbox/ }).click();
  await dialog.getByRole("button", { name: "Save mailboxes" }).click();
  await expect(notice(page, "Jordan Lee sees every mailbox")).toBeVisible();
  await page.reload();
  await expect(row(page, "Jordan Lee")).toContainText("All mailboxes");
  await expect(await auditRow(page, "Jordan Lee sees every mailbox.")).toContainText("Alex Morgan");
});

test("a change to a user whom a colleague has just removed is refused, and the list catches up", async ({
  page,
  context,
}) => {
  await page.goto("/dashboard/users");
  await expect(role(page, "Sam Patel")).toBeVisible();
  const colleague = patient(await context.newPage());
  await colleague.goto("/dashboard/users");
  await row(colleague, "Sam Patel").getByRole("button", { name: "Remove" }).click();
  await colleague.getByRole("alertdialog").getByRole("button", { name: "Remove" }).click();
  await expect(notice(colleague, "Removed Sam Patel")).toBeVisible();

  await role(page, "Sam Patel").selectOption("Administrator");
  await expect(page.getByRole("region", { name: /Notifications/ }).getByText(/does not exist/)).toBeVisible();
  await expect(notice(page, "Changed Sam Patel to Administrator")).toHaveCount(0);
  await expect(row(page, "Sam Patel")).toHaveCount(0);
});

test("the last administrator can be neither removed nor made staff", async ({ page }) => {
  await page.goto("/dashboard/users");
  await role(page, "Riley Chen").selectOption("Staff");
  await expect(notice(page, "Changed Riley Chen to Staff")).toBeVisible();
  await page.reload();
  await expect(role(page, "Riley Chen")).toHaveValue("staff");

  // Alex Morgan is now the only administrator, and the screen offers no way to change that.
  const own = role(page, "Alex Morgan");
  await expect(row(page, "Riley Chen").getByRole("button", { name: "Remove" })).toBeVisible();
  await expect(row(page, "Alex Morgan").getByRole("button", { name: "Remove" })).toHaveCount(0);
  await expect(own).toBeDisabled();
  // Nor does the server do it for a page that offers one all the same.
  await own.evaluate((select: HTMLSelectElement) => {
    select.disabled = false;
  });
  await own.selectOption("staff");
  await expect(
    notice(page, "This is the firm's only administrator. Make someone else an administrator first."),
  ).toBeVisible();
  await expect(own).toHaveValue("administrator");
  await page.reload();
  await expect(own).toHaveValue("administrator");

  await role(page, "Riley Chen").selectOption("Administrator");
  await expect(notice(page, "Changed Riley Chen to Administrator")).toBeVisible();
});
