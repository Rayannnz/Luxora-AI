import type { Locator, Page } from "@playwright/test";

import { auditRow, expect, notice, patient, test } from "./support";
import { readFile } from "node:fs/promises";

// Changes the copy: two bank closing files are created, and one of them is changed twice. There is no way to delete one.
// One test downloads an Excel file and "prints"; neither changes the copy. In the last one a colleague changes the
// first file.

const SCREEN = "/dashboard/bank-closing";
const SEARCH = "Search CLIO number, address, client, lender, dates, or notes";
const OAK = "14 Oak Example Street";
const ELM = "9 Elm Sample Avenue";

const row = (page: Page, address: string) => page.getByRole("row").filter({ hasText: address });

/** One of the three numbers at the top of the screen. */
const counter = (page: Page, label: string) =>
  page
    .locator("dl > div")
    .filter({ has: page.getByText(label, { exact: true }) })
    .getByRole("definition");

/** How much bigger than its own size something is shown. Every other screen is shown at 1. */
const shownAt = (target: Locator) =>
  target.evaluate((element) => (element as Element & { currentCSSZoom: number }).currentCSSZoom);

async function create(page: Page, address: string, client: string, lender: string) {
  await page.getByRole("button", { name: "New File" }).first().click();
  const dialog = page.getByRole("dialog", { name: "Create a new bank closing file" });
  await dialog.getByLabel("Received on *").fill("2026-12-07");
  await dialog.getByLabel("Property address *").fill(address);
  await dialog.getByLabel("Client *").fill(client);
  await dialog.getByLabel("Lender *").fill(lender);
  await dialog.getByRole("button", { name: "Create file" }).click();
  await expect(dialog).toBeHidden();
  await expect(row(page, address)).toBeVisible();
}

test("the list starts empty, and a new file says what is missing before it is created", async ({ page }) => {
  await page.goto(SCREEN);
  await expect(page.getByRole("heading", { level: 1 })).toHaveText("Bank Closing Status");
  await expect(page.getByText("There are no bank closing files yet")).toBeVisible();
  await expect(counter(page, "Total files")).toHaveText("0");

  await page.getByRole("button", { name: "New File" }).first().click();
  const dialog = page.getByRole("dialog", { name: "Create a new bank closing file" });
  await expect(dialog.getByLabel("File status")).toHaveValue("Active");
  await dialog.getByRole("button", { name: "Create file" }).click();
  await expect(dialog.getByText("Enter the property address.")).toBeVisible();
  await expect(dialog.getByText("Enter the lender.")).toBeVisible();
  await dialog.getByRole("button", { name: "Cancel" }).click();

  await create(page, OAK, "Dana Delgado", "First Example Bank");
  await create(page, ELM, "Lee Moreno", "Second Example Bank");
  await expect(row(page, OAK)).toContainText("Dec 7, 2026");
  await expect(counter(page, "Total files")).toHaveText("2");
  await expect(counter(page, "Open files")).toHaveText("2");
});

test("a file is found by search and by the filter of a column", async ({ page }) => {
  await page.goto(SCREEN);
  // The firm reads this table all day and found it too small: its boxes are shown bigger than on the other
  // screens. The page's heading is the size it is everywhere.
  await expect(row(page, OAK)).toBeVisible();
  expect(await shownAt(page.getByRole("heading", { level: 1 }))).toBe(1);
  for (const part of [
    row(page, OAK),
    page.getByRole("list", { name: "File status" }),
    counter(page, "Total files"),
    page.getByRole("button", { name: "New File" }),
    page.getByRole("searchbox", { name: SEARCH }),
  ]) {
    expect(await shownAt(part)).toBeCloseTo(1.15, 2);
  }
  // Bigger, and still no wider than the window.
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= document.documentElement.clientWidth)).toBe(
    true,
  );

  const search = page.getByRole("searchbox", { name: SEARCH });
  await search.fill("delgado");
  await expect(row(page, OAK)).toBeVisible();
  await expect(row(page, ELM)).toHaveCount(0);
  await expect(counter(page, "Matching")).toHaveText("1");
  await search.fill("no such thing");
  await expect(page.getByText("No file matches the search and the filters.")).toBeVisible();
  await page.getByRole("button", { name: "Clear filters" }).click();
  await expect(counter(page, "Matching")).toHaveText("2");

  await page.getByRole("columnheader", { name: "Lender", exact: true }).getByRole("button").click();
  const filter = page.getByRole("dialog", { name: "Filter Lender" });
  await expect(filter.getByText("Select one or more values.")).toBeVisible();
  // What opens out of the table is as big as the table.
  expect(await shownAt(filter)).toBeCloseTo(1.15, 2);
  await filter.getByRole("checkbox", { name: /Second Example Bank/ }).click();
  await page.keyboard.press("Escape");
  await expect(row(page, ELM)).toBeVisible();
  await expect(row(page, OAK)).toHaveCount(0);
  await page.getByRole("button", { name: "Clear filters" }).click();
  await expect(row(page, OAK)).toBeVisible();
});

test("a status is changed in the row, and Open files only leaves a closed file out", async ({ page }) => {
  await page.goto(SCREEN);
  await page.getByRole("combobox", { name: `Status of ${ELM}` }).selectOption("Closed");
  await expect(notice(page, "Status changed to Closed")).toBeVisible();
  await expect(counter(page, "Open files")).toHaveText("1");
  await expect(page.getByRole("button", { name: "Closed 1" })).toBeVisible();

  await page.getByRole("button", { name: "Open files only" }).click();
  await expect(row(page, ELM)).toHaveCount(0);
  await expect(row(page, OAK)).toBeVisible();
  await page.getByRole("button", { name: "Clear filters" }).click();

  // It was saved, and not only shown.
  await page.reload();
  await expect(page.getByRole("combobox", { name: `Status of ${ELM}` })).toHaveValue("Closed");
});

test("a file is edited, its month comes from the closing date, and the audit log names no value", async ({ page }) => {
  await page.goto(SCREEN);
  await row(page, ELM)
    .getByRole("button", { name: /Open file/ })
    .click();
  const dialog = page.getByRole("dialog", { name: "Edit bank closing file" });
  await expect(dialog.getByText(`${ELM} · Add notes or update any field, then save your changes.`)).toBeVisible();
  await dialog.getByLabel("Closed on").fill("2026-12-15");
  await expect(dialog.getByLabel("Month–year")).toHaveValue("Dec 2026");
  await dialog.getByLabel("Remarks").fill("Recorded by the county.");
  await dialog.getByRole("button", { name: "Save changes" }).click();
  await expect(notice(page, "Changes saved")).toBeVisible();
  await expect(dialog).toBeHidden();
  await expect(row(page, ELM)).toContainText("Dec 15, 2026");
  await expect(row(page, ELM)).toContainText("Recorded by the county.");

  const line = await auditRow(page, "Closed on, Remarks");
  await expect(line).toHaveCount(1);
  await expect(line).not.toContainText("Recorded by the county.");
});

test("the list goes to Excel, to a PDF and to paper with the columns a person chose, under the firm's name", async ({
  page,
}) => {
  // The browser's print window cannot be driven. In its place: note what the page holds for the printer at the
  // moment it prints, and say that printing has ended.
  await page.addInitScript(() => {
    window.print = () => {
      const sheet = document.querySelector("[data-print-root][data-bank-print]");
      const texts = (from: Element, what: string) => [...from.querySelectorAll(what)].map((cell) => cell.textContent);
      (window as unknown as { sheet: unknown }).sheet = sheet && {
        title: sheet.querySelector("h1")?.textContent,
        firm: sheet.querySelector("p")?.textContent,
        headings: texts(sheet, "th"),
        rows: [...sheet.querySelectorAll("tbody tr")].map((row) => texts(row, "td")),
      };
      window.dispatchEvent(new Event("afterprint"));
    };
  });
  const printedSheet = async () => {
    const sheet = await (await page.waitForFunction(() => (window as unknown as { sheet: unknown }).sheet)).jsonValue();
    await page.evaluate(() => {
      (window as unknown as { sheet: unknown }).sheet = null;
    });
    return sheet as { title: string; firm: string; headings: string[]; rows: string[][] };
  };
  await page.goto(SCREEN);
  await expect(row(page, OAK)).toBeVisible();

  // Excel. Every column is ticked, as the table shows them all. Without a column nothing goes out.
  await page.getByRole("button", { name: "Excel", exact: true }).click();
  const excel = page.getByRole("dialog", { name: "Excel file" });
  await expect(excel).toContainText("All 2 files that match the search and the filters");
  await expect(excel.getByRole("checkbox")).toHaveCount(14);
  await expect(excel.getByRole("checkbox", { checked: true })).toHaveCount(14);
  await excel.getByRole("button", { name: "Clear all" }).click();
  await expect(excel.getByText("Choose at least one column.")).toBeVisible();
  await expect(excel.getByRole("button", { name: "Download Excel file" })).toBeDisabled();
  for (const column of ["Client", "Closed on", "File status", "Property address"]) {
    await excel.getByRole("checkbox", { name: column, exact: true }).click();
  }
  const [download] = await Promise.all([
    page.waitForEvent("download"),
    excel.getByRole("button", { name: "Download Excel file" }).click(),
  ]);
  await expect(excel).toBeHidden();
  expect(download.suggestedFilename()).toMatch(/^bank-closing-files-\d{4}-\d{2}-\d{2}\.xlsx$/);
  // A workbook is a ZIP archive, and ours stores its files as they are: the sheet can be read in it.
  const workbook = (await readFile(await download.path())).toString("utf8");
  expect(workbook.startsWith("PK")).toBe(true);
  const cells = (rowNumber: number) =>
    [
      ...workbook.matchAll(
        new RegExp(`<c r="[A-Z]+${rowNumber}" t="inlineStr"(?: s="1")?><is><t xml:space="preserve">([^<]*)</t>`, "g"),
      ),
    ].map(([, text]) => text);
  // The chosen columns in the order of the table, with the headings as the firm's sheets write them.
  expect(cells(1)).toEqual(["File Status", "Property Address", "Client", "Closed On"]);
  // Open files first: Oak Street, which has no closing date, and then Elm Avenue with its date as Excel sorts it.
  expect(cells(2).slice(0, 2)).toEqual(["Active", OAK]);
  expect(cells(3).slice(0, 2)).toEqual(["Closed", ELM]);
  expect(cells(3)[3]).toBe("2026-12-15");
  expect(workbook).toContain('<autoFilter ref="A1:D3"/>');
  expect(workbook).toContain('<fgColor rgb="FF107C41"/>');
  expect(workbook).not.toContain("Recorded by the county.");

  // PDF: the window starts with what was chosen the last time. One more column, and the sheet names the firm.
  await page.getByRole("button", { name: "PDF", exact: true }).click();
  const pdf = page.getByRole("dialog", { name: "PDF" });
  await expect(pdf.getByText("choose “Save as PDF” there as the printer")).toBeVisible();
  await expect(pdf.getByRole("checkbox", { checked: true })).toHaveCount(4);
  await pdf.getByRole("checkbox", { name: "Remarks", exact: true }).click();
  await pdf.getByRole("button", { name: "Save as PDF" }).click();
  const sheet = await printedSheet();
  expect(sheet).toMatchObject({
    title: "Bank Closing Status",
    firm: "Sample Law Firm",
    headings: ["File status", "Property address", "Client", "Closed on", "Remarks"],
  });
  expect(sheet.rows).toHaveLength(2);
  expect(sheet.rows[0].slice(0, 2)).toEqual(["Active", OAK]);
  expect([sheet.rows[1][0], sheet.rows[1][1], sheet.rows[1][3], sheet.rows[1][4]]).toEqual([
    "Closed",
    ELM,
    "Dec 15, 2026",
    "Recorded by the county.",
  ]);
  await expect(pdf).toBeHidden();
  // The sheet is gone when the printing is.
  await expect(page.locator("[data-bank-print]")).toHaveCount(0);

  // Print: what goes out is what matches, and the window says how much that is.
  await page.getByRole("searchbox", { name: SEARCH }).fill("delgado");
  await expect(row(page, ELM)).toHaveCount(0);
  await page.getByRole("button", { name: "Print", exact: true }).click();
  const print = page.getByRole("dialog", { name: "Print" });
  await expect(print).toContainText("The 1 file that matches the search and the filters");
  await print.getByRole("button", { name: "Print", exact: true }).click();
  const one = await printedSheet();
  expect(one.firm).toBe("Sample Law Firm");
  expect(one.headings).toHaveLength(5);
  expect(one.rows.map((cells) => cells[1])).toEqual([OAK]);
});

test("the table is sorted by a column, narrowed by its dates, and shown without a column", async ({ page }) => {
  await page.goto(SCREEN);
  const addresses = page.getByRole("button", { name: /^Open file: / });
  const shown = () => addresses.evaluateAll((all) => all.map((one) => one.getAttribute("aria-label")));
  // The open file first, and then the closed one.
  await expect.poll(shown).toEqual([`Open file: ${OAK}`, `Open file: ${ELM}`]);

  const client = page.getByRole("columnheader", { name: /^Client/ });
  await client.getByRole("button").click();
  const filter = page.getByRole("dialog", { name: "Filter Client" });
  await filter.getByRole("button", { name: "Descending" }).click();
  await expect(client).toHaveAttribute("aria-sort", "descending");
  await expect.poll(shown).toEqual([`Open file: ${ELM}`, `Open file: ${OAK}`]);
  // Pressed again, the table is in its own order.
  await filter.getByRole("button", { name: "Descending" }).click();
  await expect.poll(shown).toEqual([`Open file: ${OAK}`, `Open file: ${ELM}`]);
  await page.keyboard.press("Escape");

  await page.getByRole("button", { name: "Dates" }).click();
  const dates = page.getByRole("dialog", { name: "Dates" });
  await dates.getByLabel("Date field").selectOption("Closed on");
  await dates.getByLabel("Start date").fill("2026-12-15");
  await dates.getByLabel("End date").fill("2026-12-15");
  await expect.poll(shown).toEqual([`Open file: ${ELM}`]);
  await dates.getByLabel("Start date").fill("2026-12-16");
  await expect(page.getByText("No file matches the search and the filters.")).toBeVisible();
  await dates.getByRole("button", { name: "Clear dates" }).click();
  await expect.poll(shown).toHaveLength(2);
  await page.keyboard.press("Escape");

  await page.getByRole("button", { name: "Columns 14/14" }).click();
  await page.getByRole("dialog", { name: "Columns" }).getByRole("checkbox", { name: "Lender", exact: true }).click();
  await expect(page.getByRole("columnheader", { name: "Lender", exact: true })).toHaveCount(0);
  await expect(page.getByRole("button", { name: "Columns 13/14" })).toBeVisible();
  // A hidden column is still searched.
  await page.keyboard.press("Escape");
  await page.getByRole("searchbox", { name: SEARCH }).fill("second example");
  await expect.poll(shown).toEqual([`Open file: ${ELM}`]);
});

test("two people change one file: the second is told, loses nothing they typed and overwrites nothing", async ({
  page,
  context,
}) => {
  test.setTimeout(60_000);
  const edit = page.getByRole("dialog", { name: "Edit bank closing file" });
  await page.goto(SCREEN);
  const late = patient(await context.newPage());
  await late.goto(SCREEN);
  await expect(row(late, OAK)).toBeVisible();
  await page.getByRole("button", { name: `Open file: ${OAK}` }).click();
  await edit.getByLabel("Remarks").fill("Typed while a colleague was faster.");

  const colleague = patient(await context.newPage());
  await colleague.goto(SCREEN);
  await colleague.getByRole("button", { name: `Open file: ${OAK}` }).click();
  await colleague.getByRole("dialog").getByLabel("Issues").fill("The survey is missing.");
  await colleague.getByRole("dialog").getByRole("button", { name: "Save changes" }).click();
  await expect(notice(colleague, "Changes saved")).toBeVisible();

  await edit.getByRole("button", { name: "Save changes" }).click();
  await expect(edit.getByRole("alert").filter({ hasText: "Someone else saved this file first" })).toBeVisible();
  await expect(edit.getByRole("button", { name: "Save changes" })).toBeDisabled();
  await expect(edit.getByLabel("Remarks")).toHaveValue("Typed while a colleague was faster.");
  await edit.getByRole("button", { name: "Cancel" }).click();
  await expect(row(page, OAK)).toContainText("The survey is missing.");
  await expect(row(page, OAK)).not.toContainText("Typed while a colleague was faster.");

  // The same for a status in the table: it goes back to what it is.
  await late.getByRole("combobox", { name: `Status of ${OAK}` }).selectOption("Dead");
  await expect(
    notice(
      late,
      "Someone else saved this file first, so your change was not saved. The screen now has the newer file.",
    ),
  ).toBeVisible();
  await expect(late.getByRole("combobox", { name: `Status of ${OAK}` })).toHaveValue("Active");
  await expect(row(late, OAK)).toContainText("The survey is missing.");
});
