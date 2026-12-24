import type { Page } from "@playwright/test";

import { auditRow, expect, notice, patient, test } from "./support";

// Changes the copy: Sam Patel is removed. Riley Chen's role is changed and put back.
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
