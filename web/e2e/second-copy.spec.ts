import type { Page } from "@playwright/test";

import { auditRow, card, clioTasks, eventually, expect, gmailMessages, notice, standins, test } from "./support";

// What cannot share a day with the other files: the demo proposes one call task a day, which they approve and this one
// rejects, and a job needs about six minutes of failing before it gives up. Needs an untouched copy of its own:
//
//   web/e2e/stack reset
//   LUXORA_E2E_SECOND_COPY=1 npx playwright test e2e/second-copy.spec.ts      (in web/, about eight minutes)
//
// It changes: the call task is rejected, the Harlow attorney answers, and the AI's address is wrong for a while.
test.skip(!process.env.LUXORA_E2E_SECOND_COPY, "needs a fresh copy of its own: see the top of this file");
test.describe.configure({ mode: "serial" });

const CALL = "Call Helen Brandt - payoff authorization";

async function setAiAddress(page: Page, address: string) {
  await page.goto("/dashboard/settings");
  await page.getByRole("textbox", { name: "Endpoint address" }).fill(address);
  await page.getByRole("button", { name: "Save AI settings" }).click();
  await page.getByRole("button", { name: "Change address" }).click();
  await expect(notice(page, "Saved AI settings: Local model (Ollama)")).toBeVisible();
}

test("a rejected call task leaves the queue, and the rejection is on record", async ({ page }) => {
  test.setTimeout(150_000);
  const item = page.getByRole("row", { name: /Helen Brandt/ });
  await eventually(page, "/dashboard/review", 120_000, () => expect(item).toBeVisible({ timeout: 2_000 }));
  await item.getByRole("link").click();
  await expect(page.getByRole("button", { name: "Reject" })).toBeVisible();
  const id = await page.getByRole("heading", { level: 1 }).innerText();
  await page.getByRole("button", { name: "Reject" }).click();
  await expect(notice(page, `Rejected ${id}`)).toBeVisible();
  await expect(page).toHaveURL(/\/dashboard\/review$/);

  await page.reload();
  await expect(page.getByRole("row", { name: /Tran purchase/ })).toBeVisible();
  await expect(item).toHaveCount(0);
  await expect((await auditRow(page, id)).filter({ hasText: "approval.rejected" })).toContainText("Alex Morgan");
});

test("an email that the AI cannot answer goes to a person and to Failed jobs, and a replay answers it", async ({
  page,
}) => {
  test.setTimeout(720_000);
  await setAiAddress(page, "http://standins:8080/nothing-here/v1");
  const reminder = gmailMessages("in:drafts");
  standins("/demo/reply", "");

  const job = page.getByRole("row", { name: /Email reply/ });
  const failed = () => expect(job).toBeVisible({ timeout: 2_000 });
  await eventually(page, "/dashboard/failed-jobs", 600_000, failed);
  await expect(job).toHaveCount(1);
  await expect(job).toContainText("5 of 5");
  await page.goto("/dashboard/review");
  const byHand = page.getByRole("row", { name: /An incoming email could not be handled/ });
  await expect(byHand).toHaveCount(1);
  await expect(byHand).toContainText("Manual review");
  // A failed tool is an error in the report, and the answer is not lost in it (PRD FR-12).
  await eventually(page, "/dashboard/daily-report", 180_000, async () => {
    await expect(page.getByRole("alert").filter({ hasText: "AI error" })).toBeVisible({ timeout: 2_000 });
  });
  await expect(card(page, "Exceptions").first()).toContainText("1 from a failed integration");

  await setAiAddress(page, "http://standins:8080/v1");
  await page.goto("/dashboard/failed-jobs");
  const jobId = await job.getByRole("code").innerText();
  await job.getByRole("button", { name: "Replay" }).click();
  await page
    .getByRole("alertdialog", { name: `Replay ${jobId}?` })
    .getByRole("button", { name: "Replay" })
    .click();
  await expect(notice(page, `Replayed ${jobId}`)).toBeVisible();
  await page.reload();
  await expect(page.getByRole("cell", { name: "No failed jobs." })).toBeVisible();

  // The replay drafts the answer once, and nobody has to answer by hand any more.
  await eventually(page, "/dashboard/review", 60_000, () => expect(byHand).toHaveCount(0, { timeout: 2_000 }));
  await expect(page.getByRole("heading", { level: 1, name: "Review" })).toBeVisible();
  const known = reminder.map((draft) => draft.id);
  expect(gmailMessages("in:drafts").filter((draft) => !known.includes(draft.id))).toHaveLength(1);
  await expect(await auditRow(page, "Drafted an answer to an incoming email.")).toHaveCount(1);
  await expect((await auditRow(page, jobId)).filter({ hasText: "job.replayed" })).toContainText("Alex Morgan");

  // All this time later, the rejected call task was neither created nor proposed again.
  expect(clioTasks().filter((task) => task.name === CALL)).toEqual([]);
  await page.goto("/dashboard/review");
  await expect(page.getByRole("row", { name: /Tran purchase/ })).toBeVisible();
  await expect(page.getByRole("row", { name: /Helen Brandt/ })).toHaveCount(0);
});
