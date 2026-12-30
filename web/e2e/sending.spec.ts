import type { Page } from "@playwright/test";

import {
  auditRow,
  card,
  eventually,
  expect,
  gmailMessages,
  notice,
  standins,
  startWorker,
  tableWith,
  test,
} from "./support";

// Automatic sending, with real sendings from the stand-in mailbox. The other files need a firm that sends nothing, and
// the day's one reminder is written within seconds of the start, so this needs a copy of its own whose worker waits:
//
//   web/e2e/stack idle
//   LUXORA_E2E_SENDING=1 npx playwright test e2e/sending.spec.ts      (in web/, about eight minutes)
//
// It changes: both switches are on, the Harlow reminder is sent, and the Harlow attorney answers twice.
test.skip(!process.env.LUXORA_E2E_SENDING, "needs a fresh, idle copy of its own: see the top of this file");
test.describe.configure({ mode: "serial" });

const REPORT = "/dashboard/daily-report";

interface Message {
  id: string;
  payload: { headers: { name: string; value: string }[] };
}

/** Who a message went to. The stand-in gives a message only as part of its conversation. */
function recipient({ id, threadId }: { id: string; threadId: string }) {
  const thread: { messages: Message[] } = JSON.parse(standins(`/gmail/v1/users/me/threads/${threadId}?format=full`));
  const headers = thread.messages.find((message) => message.id === id)?.payload.headers;
  return headers?.find(({ name }) => name === "To")?.value;
}

/** The messages that were sent since the ones that are given. */
const sentSince = (before: { id: string }[]) =>
  gmailMessages("in:sent").filter(({ id }) => !before.some((old) => old.id === id));

async function switchOn(page: Page, name: string) {
  await page.goto("/dashboard/connections");
  await page.getByRole("button", { name: "Automatic sending from Closings mailbox" }).click();
  await page.getByRole("switch", { name }).click();
  await page.getByRole("button", { name: "Switch on" }).click();
  await expect(notice(page, `${name}: switched on`)).toBeVisible();
}

test("a reminder is sent by the system, and the report and the audit log say so", async ({ page }) => {
  test.setTimeout(180_000);
  const before = gmailMessages("in:sent");
  await switchOn(page, "Send reminders");
  await switchOn(page, "Send answers");
  startWorker();

  const line = tableWith(page, "Reminder day").getByRole("row", { name: /Harlow purchase/ });
  await eventually(page, REPORT, 120_000, () =>
    expect(line).toContainText(/Dana Reyes.*2 of 3.*Sent.*Task Draft \(Clio\)/, { timeout: 2_000 }),
  );
  await expect(line).not.toContainText("Draft in Gmail");
  await expect(card(page, "Reminders").first()).toHaveText(/^Reminders11 sent · 0 drafted/);

  const sent = sentSince(before);
  expect(sent).toHaveLength(1);
  expect(recipient(sent[0])).toContain("dana.reyes@reyes-law.example");
  expect(gmailMessages("in:drafts")).toEqual([]);

  const log = await auditRow(page, "gmail.send_reminder");
  await expect(log).toHaveCount(1);
  await expect(log).toContainText(/System.*Sent a follow-up reminder from Gmail\./);
});

test("an answer that passed every check is sent, and the audit log says so", async ({ page }) => {
  test.setTimeout(240_000);
  const before = gmailMessages("in:sent");
  standins("/demo/reply", "");

  await expect.poll(() => sentSince(before).length, { timeout: 180_000, intervals: [2_000] }).toBe(1);
  expect(recipient(sentSince(before)[0])).toContain("dana.reyes@reyes-law.example");
  expect(gmailMessages("in:drafts")).toEqual([]);
  const log = await auditRow(page, "gmail.send_answer");
  await expect(log).toHaveCount(1);
  await expect(log).toContainText(/System.*Sent an answer to an incoming email from Gmail\./);
});

// The system answers the reply within a minute, before the follow-up monitor looks. Its own answer is not the firm asking
// again, so the reply must still be reported. (The first version of sending lost it.)
test("the report shows what the attorney said, also when the system has already answered", async ({ page }) => {
  test.setTimeout(240_000);
  const responses = tableWith(page, "What they said").getByRole("row");
  await eventually(page, REPORT, 200_000, () =>
    expect(responses.filter({ hasText: "Harlow purchase" })).toContainText("Dana Reyes", { timeout: 2_000 }),
  );
});

test("a second answer on the same day waits for a person, who is told that approving sends it", async ({ page }) => {
  test.setTimeout(300_000);
  const before = gmailMessages("in:sent");
  standins("/demo/reply", "");

  const item = page.getByRole("row", { name: /Check an answer before it is used/ });
  await eventually(page, "/dashboard/review", 180_000, () => expect(item).toBeVisible({ timeout: 2_000 }));
  await item.getByRole("link").click();
  await expect(page.getByText("already sent an answer in this conversation today")).toBeVisible();
  await expect(card(page, "Draft reply")).toContainText("and sends it, unless the conversation has moved on");
  await expect(page.getByText("Nothing is sent")).toHaveCount(0);
  await expect(page.getByRole("button", { name: "Approve draft" })).toHaveCount(0);
  const id = await page.getByRole("heading", { level: 1 }).innerText();

  // "No" sends nothing and decides nothing.
  await page.getByRole("button", { name: "Approve and send" }).click();
  const question = page.getByRole("alertdialog", { name: "Send this answer?" });
  await expect(question).toContainText(
    "The email goes to dana.reyes@reyes-law.example now, or when business hours begin",
  );
  await question.getByRole("button", { name: "Cancel" }).click();
  await expect(question).toBeHidden();
  expect(sentSince(before)).toEqual([]);
  expect(gmailMessages("in:drafts")).toHaveLength(1);

  // The approval names the newest message that this screen showed, so that a later one is not answered unread.
  const [{ threadId }] = gmailMessages("in:drafts");
  const thread: { messages: { id: string; labelIds: string[] }[] } = JSON.parse(
    standins(`/gmail/v1/users/me/threads/${threadId}?format=full`),
  );
  const newest = thread.messages.filter(({ labelIds }) => !labelIds.includes("DRAFT")).at(-1)?.id;
  const approval = page.waitForRequest((request) => request.method() === "POST");
  await page.getByRole("button", { name: "Approve and send" }).click();
  await question.getByRole("button", { name: "Approve and send" }).click();
  expect((await approval).postData()).toContain(`"${newest}"`);
  await expect(notice(page, `Approved the draft for ${id}, to be sent`)).toBeVisible();
  await expect(page).toHaveURL(/\/dashboard\/review$/);
  await expect.poll(() => sentSince(before).length, { timeout: 60_000, intervals: [1_000] }).toBe(1);
  expect(gmailMessages("in:drafts")).toEqual([]);

  const log = (await auditRow(page, id)).filter({ hasText: "gmail.send_answer" });
  await expect(log).toHaveCount(1);
  await expect((await auditRow(page, id)).filter({ hasText: "approval.approved" })).toContainText("Alex Morgan");
});
