import { auditRow, card, expect, gmailMessages, standins, tableWith, test } from "./support";

// Changes the copy: the Harlow attorney answers, so the reminder of the day is gone afterwards. Needs a copy in which
// that has not happened yet.
//
// The mailbox is checked once a minute, the follow-up is looked at again two minutes after its last look at the
// earliest, and the screen reads the report once a minute. So this test takes up to about four minutes.
test("when the attorney answers, the reminder is taken back and the open report shows the answer", async ({ page }) => {
  test.setTimeout(420_000);
  const reminder = gmailMessages("in:drafts");
  expect(reminder).toHaveLength(1);
  const sent = gmailMessages("in:sent");

  await page.goto("/dashboard/daily-report");
  const responses = tableWith(page, "What they said").getByRole("row");
  const reminders = tableWith(page, "Reminder day").getByRole("row");
  await expect(reminders.filter({ hasText: "Harlow purchase" })).toHaveCount(1);
  await expect(responses.filter({ hasText: "Harlow purchase" })).toHaveCount(0);

  standins("/demo/reply", "");

  // Nobody touches the page: it must bring itself up to date.
  await expect(responses.filter({ hasText: "Harlow purchase" })).toContainText("Dana Reyes (Seller Attorney)", {
    timeout: 300_000,
  });
  await expect(reminders.filter({ hasText: "Harlow purchase" })).toHaveCount(0);
  await expect(card(page, "Reminders").first()).toHaveText(/^Reminders0/);
  await expect(card(page, "Responses received").first()).toHaveText(/^Responses received2/);

  // In Gmail the reminder is gone. One draft is left in the conversation: the answer, under its own label.
  await expect
    .poll(() => gmailMessages("in:drafts").map((draft) => draft.threadId), { timeout: 60_000 })
    .toEqual([reminder[0].threadId]);
  const [answer] = gmailMessages("in:drafts");
  expect(answer.id).not.toBe(reminder[0].id);
  // Gmail allows no label on a draft, so it is on the message that the draft answers (PRD FR-08).
  const labels = JSON.parse(standins("/gmail/v1/users/me/labels")).labels;
  const emailReplies = labels.find((label: { name: string }) => label.name === "Email Replies").id;
  const thread = JSON.parse(standins(`/gmail/v1/users/me/threads/${answer.threadId}?format=full`));
  const received = thread.messages.filter((message: { labelIds: string[] }) => message.labelIds.includes("INBOX"));
  expect(received).toHaveLength(1);
  expect(received[0].labelIds).toContain(emailReplies);
  // Automatic sending is off, as in every new firm, so nothing was sent.
  expect(gmailMessages("in:sent")).toEqual(sent);

  await expect(await auditRow(page, "gmail.delete_draft")).toHaveCount(1);
  await expect(await auditRow(page, "Drafted an answer to an incoming email.")).toHaveCount(1);

  // The attorney asked something, so a person is told.
  await page.goto("/dashboard/review");
  await page
    .getByRole("row", { name: /Dana Reyes replied to a follow-up/ })
    .getByRole("link")
    .click();
  await expect(card(page, "Email thread").getByRole("listitem").last()).toContainText(
    "the signed contract went out to you by courier today",
  );
});
