import type { Page } from "@playwright/test";

import { auditRow, card, eventually, expect, notice, standins, test } from "./support";

// Changes the copy: a contact of Clio is taken onto the priority list and removed again, and so are a VIP client and a
// lead source, and
// the last test has a person read one of the two emails that the demo's mailbox holds unread. Until then they are
// only looked at, and stay unread.

const VIP_SUBJECT = "Question about our closing date";
const LEAD_SUBJECT = "New enquiry: purchase of 14 Alder Lane";

/** One of the three figures of the strip above the dashboard's list. */
const figure = async (page: Page, label: string) =>
  Number(
    await page
      .locator("dl > div")
      .filter({ has: page.getByText(label, { exact: true }) })
      .getByRole("definition")
      .first()
      .innerText(),
  );

/** One of the four lists on the dashboard: its tab, which carries the list's count. */
const listTab = (page: Page, name: string) => page.getByRole("tab", { name: new RegExp(`^${name}`) });

test("the dashboard lists each unread, unanswered email once, and each of the four lists narrows it", async ({
  page,
}) => {
  const queue = page.getByRole("tabpanel");
  const emails = queue.getByRole("listitem");
  // The mailbox is checked within a minute of the copy's start. Then the two emails are known.
  test.setTimeout(200_000);
  await eventually(page, "/dashboard/overview", 150_000, async () => {
    await expect(emails.filter({ hasText: VIP_SUBJECT })).toBeVisible({ timeout: 1_000 });
  });
  await expect(page.getByRole("heading", { level: 1 })).toHaveText("Dashboard");
  await expect(page.getByText("Email that is unread and unanswered for 1 hour, from the last 24 hours.")).toBeVisible();

  // Above the list: one mailbox is read, the other is named as not checked, and the day's mail holds at least
  // the two emails that wait. No more of it is unread than arrived.
  expect(await figure(page, "Mailboxes attached")).toBe(1);
  await expect(page.getByText("Connected and checked. 1 more is not being checked.")).toBeVisible();
  const [arrived, unread] = [await figure(page, "Total mails"), await figure(page, "Unread")];
  expect(unread).toBeGreaterThanOrEqual(2);
  expect(arrived).toBeGreaterThanOrEqual(unread);
  await expect(page.getByText("Received in the last 24 hours.")).toBeVisible();

  // Both are in a mailbox of the firm, so the staff's list has both: each once, the longest wait first, and
  // each says which list its sender is on.
  await expect(listTab(page, "Staff Responders")).toHaveAttribute("aria-selected", "true");
  await expect(listTab(page, "Staff Responders")).toContainText("2");
  await expect(emails).toHaveCount(2);
  await expect(emails.nth(0)).toContainText(VIP_SUBJECT);
  await expect(emails.nth(0)).toContainText("Morgan Ellis");
  await expect(emails.nth(0).getByText("VIP", { exact: true })).toBeVisible();
  // She is a client in Clio, and every client with an email address there is a priority contact by itself.
  await expect(emails.nth(0).getByText("Priority", { exact: true })).toBeVisible();
  await expect(emails.nth(1)).toContainText(LEAD_SUBJECT);
  await expect(emails.nth(1).getByText("Lead", { exact: true })).toBeVisible();
  await expect(emails.nth(0).getByRole("link", { name: "Open in Gmail" })).toHaveAttribute(
    "href",
    /^https:\/\/accounts\.google\.com\/AccountChooser\?Email=closings%40example\.com&continue=https%3A%2F%2Fmail\.google\.com%2Fmail%2F/,
  );
  await expect(queue.getByRole("link", { name: "Open Staff Responders" })).toHaveAttribute(
    "href",
    "/dashboard/staff-responders",
  );

  await expect(listTab(page, "VIP Clients")).toContainText("1");
  await listTab(page, "VIP Clients").click();
  await expect(emails).toHaveCount(1);
  await expect(emails).toContainText(VIP_SUBJECT);
  await expect(queue.getByRole("link", { name: "Open VIP Clients" })).toHaveAttribute("href", "/dashboard/vip-clients");

  await expect(listTab(page, "New Client Leads")).toContainText("1");
  await listTab(page, "New Client Leads").click();
  await expect(emails).toHaveCount(1);
  await expect(emails).toContainText(LEAD_SUBJECT);

  // The VIP client's email is the one email of a priority contact: nobody put her on that list, Clio did.
  await expect(listTab(page, "Priority Contacts")).toContainText("1");
  await listTab(page, "Priority Contacts").click();
  await expect(emails).toHaveCount(1);
  await expect(emails).toContainText(VIP_SUBJECT);

  // An email is previewed from the dashboard too.
  await listTab(page, "VIP Clients").click();
  await emails.getByRole("button", { name: /^Preview email/ }).click();
  const dialog = page.getByRole("dialog", { name: VIP_SUBJECT });
  await expect(dialog.getByText("This preview does not mark the email as read in Gmail.")).toBeVisible();
  await dialog.getByRole("button", { name: "Close" }).click();

  // Each mailbox says when Gmail was last asked about it, and one that is not checked says so, twice: a
  // mailbox nobody checks must not look like a mailbox in which nothing waits.
  await expect(
    page.getByRole("main").getByRole("alert").filter({ hasText: "Bank Closings mailbox is not being checked" }),
  ).toContainText("Its emails are not listed until an administrator reconnects it on the Connections page.");
  const mailboxes = page.getByRole("region", { name: "Mailboxes" }).getByRole("listitem");
  const closings = mailboxes.filter({ hasText: /^Closings mailbox/ });
  await expect(closings).toContainText("closings@example.com");
  await expect(closings).toContainText(/Checked \d+:\d+:\d+ [AP]M/);
  await expect(closings).toContainText(/2\s*waiting/);
  await expect(mailboxes.filter({ hasText: "Not being checked" })).toContainText("Bank Closings mailbox");
});

test("an email is previewed from the mailbox, as plain text, and stays on the list", async ({ page }) => {
  await page.goto("/dashboard/vip-clients");
  await expect(page.getByRole("heading", { level: 1 })).toHaveText("VIP Clients");
  const row = page.getByRole("row").filter({ hasText: VIP_SUBJECT });
  await expect(row.getByText("Unread + Unanswered")).toBeVisible();
  await expect(row.getByRole("link", { name: "Open in Gmail" })).toHaveAttribute(
    "href",
    /^https:\/\/accounts\.google\.com\/AccountChooser\?Email=closings%40example\.com&continue=https%3A%2F%2Fmail\.google\.com%2Fmail%2F/,
  );

  await row.getByRole("button", { name: /^Preview email/ }).click();
  const dialog = page.getByRole("dialog", { name: VIP_SUBJECT });
  await expect(dialog.getByText("could you tell us whether the closing is still planned")).toBeVisible();
  await expect(dialog.getByText("This preview does not mark the email as read in Gmail.")).toBeVisible();
  await dialog.getByRole("button", { name: "Close" }).click();

  // Looking at it answered nothing: it is still listed after the next reading of the screen.
  await page.reload();
  await expect(page.getByRole("row").filter({ hasText: VIP_SUBJECT })).toBeVisible();
  // The list of VIP clients opens from the top of the same screen.
  await page.getByRole("button", { name: "VIP clients (1)" }).click();
  await expect(
    page.getByRole("dialog", { name: "VIP clients" }).getByRole("cell", { name: "morgan.ellis@ellis-family.example" }),
  ).toBeVisible();
});

test("the staff's list is searched and narrowed, and the replies say that nothing was answered", async ({ page }) => {
  await page.goto("/dashboard/staff-responders");
  const search = page.getByRole("searchbox", { name: "Search these emails…" });
  await search.fill("alder lane");
  await expect(page.getByRole("row").filter({ hasText: LEAD_SUBJECT })).toBeVisible();
  await expect(page.getByRole("row").filter({ hasText: VIP_SUBJECT })).toBeHidden();
  await search.fill("nobody wrote this");
  await expect(
    page.getByRole("cell", { name: "No email is both unread and unanswered beyond the response window." }),
  ).toBeVisible();

  await page.goto("/dashboard/email-replies");
  await expect(page.getByRole("heading", { level: 1 })).toHaveText("Email Replies");
  await expect(page.getByRole("button", { name: /^Awaiting staff response/ })).toHaveAttribute("aria-pressed", "true");
  const waiting = page.getByRole("row").filter({ hasText: VIP_SUBJECT });
  await expect(waiting.getByText("Nobody of the firm has answered yet.")).toBeVisible();
  // The attorney's answer of 02-reply.spec.ts has a draft in Gmail. A draft is no answer, and the screen says so.
  await page.getByRole("button", { name: /^In progress/ }).click();
  const drafted = page.getByRole("row").filter({ hasText: "Harlow purchase" });
  await expect(drafted.getByText("A draft waits in Gmail. Nothing was sent.")).toBeVisible();
  await page.getByRole("button", { name: /^Completed/ }).click();
  await expect(page.getByRole("row").filter({ hasText: "Harlow purchase" })).toBeHidden();
  await expect(page.getByRole("row").filter({ hasText: VIP_SUBJECT })).toBeHidden();
});

test("the priority contacts are Clio's clients, and another contact is taken from Clio, never typed", async ({
  page,
}) => {
  test.setTimeout(120_000);
  await page.goto("/dashboard/priority-contacts");
  // The list has no box of its own on the screen. Two buttons stand top right, under the two small ones, and
  // the emails have the page.
  await expect(card(page, "Priority contacts")).toHaveCount(0);
  const add = page.getByRole("button", { name: "Add from Clio" });
  const open = page.getByRole("button", { name: /^Priority contacts \(\d+\)$/ });
  const print = await page.getByRole("button", { name: "Print list" }).boundingBox();
  for (const button of [add, open]) {
    expect((await button.boundingBox())?.y ?? 0).toBeGreaterThanOrEqual((print?.y ?? 0) + (print?.height ?? 0));
  }
  // Nobody added them: seven of the demo's clients have an email address in Clio. The eighth address is the
  // title agency, which staff took from Clio. The screen reads the list again by itself.
  await expect(open).toHaveText("Priority contacts (8)", { timeout: 60_000 });
  await open.click();
  const list = page.getByRole("dialog", { name: "Priority contacts" });
  const listed = (name: string) => list.getByRole("row").filter({ hasText: name });
  for (const [name, address] of [
    ["Rosa Ibarra", "rosa@ibarra-family.example"],
    ["Morgan Ellis", "morgan.ellis@ellis-family.example"],
  ]) {
    await expect(listed(name)).toContainText(address);
    // A client follows Clio: it is not removed here.
    await expect(listed(name)).toContainText("Client in Clio");
    await expect(listed(name).getByRole("button")).toHaveCount(0);
  }
  // A client without an email address in Clio is on no list.
  await expect(listed("Sam Whitcombe")).toHaveCount(0);
  await expect(listed("Northgate Title Agency").getByRole("button", { name: "Remove" })).toBeVisible();
  await expect(list.getByRole("button", { name: /^Edit / })).toHaveCount(0);
  await list.getByRole("button", { name: "Close" }).click();

  // Adding is a search of Clio. There is nothing to type a name or an address into.
  await add.click();
  const picker = page.getByRole("dialog", { name: "Add from Clio" });
  await expect(picker.getByRole("textbox")).toHaveCount(0);
  await expect(picker.getByRole("searchbox")).toHaveCount(1);
  const offered = picker.getByRole("list", { name: "Contacts in Clio" }).getByRole("listitem");
  // The four attorneys of the demo, by name. The clients are on the list already and are not offered again.
  await expect(offered).toHaveCount(4);
  await expect(offered.first()).toContainText("Dana Reyes");
  await expect(offered.filter({ hasText: "Rosa Ibarra" })).toHaveCount(0);
  const search = picker.getByRole("searchbox", { name: "Search Clio by name or email address" });
  const nothing = picker.getByText(
    "Clio has no contact with an email address that matches and is not on this list already.",
  );
  await search.fill("whitcombe");
  await picker.getByRole("button", { name: "Search" }).click();
  await expect(nothing).toBeVisible();
  await search.fill("varga");
  await search.press("Enter");
  await expect(offered).toHaveCount(1);
  await expect(offered).toContainText("Tomas Varga");
  await expect(offered).toContainText("tomas.varga@varga-law.example");
  await picker.getByRole("button", { name: "Add Tomas Varga" }).click();
  await expect(notice(page, "Added Tomas Varga")).toBeVisible();
  // On the list now, so no longer offered.
  await expect(nothing).toBeVisible();
  await picker.getByRole("button", { name: "Close" }).click();
  await expect(open).toHaveText("Priority contacts (9)");

  // What staff took from Clio, staff can remove, in the window of the list.
  await open.click();
  await expect(listed("Tomas Varga")).toContainText("tomas.varga@varga-law.example");
  await listed("Tomas Varga").getByRole("button", { name: "Remove" }).click();
  const question = page.getByRole("alertdialog", { name: "Remove Tomas Varga?" });
  await expect(question).toContainText("every address Clio has for it");
  await question.getByRole("button", { name: "Remove" }).click();
  await expect(notice(page, "Removed Tomas Varga")).toBeVisible();
  await expect(listed("Tomas Varga")).toHaveCount(0);
  await list.getByRole("button", { name: "Close" }).click();
  await expect(open).toHaveText("Priority contacts (8)");

  // A VIP client is chosen by the firm, from Clio as well. A client of Clio says that it is one.
  await page.goto("/dashboard/vip-clients");
  const vips = page.getByRole("button", { name: /^VIP clients \(\d+\)$/ });
  await expect(vips).toHaveText("VIP clients (1)");
  await page.getByRole("button", { name: "Add from Clio" }).click();
  await search.fill("ibarra");
  await search.press("Enter");
  await expect(offered).toHaveCount(1);
  await expect(offered).toContainText("Rosa Ibarra · Client");
  await picker.getByRole("button", { name: "Add Rosa Ibarra" }).click();
  await expect(notice(page, "Added Rosa Ibarra")).toBeVisible();
  await picker.getByRole("button", { name: "Close" }).click();
  await expect(vips).toHaveText("VIP clients (2)");
  await vips.click();
  const vipList = page.getByRole("dialog", { name: "VIP clients" });
  await vipList.getByRole("row").filter({ hasText: "Rosa Ibarra" }).getByRole("button", { name: "Remove" }).click();
  await page.getByRole("alertdialog", { name: "Remove Rosa Ibarra?" }).getByRole("button", { name: "Remove" }).click();
  await expect(notice(page, "Removed Rosa Ibarra")).toBeVisible();
  await vipList.getByRole("button", { name: "Close" }).click();
  await expect(vips).toHaveText("VIP clients (1)");

  // The staff's list is of no contacts, so it has neither button. A lead source is still typed in.
  await page.goto("/dashboard/staff-responders");
  await expect(page.getByRole("button", { name: "Print list" })).toBeVisible();
  await expect(page.getByRole("button", { name: /^Add / })).toHaveCount(0);
  await page.goto("/dashboard/new-client-leads");
  await expect(page.getByRole("button", { name: "Lead sources (1)" })).toBeVisible();
  await page.getByRole("button", { name: "Add lead source" }).click();
  const typed = page.getByRole("dialog", { name: "Add lead source" });
  await expect(typed.getByLabel("Name")).toBeVisible();
  await expect(typed.getByLabel("Email address")).toBeVisible();
  await typed.getByRole("button", { name: "Close" }).click();

  for (const line of [
    "Tomas Varga was added to the priority contacts from Clio.",
    "Tomas Varga was removed from the priority contacts.",
    "Rosa Ibarra was added to the VIP clients from Clio.",
    "Rosa Ibarra was removed from the VIP clients.",
  ]) {
    await expect(await auditRow(page, line)).toBeVisible();
  }
});

test("a lead source is typed in, changed and removed, and one address is on the list once", async ({ page }) => {
  await page.goto("/dashboard/new-client-leads");
  const sources = page.getByRole("button", { name: /^Lead sources \(\d+\)$/ });
  await page.getByRole("button", { name: "Add lead source" }).click();
  const add = page.getByRole("dialog", { name: "Add lead source" });
  const submit = add.getByRole("button", { name: "Add lead source" });
  await submit.click();
  await expect(add.getByRole("alert")).toHaveText([
    "Enter the person's name.",
    "Enter an email address, such as name@example.com.",
  ]);
  await add.getByLabel("Name").fill("Referral desk");
  await add.getByLabel("Email address").fill("desk@referrals.example");
  await submit.click();
  await expect(notice(page, "Added Referral desk")).toBeVisible();
  await expect(add).toBeHidden();
  await expect(sources).toHaveText("Lead sources (2)");

  // An address is on the list once, however it is written, and the refusal stands at the field.
  await page.getByRole("button", { name: "Add lead source" }).click();
  await expect(add.getByLabel("Name")).toHaveValue("");
  await add.getByLabel("Name").fill("The same desk");
  await add.getByLabel("Email address").fill("Desk@Referrals.example");
  await submit.click();
  await expect(add.getByRole("alert")).toHaveText("This address is already on this list.");
  await add.getByRole("button", { name: "Close" }).click();
  await expect(sources).toHaveText("Lead sources (2)");

  await sources.click();
  const list = page.getByRole("dialog", { name: "Lead sources" });
  await list.getByRole("button", { name: "Edit Referral desk" }).click();
  const edit = page.getByRole("dialog", { name: "Edit lead source" });
  await expect(edit.getByLabel("Email address")).toHaveValue("desk@referrals.example");
  await edit.getByLabel("Name").fill("Referral office");
  await edit.getByRole("button", { name: "Save" }).click();
  await expect(notice(page, "Saved Referral office")).toBeVisible();
  const changed = list.getByRole("row").filter({ hasText: "desk@referrals.example" });
  await expect(changed).toContainText("Referral office");
  await changed.getByRole("button", { name: "Remove" }).click();
  const question = page.getByRole("alertdialog", { name: "Remove Referral office?" });
  await question.getByRole("button", { name: "Cancel" }).click();
  await expect(changed).toHaveCount(1);
  await changed.getByRole("button", { name: "Remove" }).click();
  await question.getByRole("button", { name: "Remove" }).click();
  await expect(notice(page, "Removed Referral office")).toBeVisible();
  await expect(changed).toHaveCount(0);
  await list.getByRole("button", { name: "Close" }).click();
  await expect(sources).toHaveText("Lead sources (1)");
});

test("the dashboard shows one mailbox when the switcher names one, and says which", async ({ page }) => {
  await page.goto("/dashboard/overview");
  const main = page.getByRole("main");
  const panel = page.getByRole("region", { name: "Mailboxes" });
  const choose = async (from: string, to: RegExp) => {
    await page.getByRole("button", { name: `Mailbox: ${from}` }).click();
    await page.getByRole("menuitemradio", { name: to }).click();
  };
  await expect(main.getByText("All mailboxes", { exact: true })).toBeVisible();
  await expect(panel.getByRole("listitem")).toHaveCount(2);

  // The connected mailbox: its two emails, and nothing about the other mailbox.
  await choose("All mailboxes", /^Closings mailbox/);
  await expect(main.getByText("Mailbox: Closings mailbox", { exact: true })).toBeVisible();
  await expect(listTab(page, "Staff Responders")).toContainText("2");
  await expect(panel.getByRole("listitem")).toHaveCount(1);
  await expect(panel.getByRole("listitem")).toContainText("closings@example.com");
  await expect(main.getByRole("alert")).toHaveCount(0);

  // A mailbox that is not checked lists nothing, and says that this is not good news.
  await choose("Closings mailbox", /^Bank Closings mailbox/);
  await expect(main.getByText("Mailbox: Bank Closings mailbox", { exact: true })).toBeVisible();
  for (const name of ["Staff Responders", "Priority Contacts", "VIP Clients", "New Client Leads"]) {
    await expect(listTab(page, name)).toContainText("None waiting");
  }
  await expect(page.getByRole("tabpanel").getByText("No current unanswered staff emails")).toBeVisible();
  await expect(page.getByRole("tabpanel").getByRole("listitem")).toHaveCount(0);
  // A list on which nothing waits says so in the words of its own screen.
  await listTab(page, "Priority Contacts").click();
  await expect(page.getByRole("tabpanel").getByText("No current priority-contact emails")).toBeVisible();
  await listTab(page, "Staff Responders").click();
  await expect(main.getByRole("alert")).toContainText("Bank Closings mailbox is not being checked");
  await expect(panel.getByRole("listitem")).toHaveText(/Bank Closings mailbox.*Not being checked/);
  await expect(panel.getByText("waiting", { exact: true })).toHaveCount(0);

  // A mailbox that was never connected has nothing to list and no state to show. An earlier file of these
  // tests gave it the name "Intake mailbox".
  await choose("Bank Closings mailbox", /^Intake mailbox/);
  await expect(main.getByText("Mailbox: Intake mailbox", { exact: true })).toBeVisible();
  await expect(main.getByRole("alert")).toContainText("No mailbox is connected");
  await expect(panel).toHaveCount(0);
  await expect(page.getByRole("tablist", { name: "Email lists" })).toBeVisible();
});

test("the dashboard prints every waiting email as a plain table, and only while it prints", async ({ page }) => {
  // The browser's print dialog cannot be driven. In its place: note what the page holds for the printer at the
  // moment it prints, and say that printing has ended.
  await page.addInitScript(() => {
    window.print = () => {
      const sheet = document.querySelector("[data-print-root][data-list-print]");
      const texts = (from: Element, what: string) => [...from.querySelectorAll(what)].map((cell) => cell.textContent);
      (window as unknown as { sheet: unknown }).sheet = sheet && {
        title: sheet.querySelector("p")?.textContent,
        headings: texts(sheet, "th"),
        rows: [...sheet.querySelectorAll("tbody tr")].map((row) => texts(row, "td")),
      };
      window.dispatchEvent(new Event("afterprint"));
    };
  });
  await page.goto("/dashboard/overview");
  await expect(page.getByRole("tabpanel").getByRole("listitem")).toHaveCount(2);
  await expect(page.locator("[data-list-print]")).toHaveCount(0);

  await page.getByRole("button", { name: "Print list" }).click();
  const sheet = await (await page.waitForFunction(() => (window as unknown as { sheet: unknown }).sheet)).jsonValue();
  expect(sheet).toMatchObject({
    title: "Email that is unread and unanswered",
    headings: ["Received", "Age", "From", "Subject", "Matter", "Mailbox"],
  });
  const rows = (sheet as { rows: string[][] }).rows;
  expect(rows).toHaveLength(2);
  const vip = rows.find((row) => row[3] === VIP_SUBJECT);
  expect(vip?.slice(2)).toEqual([
    "Morgan Ellis <morgan.ellis@ellis-family.example>",
    VIP_SUBJECT,
    "—",
    "Closings mailbox",
  ]);
  expect(vip?.[1]).toMatch(/^3h \d+m$/);
  expect(rows.some((row) => row[3] === LEAD_SUBJECT)).toBe(true);
  // The table is gone when the printing is.
  await expect(page.locator("[data-list-print]")).toHaveCount(0);
});

test("desktop alerts are asked for once, and each waiting email is announced once", async ({ page, context }) => {
  // In the place of the browser's own alerts: one that keeps the person's answer for the tab, as a browser keeps
  // it for the site, and notes what it was asked to show.
  const alerts = () => {
    const kept = () => JSON.parse(sessionStorage.getItem("test-alerts") ?? "[]");
    class Alerts {
      static get permission() {
        return sessionStorage.getItem("test-permission") ?? "default";
      }
      static async requestPermission() {
        sessionStorage.setItem("test-permission", "granted");
        return "granted";
      }
      constructor(title: string, options?: { body?: string; tag?: string }) {
        const alert = { title, body: options?.body, tag: options?.tag };
        sessionStorage.setItem("test-alerts", JSON.stringify([...kept(), alert]));
      }
    }
    Object.defineProperty(window, "Notification", { value: Alerts, configurable: true, writable: true });
  };
  await page.addInitScript(alerts);
  const shown = (): Promise<{ title: string; body: string; tag: string }[]> =>
    page.evaluate(() => JSON.parse(sessionStorage.getItem("test-alerts") ?? "[]"));

  await page.goto("/dashboard/overview");
  await expect(page.getByRole("tabpanel").getByRole("listitem")).toHaveCount(2);
  // Nothing is shown before the person allows it.
  expect(await shown()).toEqual([]);
  await page.getByRole("button", { name: "Enable desktop alerts" }).click();
  await expect(page.getByText("Desktop alerts on")).toBeVisible();
  await expect.poll(async () => (await shown()).length).toBe(2);
  const first = await shown();
  expect(first.map(({ title }) => title)).toEqual(Array(2).fill("Unread and unanswered in Closings mailbox"));
  expect(first.map(({ body }) => body).toSorted()).toEqual(
    [`Morgan Ellis: ${VIP_SUBJECT}`, `Website enquiry form: ${LEAD_SUBJECT}`].toSorted(),
  );
  expect(new Set(first.map(({ tag }) => tag)).size).toBe(2);

  // An email is announced the first time this computer sees it listed: not again when the screen reads its
  // list again, and not on the list's own screen.
  await page.reload();
  await expect(page.getByText("Desktop alerts on")).toBeVisible();
  await page.goto("/dashboard/vip-clients");
  await expect(page.getByText("Desktop alerts on")).toBeVisible();
  await expect(page.getByRole("row").filter({ hasText: VIP_SUBJECT })).toBeVisible();
  expect(await shown()).toHaveLength(2);

  // A browser in which the person said no shows that, and no button that could do nothing.
  const blocked = await context.newPage();
  await blocked.addInitScript(() => sessionStorage.setItem("test-permission", "denied"));
  await blocked.addInitScript(alerts);
  await blocked.goto("/dashboard/overview");
  await expect(blocked.getByText("Desktop alerts are blocked in this browser's settings")).toBeVisible();
  await expect(blocked.getByRole("button", { name: "Enable desktop alerts" })).toHaveCount(0);
  expect(await blocked.evaluate(() => sessionStorage.getItem("test-alerts"))).toBeNull();
});

test("an email leaves the dashboard when a person reads it in the mailbox, and the other stays", async ({ page }) => {
  test.setTimeout(200_000);
  await page.goto("/dashboard/overview");
  await expect(listTab(page, "Staff Responders")).toContainText("2");
  const [arrived, unread] = [await figure(page, "Total mails"), await figure(page, "Unread")];
  // A person opens the website's enquiry in Gmail. Nobody answers it.
  expect(standins("/demo/read-enquiry", "")).toContain("was read");

  // The mailbox is checked within a minute, and the screen reads its list again by itself: no reload here.
  const emails = page.getByRole("tabpanel").getByRole("listitem");
  await expect(emails).toHaveCount(1, { timeout: 150_000 });
  await expect(emails).toContainText(VIP_SUBJECT);
  await expect(listTab(page, "Staff Responders")).toContainText("1");
  await expect(listTab(page, "New Client Leads")).toContainText("None waiting");
  await expect(listTab(page, "VIP Clients")).toContainText("1");
  // The strip follows: the same mail arrived, and one email fewer is unread.
  expect(await figure(page, "Unread")).toBe(unread - 1);
  expect(await figure(page, "Total mails")).toBe(arrived);
  await expect(page.getByRole("region", { name: "Mailboxes" }).getByRole("listitem").first()).toContainText(
    /1\s*waiting/,
  );

  // Its own list is empty too, and Email Replies still says that nobody answered: reading is not answering.
  await page.goto("/dashboard/new-client-leads");
  await expect(
    page.getByRole("cell", { name: "No new client lead is both unread and unanswered beyond the response window." }),
  ).toBeVisible();
  await page.goto("/dashboard/email-replies");
  const read = page.getByRole("row").filter({ hasText: LEAD_SUBJECT });
  await expect(read.getByText("Nobody of the firm has answered yet.")).toBeVisible();
});
