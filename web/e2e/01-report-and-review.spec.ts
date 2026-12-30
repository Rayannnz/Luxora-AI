import {
  auditRow,
  card,
  clioTasks,
  eventually,
  expect,
  firmDate,
  notice,
  patient,
  printed,
  tableWith,
  test,
} from "./support";

// Needs an untouched copy (web/e2e/stack reset), because every decision here is made once a day. It changes: the
// Okafor and Tran items are marked as reviewed, and Helen Brandt's call task is approved and created in Clio.
// The tests run in this order, and a later one needs what an earlier one left.
test.describe.configure({ mode: "serial" });

const REPORT = "/dashboard/daily-report";
const CALL = "Call Helen Brandt - payoff authorization";

test("the daily report shows what the monitor found in the demo's scenario", async ({ page }) => {
  test.setTimeout(150_000);
  // A fresh copy has its first report within a minute.
  await eventually(page, REPORT, 120_000, async () => {
    await expect(page.getByText("Tasks retrieved")).toBeVisible({ timeout: 2_000 });
    await expect(page.getByText("being looked at right now")).toHaveCount(0);
  });

  await expect(page.getByText(`Follow-ups for ${printed(firmDate())}, kept up to date`)).toBeVisible();

  await expect(card(page, "Tasks retrieved")).toHaveText(/^Tasks retrieved7due today/);
  await expect(card(page, "Follow-up tasks kept")).toHaveText("Follow-up tasks kept51 skipped · 0 not processed");
  await expect(card(page, "Responses received").first()).toHaveText("Responses received11 need staff attention");
  await expect(card(page, "Reminders").first()).toHaveText(
    "Reminders10 sent · 1 drafted · 1 held back: staff engaged today",
  );
  await expect(card(page, "Call tasks").first()).toHaveText("Call tasks11 proposed · 0 created · 0 already open");
  await expect(card(page, "Exceptions").first()).toHaveText("Exceptions20 from a failed integration");

  // Each table has its heading row and the lines of the scenario, and no other line.
  const responses = tableWith(page, "What they said").getByRole("row");
  await expect(responses).toHaveCount(2);
  await expect(responses.nth(1)).toContainText(/Okafor sale.*Priya Nair \(Buyer Attorney\).*Needs attention/);

  const reminders = tableWith(page, "Reminder day").getByRole("row");
  await expect(reminders).toHaveCount(2);
  await expect(reminders.nth(1)).toContainText(
    /Dana Reyes \(Seller Attorney\).*Harlow purchase.*signed contract.*2 of 3.*Draft in Gmail.*Task Draft \(Clio\)/,
  );

  const engaged = tableWith(page, "How we know").getByRole("row");
  await expect(engaged).toHaveCount(2);
  await expect(engaged.nth(1)).toContainText(/Ibarra sale.*Tomas Varga/);

  const calls = tableWith(page, "Status").getByRole("row");
  await expect(calls).toHaveCount(2);
  await expect(calls.nth(1)).toContainText(new RegExp(`${CALL}.*Delgado purchase.*Proposed`));
  const [first, second, third] = [-6, -3, -1].map((days) => printed(firmDate(days), false));
  await expect(calls.nth(1)).toContainText(`3 reminder days with no reply: ${first}, ${second} and ${third}.`);

  const exceptions = tableWith(page, "Kind").getByRole("row");
  await expect(exceptions).toHaveCount(3);
  await expect(exceptions.filter({ hasText: "Whitcombe sale" })).toContainText(/Excluded matter.*DEAD/);
  await expect(exceptions.filter({ hasText: "Tran purchase" })).toContainText(/Person unclear.*updated survey/);
});

test("the report leads to the item that waits for a person", async ({ page }) => {
  await page.goto(REPORT);
  await tableWith(page, "Kind")
    .getByRole("row", { name: /Tran purchase/ })
    .getByRole("link")
    .click();

  await expect(page.getByText("It is unclear who a follow-up task is about")).toBeVisible();
  await expect(page.getByRole("definition").filter({ hasText: "Tran purchase" })).toBeVisible();

  await page.getByRole("link", { name: "Back to the queue" }).click();
  await expect(page.getByRole("heading", { level: 1, name: "Review" })).toBeVisible();
});

test("the queue holds the scenario's three items, and its search narrows them", async ({ page }) => {
  await page.goto("/dashboard/review");
  const rows = page.getByRole("table").getByRole("row");
  await expect(rows).toHaveCount(4);
  await expect(rows.filter({ hasText: "Okafor sale" })).toContainText(/Priya Nair replied.*Manual review.*Overdue/);
  await expect(rows.filter({ hasText: "Delgado purchase" })).toContainText(
    /Create a call task for Helen Brandt.*Proposed Clio change.*Due today/,
  );
  await expect(rows.filter({ hasText: "Tran purchase" })).toContainText(/Manual review.*Person not known.*Overdue/);

  const search = page.getByRole("searchbox", { name: "Search the queue…" });
  await search.fill("brandt");
  await expect(rows).toHaveCount(2);
  await expect(rows.nth(1)).toContainText("Delgado purchase");
  await search.fill("nobody of this name");
  await expect(page.getByRole("cell", { name: "Nothing needs review." })).toBeVisible();
});

test("the proposed call task shows its conversation, its evidence and what would be created", async ({ page }) => {
  await page.goto("/dashboard/review");
  await page
    .getByRole("row", { name: /Helen Brandt/ })
    .getByRole("link")
    .click();

  // The whole conversation, oldest first: the request, and the three reminders.
  const emails = card(page, "Email thread").getByRole("listitem");
  await expect(emails).toHaveCount(4);
  for (const [i, days] of [-8, -6, -3, -1].entries()) {
    await expect(emails.nth(i)).toContainText(`${printed(firmDate(days))}, 10:00 AM`);
    await expect(emails.nth(i)).toContainText("helen.brandt@brandt-law.example");
    // Nothing proves which person sent these from the firm's mailbox, and the screen says so (PRD FR-16).
    await expect(emails.nth(i)).toContainText(
      "Sent from closings@example.com — individual sender unknown · mailbox closings@example.com",
    );
  }
  await expect(emails.first()).not.toContainText("following up");
  await expect(emails.last()).toContainText("We are following up on our earlier email.");

  const change = card(page, "Proposed Clio change").filter({ hasText: "Create a task in Clio" });
  await expect(change.getByRole("definition").filter({ hasText: CALL })).toBeVisible();
  await expect(change.getByRole("definition").filter({ hasText: /^High$/ })).toBeVisible();
  // The demo firm works every day of the week, so its next business day is tomorrow.
  await expect(change.getByRole("definition").filter({ hasText: printed(firmDate(1)) })).toBeVisible();
  await expect(change.getByRole("definition").filter({ hasText: "Jordan Lee" })).toBeVisible();
  await expect(change.getByRole("definition").filter({ hasText: "(555) 010-0144" })).toBeVisible();

  // Each Clio field says which record it came from (PRD FR-04).
  await expect(card(page, "Clio fields")).toContainText(/LAW FIRM TELEPHONE\(555\) 010-0144Clio matter \d{4}-\d{5}/);
});

test("an item marked as reviewed leaves the queue for good", async ({ page }) => {
  await page.goto("/dashboard/review");
  await page
    .getByRole("row", { name: /Priya Nair replied/ })
    .getByRole("link")
    .click();
  const heading = page.getByRole("heading", { level: 1 });
  await expect(heading).toHaveText(/^R-\d+$/);
  const id = await heading.innerText();
  // Both sides of the conversation, each marked as what it is.
  const emails = card(page, "Email thread").getByRole("listitem");
  const from = (side: string) => emails.filter({ has: page.getByText(side, { exact: true }) });
  await expect(from("Other party")).toContainText("the signed rider is on its way to you");
  await expect(from("Firm")).toContainText("send us the signed contract rider");

  await page.getByRole("button", { name: "Mark as reviewed" }).click();
  await expect(notice(page, `Marked ${id} as reviewed`)).toBeVisible();
  await expect(page).toHaveURL(/\/dashboard\/review$/);

  await page.reload();
  await expect(page.getByRole("row", { name: /Helen Brandt/ })).toBeVisible();
  await expect(page.getByRole("row", { name: /Priya Nair/ })).toHaveCount(0);
  await expect((await auditRow(page, id)).filter({ hasText: "approval.reviewed" })).toContainText("Alex Morgan");
});

test("a decision on an item that a colleague has just decided is refused, and says why", async ({ page, context }) => {
  await page.goto("/dashboard/review");
  await page
    .getByRole("row", { name: /Tran purchase/ })
    .getByRole("link")
    .click();
  await expect(page.getByRole("button", { name: "Mark as reviewed" })).toBeVisible();
  const colleague = patient(await context.newPage());
  await colleague.goto(page.url());
  await colleague.getByRole("button", { name: "Mark as reviewed" }).click();
  await expect(colleague).toHaveURL(/\/dashboard\/review$/);

  await page.getByRole("button", { name: "Mark as reviewed" }).click();
  await expect(notice(page, "This item was already decided.")).toBeVisible();
  await expect(page).toHaveURL(/\/dashboard\/review$/);
  await expect(page.getByRole("row", { name: /Tran purchase/ })).toHaveCount(0);
});

test("approving the call task creates it once in Clio, and the report and the audit log say so", async ({
  page,
  context,
}) => {
  test.setTimeout(150_000);
  const before = clioTasks();
  expect(before.filter((task) => task.name === CALL)).toEqual([]);
  const original = before.find((task) => task.name === "Follow up with seller attorney re: payoff authorization");

  await page.goto("/dashboard/review");
  await page
    .getByRole("row", { name: /Helen Brandt/ })
    .getByRole("link")
    .click();
  await expect(page.getByRole("button", { name: "Approve" })).toBeVisible();
  const id = await page.getByRole("heading", { level: 1 }).innerText();
  const colleague = patient(await context.newPage());
  await colleague.goto(page.url());

  await page.getByRole("button", { name: "Approve" }).click();
  await expect(notice(page, `Approved ${id}`)).toBeVisible();
  await expect(page).toHaveURL(/\/dashboard\/review$/);
  await page.reload();
  await expect(page.getByRole("heading", { level: 1, name: "Review" })).toBeVisible();
  await expect(page.getByRole("row", { name: /Helen Brandt/ })).toHaveCount(0);

  // Someone who still has the item open approves it a second time.
  await colleague.getByRole("button", { name: "Approve" }).click();
  await expect(notice(colleague, "This item was already decided.")).toBeVisible();

  await expect(async () => {
    expect(clioTasks().filter((task) => task.name === CALL)).toHaveLength(1);
  }).toPass({ timeout: 60_000, intervals: [2_000] });

  // The follow-up is looked at again at once, and then the report no longer says "proposed".
  const line = tableWith(page, "Status").getByRole("row", { name: new RegExp(CALL) });
  await eventually(page, REPORT, 60_000, () => expect(line).toContainText("Created", { timeout: 2_000 }));
  await expect(card(page, "Call tasks").first()).toHaveText("Call tasks10 proposed · 1 created · 0 already open");

  const after = clioTasks();
  const created = after.filter((task) => task.name === CALL);
  expect(created).toHaveLength(1);
  expect(created[0]).toMatchObject({
    priority: "High",
    status: "pending",
    due_at: firmDate(1),
    matter: { id: original?.matter.id },
  });
  expect(created[0].description).toContain("(555) 010-0144");
  // The original task is neither completed nor edited, and nothing else was added.
  expect(after.filter((task) => task.name !== CALL)).toEqual(before);

  const approval = (await auditRow(page, id)).filter({ hasText: "approval.approved" });
  await expect(approval).toHaveCount(1);
  await expect(approval).toContainText("Alex Morgan");
  await expect(await auditRow(page, "clio.create_task")).toHaveCount(1);
  await expect(await auditRow(page, "clio.create_task")).toContainText(id);
});
