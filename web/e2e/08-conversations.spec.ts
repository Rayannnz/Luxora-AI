import type { Page } from "@playwright/test";

import { auditRow, card, eventually, expect, gmailMessages, notice, standins, test } from "./support";

// The Ibarra sale has three conversations with the same attorney (PRD FR-17).
// Changes the copy: they are kept separate and opened again, the one about the title report is taken off the matter,
// the AI writes the context of the other two, and one new conversation is drafted in Gmail and sent by "a person".

const LIST = "/dashboard/conversations";
const ATTORNEY = "tomas.varga@varga-law.example";

const matter = (page: Page) => page.getByRole("row").filter({ hasText: "Ibarra sale" });

test("a matter with several conversations is listed with who is in them, and who wrote", async ({ page }) => {
  await page.goto(LIST);
  // The other matters of the demo have one conversation each.
  await expect(page.getByRole("table").getByRole("row")).toHaveCount(2);
  await expect(matter(page)).toContainText("3");
  await expect(matter(page)).toContainText(ATTORNEY);
  // One was sent by a delegate, whom Gmail names. Nothing proves who sent the others.
  await expect(matter(page)).toContainText("Jordan Lee");
  await expect(matter(page)).toContainText("closings@example.com");
  await expect(matter(page)).toContainText("High");
  await expect(matter(page)).toContainText("Open");
  await expect(matter(page)).toContainText(`Two conversations that are going on with ${ATTORNEY}`);

  await page.getByRole("searchbox", { name: "Search matters, people and subjects…" }).fill("title report");
  await expect(matter(page)).toBeVisible();
  await page.getByRole("searchbox", { name: "Search matters, people and subjects…" }).fill("no such thing");
  await expect(page.getByText("No matter has more than one conversation.")).toBeVisible();
});

test("the matter's page shows each conversation, and a person says what they are", async ({ page }) => {
  await page.goto(LIST);
  await matter(page).getByRole("link").click();
  await expect(page.getByRole("heading", { level: 1 })).toContainText("Ibarra sale");
  await expect(page.getByText("We detected multiple email conversations associated with this matter.")).toBeVisible();

  // Each conversation has a card of its own, with what Clio says about the people in it.
  const cards = page
    .locator('[data-slot="card"]')
    .filter({ hasText: "The matter's number is in the subject or the text." });
  await expect(cards).toHaveCount(3);
  for (const topic of ["Ibarra sale: survey", "Ibarra sale: title report"]) {
    await expect(cards.filter({ hasText: topic })).toHaveCount(1);
  }
  const survey = cards.filter({ hasText: "Ibarra sale: survey" });
  await expect(survey).toContainText("Tomas Varga");
  await expect(survey).toContainText("Buyer Attorney");
  await expect(survey).toContainText("The matter's number is in the subject or the text.");
  await expect(survey).toContainText("Sent by Jordan Lee (Gmail delegation)");
  // Its emails, read from Gmail: the firm's, and the answer, which names nobody as its sender.
  const emails = survey.getByRole("listitem").filter({ hasText: "Other party" });
  await expect(emails).toHaveCount(1);
  await expect(emails).toContainText("the surveyor is at the property next week");
  await expect(emails).not.toContainText("Sent by");

  // Kept separate, and opened again.
  const actions = card(page, "What are these conversations?");
  await expect(actions.getByRole("button", { name: "Open again" })).toHaveCount(0);
  await actions.getByRole("button", { name: "Keep separate" }).click();
  await expect(notice(page, "Kept separate")).toBeVisible();
  await expect(page.getByText("Kept separate", { exact: true }).first()).toBeVisible();
  await expect(page.getByText(/Last decided by Alex Morgan on/)).toBeVisible();
  await page.goto(LIST);
  await expect(matter(page)).toContainText("Kept separate");
  await matter(page).getByRole("link").click();
  await actions.getByRole("button", { name: "Open again" }).click();
  await expect(notice(page, "Opened again")).toBeVisible();

  // One of the three is not this matter's: it leaves the matter after a question.
  const takeOff = actions.getByRole("button", { name: "Take off the matter" });
  await expect(takeOff).toBeDisabled();
  await actions.getByRole("checkbox", { name: /title report/ }).click();
  await takeOff.click();
  const question = page.getByRole("alertdialog", { name: "Take this conversation off the matter?" });
  await expect(question).toContainText("The emails themselves stay in Gmail.");
  await question.getByRole("button", { name: "Cancel" }).click();
  await expect(actions.getByRole("checkbox")).toHaveCount(3);
  await takeOff.click();
  await question.getByRole("button", { name: "Take off the matter" }).click();
  await expect(notice(page, "Taken off the matter")).toBeVisible();
  await expect(actions.getByRole("checkbox")).toHaveCount(2);
  await expect(page.getByText(/Ibarra sale: title report/)).toHaveCount(0);

  // Who decided what, without a word of the emails.
  await expect(await auditRow(page, "conversations of matter")).toHaveCount(2);
  const record = await auditRow(page, "1 conversation taken off matter");
  await expect(record).toContainText("Alex Morgan");
  await expect(record).toContainText("conversation.not_related");

  await page.goto(LIST);
  await expect(matter(page)).toContainText("2");
});

test("the AI writes the context, and one new conversation is a draft in Gmail until a person sends it", async ({
  page,
}) => {
  // The product looks at a waiting draft every two minutes.
  test.setTimeout(360_000);
  const sent = gmailMessages("in:sent").length;
  await page.goto(LIST);
  await matter(page).getByRole("link").click();
  // The matter's own page, to come back to. The click does not wait for it.
  await expect(page).toHaveURL(/\/dashboard\/conversations\/[0-9a-f-]{36}$/);
  const url = new URL(page.url()).pathname;
  const work = card(page, "Context and one new conversation");
  await expect(work.getByRole("checkbox")).toHaveCount(2);

  // The context: written by the firm's AI from the two conversations, for the firm's own staff.
  await work.getByRole("button", { name: "Write the context" }).click();
  await expect(notice(page, "The AI is reading the conversations")).toBeVisible();
  const context = work.getByRole("region", { name: "Context" });
  await expect(context).toContainText("Written by AI", { timeout: 60_000 });
  await expect(context).toContainText("It stays in Lexora and is part of no email.");
  await expect(context).toContainText("Still open");
  await expect(work.getByRole("button", { name: "Write the context again" })).toBeVisible();

  // The confirmation says everything the email will be, and that nothing is sent.
  await work.getByRole("button", { name: "Start one new conversation…" }).click();
  const dialog = page.getByRole("dialog", { name: "One new conversation" });
  await expect(dialog).toContainText("This creates a draft in Gmail. Nothing is sent.");
  await expect(dialog.getByRole("listitem")).toHaveCount(2); // no file is attached yet
  await expect(dialog).toContainText("Write from Closings mailbox");
  const attorney = dialog.getByRole("checkbox", { name: /Tomas Varga .*Buyer Attorney/ });
  await expect(attorney).toBeChecked();
  await expect(dialog.getByRole("textbox", { name: "Subject" })).toHaveValue(/^\d{4}-\d{5} Ibarra sale$/);
  // Nobody to write to: refused at the field, and nothing is asked for.
  await attorney.click();
  await dialog.getByRole("button", { name: "Create the draft" }).click();
  await expect(dialog).toContainText("Choose at least one person to write to.");
  await attorney.click();
  await dialog.getByRole("textbox", { name: "Subject" }).fill("Ibarra sale: everything in one place");
  // Files: each with its name and size, removable, and a file too many is said at once.
  const picker = dialog.locator('input[type="file"]');
  const file = (name: string, text = "x") => ({ name, mimeType: "text/plain", buffer: Buffer.from(text) });
  const files = dialog.getByRole("list", { name: "Files to attach" }).getByRole("listitem");
  await expect(dialog.getByRole("button", { name: "Attach files" })).toBeVisible();
  await picker.setInputFiles([
    file("closing checklist.txt", "An invented checklist"),
    ...Array.from({ length: 10 }, (_, i) => file(`extra ${i}.txt`)),
  ]);
  await expect(files).toHaveCount(11);
  await expect(dialog).toContainText("Attach at most 10 files. Remove some and try again.");
  for (let i = 0; i < 10; i++) {
    await dialog.getByRole("button", { name: `Remove extra ${i}.txt` }).click();
  }
  await expect(dialog).not.toContainText("Attach at most 10 files.");
  await expect(files).toHaveCount(1);
  await expect(files).toContainText("closing checklist.txt");
  await expect(files).toContainText("21 bytes");
  await dialog.getByRole("button", { name: "Create the draft" }).click();
  await expect(notice(page, "The draft is being created in Gmail")).toBeVisible();
  await expect(dialog).toBeHidden();

  // The draft waits in Gmail, with the firm's closing. Nothing was sent.
  await expect(work).toContainText("A draft waits in Closings mailbox", { timeout: 60_000 });
  await expect(work).toContainText("“Ibarra sale: everything in one place”, to tomas.varga@varga-law.example.");
  await expect(page.getByText("Consolidation requested")).toBeVisible();
  await expect(work.getByRole("button", { name: "Start one new conversation…" })).toBeDisabled();
  const drafts = gmailMessages('in:drafts subject:"everything in one place"');
  expect(drafts).toHaveLength(1);
  const draft = JSON.parse(standins(`/gmail/v1/users/me/threads/${drafts[0].threadId}?format=full`));
  expect(draft.messages).toHaveLength(1);
  // As Gmail hands it out, with the line endings of email.
  const [text, ...attachments] = draft.messages[0].payload.parts;
  const body = Buffer.from(text.body.data, "base64url").toString().replaceAll("\r\n", "\n");
  expect(body).toMatch(/^Dear all,\n\nTo keep everything about this matter in one place[\s\S]*\n\nRegards,\n/);
  // The file is on the draft.
  expect(attachments).toHaveLength(1);
  expect(attachments[0]).toMatchObject({
    filename: "closing checklist.txt",
    mimeType: "text/plain",
    body: { size: 21 },
  });
  expect(gmailMessages("in:sent")).toHaveLength(sent);
  const asked = await auditRow(page, "One new conversation was asked for matter");
  await expect(asked).toHaveCount(1);
  await expect(asked).toContainText("with 1 file: closing checklist.txt (21 bytes)");
  await expect(await auditRow(page, "Drafted one new conversation for matter")).toContainText("Nothing was sent.");

  // A person sends the draft from Gmail. The product notices, and the new conversation is the matter's.
  standins("/demo/send-new-conversation", "");
  await eventually(page, url, 200_000, async () => {
    await expect(page.getByText("Consolidation completed")).toBeVisible({ timeout: 2_000 });
  });
  await expect(card(page, "Context and one new conversation")).toContainText("was sent from Gmail by a person");
  const cards = page.locator('[data-slot="card"]').filter({ hasText: "Ibarra sale: everything in one place" });
  await expect(cards.filter({ hasText: "A person began this conversation for the matter, from Lexora." })).toHaveCount(
    1,
  );
  await expect(await auditRow(page, "was sent from Gmail by a person")).toHaveCount(1);
});
