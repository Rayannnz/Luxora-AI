// The list of bank closing files in the browser: search, filters, order, dates and the Excel file (xlsx.ts). And the form's rules,
// which are those of backend/internal/api/bankfiles.go.
import { addBankFile, saveBankFile } from "./actions.ts";
import { COLUMNS, cellText, columnValues, EMPTY_VIEW, isOpen, matchingFiles, pageOf, valuesOf } from "./bank-files.ts";
import { STATUS_TONES } from "./file-status.ts";
import { BANK_STATUSES, bankFileFormSchema, newBankFileSchema } from "./schema.ts";
import { heading, toXlsx } from "./xlsx.ts";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { createServer } from "node:http";
import { test } from "node:test";
import { crc32 } from "node:zlib";

const contract = new URL("../../../../../../../backend/contract/bank-files.json", import.meta.url);
const [active, closed] = JSON.parse(readFileSync(contract, "utf8"));

const file = (id, changes) => ({ ...active, id, ...changes });
const ids = (files, view) => matchingFiles(files, { ...EMPTY_VIEW, ...view }).map(({ id }) => id);

test("a cell is printed as a person reads it, and an empty one is empty", () => {
  assert.equal(cellText(active, "receivedOn"), "Dec 7, 2026");
  assert.equal(cellText(closed, "monthYear"), "Dec 2026");
  assert.equal(cellText(closed, "receivedOn"), "");
  assert.equal(COLUMNS.length, 14);
});

test("the search looks in every column, for a date in both of its forms, and ignores case", () => {
  const files = [active, closed];
  for (const query of [
    "c - 10421",
    "delgado",
    "first example",
    "quill",
    "refin",
    "payoff",
    "2026-12-18",
    "appraisal",
    "dec 7",
    "2026-12-07",
    " active ",
  ]) {
    assert.deepEqual(ids(files, { query }), [active.id], query);
  }
  for (const query of ["old file", "Dec 2026", "Dec 15"]) assert.deepEqual(ids(files, { query }), [closed.id], query);
  assert.deepEqual(ids(files, { query: "no such thing" }), []);
});

test("open statuses come first in their order, and then the file received last", () => {
  const files = [
    ...[...BANK_STATUSES].reverse().map((status) => file(status, { status })),
    file("older", { status: "Active", receivedOn: "2026-11-30" }),
    file("newer", { status: "Active", receivedOn: "2026-12-08" }),
    file("undated", { status: "Active", receivedOn: null }),
  ];
  const active = ["newer", "Active", "older", "undated"];
  assert.deepEqual(ids(files, {}), ["Scheduled", ...active, "Adjourned", "Hold", "Closed", "Dead"]);
  assert.deepEqual(ids(files, { openOnly: true }), ["Scheduled", ...active, "Adjourned", "Hold"]);
  assert.deepEqual(BANK_STATUSES.filter(isOpen), ["Scheduled", "Active", "Adjourned", "Hold"]);
  assert.deepEqual(ids(files, { status: "Dead" }), ["Dead"]);
  assert.deepEqual(Object.keys(STATUS_TONES), [...BANK_STATUSES]);
});

test("a column sorts both ways with empty cells last, and numbers count as numbers", () => {
  const files = ["C - 9", "", "c - 100", "C - 20"].map((clioNumber, at) => file(String(at), { clioNumber }));
  const sorted = (descending) => ids(files, { sort: { key: "clioNumber", descending } });
  assert.deepEqual(
    [sorted(false), sorted(true)],
    [
      ["0", "3", "2", "1"],
      ["2", "3", "0", "1"],
    ],
  );
  assert.deepEqual(
    files.map(({ id }) => id),
    ["0", "1", "2", "3"],
    "the list it was given stays as it was",
  );
});

test("the status sorts in the order of the list and not of the alphabet, and a date with the undated files last", () => {
  const files = [
    ...["Dead", "Active", "Scheduled", "Hold"].map((status) => file(status, { status, receivedOn: "2026-12-07" })),
    file("late", { status: "Closed", receivedOn: "2026-12-20" }),
    file("undated", { status: "Adjourned", receivedOn: null }),
  ];
  const sorted = (key, descending) => ids(files, { sort: { key, descending } });
  assert.deepEqual(sorted("status", false), ["Scheduled", "Active", "undated", "Hold", "late", "Dead"]);
  assert.deepEqual(sorted("status", true), ["Dead", "late", "Hold", "undated", "Active", "Scheduled"]);
  const [byDate, latest] = [sorted("receivedOn", false), sorted("receivedOn", true)];
  assert.deepEqual([byDate.at(-2), byDate.at(-1)], ["late", "undated"]);
  assert.deepEqual([latest.at(0), latest.at(-1)], ["late", "undated"]);
});

test("filters of several columns work together, and offer each value with its count", () => {
  const files = [
    file("a", { lender: "North Bank", client: "Dana" }),
    file("b", { lender: "North Bank", client: "Lee" }),
    file("c", { lender: "", client: "Dana" }),
  ];
  assert.deepEqual(columnValues(files, "lender"), [
    { value: "North Bank", count: 2 },
    { value: "", count: 1 },
  ]);
  assert.deepEqual(ids(files, { filters: { lender: ["North Bank"], client: ["Dana"] } }), ["a"]);
  assert.deepEqual(ids(files, { filters: { lender: ["North Bank", ""], client: ["Dana"] } }), ["a", "c"]);
  assert.deepEqual(ids(files, { filters: { lender: [] } }).length, 3);
  assert.deepEqual(ids(files, { filters: { receivedOn: ["Dec 7, 2026"] }, query: "lee" }), ["b"]);
});

test("a date range has both ends in it, and a note is never in one", () => {
  const files = ["2026-12-01", "2026-12-31", "2026-02-30", "Waiting", ""].map((titleCtc) =>
    file(titleCtc, { titleCtc }),
  );
  const dated = (start, end) => ids(files, { dateField: "titleCtc", start, end }).sort();
  assert.deepEqual(dated("2026-12-01", "2026-12-31"), ["2026-12-01", "2026-12-31"]);
  assert.deepEqual(dated("2026-12-02", ""), ["2026-12-31"]);
  assert.deepEqual(dated("", "2026-12-30"), ["2026-12-01"]);
  assert.equal(dated("", "").length, 5);
  assert.deepEqual(ids([active, closed], { dateField: "closedOn", start: "2026-12-15", end: "2026-12-15" }), [
    closed.id,
  ]);
});

test("pages have 20 rows, and a page that no longer exists becomes the last one", () => {
  const rows = Array.from({ length: 41 }, (_, at) => at);
  const { rows: last, ...where } = pageOf(rows, 9);
  assert.deepEqual([last, where], [[40], { page: 2, pages: 3, from: 41, to: 41 }]);
  assert.deepEqual(pageOf([], 0), { rows: [], page: 0, pages: 1, from: 0, to: 0 });
});

/** The files inside a ZIP archive that stores them as they are, read from its directory as a program reads it. */
function unzip(bytes) {
  const view = new DataView(bytes.buffer, bytes.byteOffset, bytes.byteLength);
  const text = (from, length) => new TextDecoder().decode(bytes.subarray(from, from + length));
  const end = bytes.length - 22;
  assert.equal(view.getUint32(end, true), 0x06054b50, "the archive ends with its last record");
  const files = {};
  let at = view.getUint32(end + 16, true);
  for (let left = view.getUint16(end + 10, true); left > 0; left--) {
    assert.equal(view.getUint32(at, true), 0x02014b50, "a line of the directory");
    const [size, nameLength, local] = [
      view.getUint32(at + 24, true),
      view.getUint16(at + 28, true),
      view.getUint32(at + 42, true),
    ];
    const name = text(at + 46, nameLength);
    assert.equal(view.getUint32(local, true), 0x04034b50, `${name} begins where the directory says`);
    assert.equal(text(local + 30, nameLength), name);
    const data = bytes.subarray(local + 30 + nameLength, local + 30 + nameLength + size);
    // The checksum is Node's own, not the one that wrote the archive.
    for (const written of [view.getUint32(at + 16, true), view.getUint32(local + 14, true)]) {
      assert.equal(written, crc32(data), `the checksum of ${name}`);
    }
    files[name] = new TextDecoder().decode(data);
    at += 46 + nameLength;
  }
  assert.equal(at, end, "the directory ends where the last record begins");
  return files;
}

test("the Excel file is a workbook: a green heading row with Excel's filter, and the chosen columns only", () => {
  const columns = COLUMNS.filter(({ key }) => ["client", "issues", "receivedOn", "closedOn"].includes(key));
  const typed = file("a", { client: 'Dana "D" Delgado & <Sons>', issues: "two\nlines\u0001", closedOn: null });
  const workbook = unzip(toXlsx([typed], columns));
  assert.deepEqual(Object.keys(workbook), [
    "[Content_Types].xml",
    "_rels/.rels",
    "xl/workbook.xml",
    "xl/_rels/workbook.xml.rels",
    "xl/styles.xml",
    "xl/worksheets/sheet1.xml",
  ]);
  const sheet = workbook["xl/worksheets/sheet1.xml"];
  const cells = [
    ...sheet.matchAll(/<c r="([A-Z]+\d+)" t="inlineStr"( s="1")?><is><t xml:space="preserve">([^<]*)<\/t><\/is><\/c>/g),
  ];
  // The headings as the firm's sheets write them, in the heading's style, in the order of the table. A date is
  // written as Excel sorts it, text is kept whole, and what XML has no place for is left out. An empty cell is no cell.
  assert.deepEqual(
    cells.map(([, at, style, text]) => [at, Boolean(style), text]),
    [
      ["A1", true, "Received On"],
      ["B1", true, "Client"],
      ["C1", true, "Issues"],
      ["D1", true, "Closed On"],
      ["A2", false, "2026-12-07"],
      ["B2", false, "Dana &quot;D&quot; Delgado &amp; &lt;Sons&gt;"],
      ["C2", false, "two\nlines"],
    ],
  );
  assert.equal(sheet.match(/<c /g).length, cells.length, "every cell is one of those");
  assert.ok(sheet.includes('<autoFilter ref="A1:D2"/>'), "Excel's filter covers the list");
  assert.ok(
    sheet.includes('<pane ySplit="1" topLeftCell="A2" activePane="bottomLeft" state="frozen"/>'),
    "the heading stays in view",
  );
  assert.ok(workbook["xl/workbook.xml"].includes("'Bank Closing Status'!$A$1:$D$2"));
  // Style 1 is white bold letters on green.
  const styles = workbook["xl/styles.xml"];
  assert.ok(styles.includes('<font><b/><sz val="11"/><color rgb="FFFFFFFF"/><name val="Calibri"/></font>'));
  assert.ok(styles.includes('<patternFill patternType="solid"><fgColor rgb="FF107C41"/>'));
  assert.ok(
    styles.includes('<xf numFmtId="0" fontId="1" fillId="2" borderId="0" xfId="0" applyFont="1" applyFill="1"/>'),
  );
});

test("Excel runs nothing that a person typed, and the same list gives the same file", () => {
  for (const typed of ["=1+1", "+1", "-1", "@SUM(1)", "\t=HYPERLINK(1)"]) {
    const sheet = unzip(toXlsx([file("a", { issues: typed })], COLUMNS))["xl/worksheets/sheet1.xml"];
    // Text as it was typed, in a cell that is text: only a cell with a formula element is a formula.
    assert.ok(sheet.includes(`<is><t xml:space="preserve">${typed}</t></is>`), typed);
    assert.ok(!sheet.includes("<f>") && !sheet.includes("<f "), typed);
  }
  assert.deepEqual(toXlsx([active, closed], COLUMNS), toXlsx([active, closed], COLUMNS));
  // A list without a file is a heading row, with all fourteen columns up to N.
  const empty = unzip(toXlsx([], COLUMNS))["xl/worksheets/sheet1.xml"];
  assert.ok(empty.includes('<autoFilter ref="A1:N1"/>') && !empty.includes('<row r="2">'));
  assert.deepEqual(["File status", "CLIO number", "Month–year", "Title CTC"].map(heading), [
    "File Status",
    "CLIO Number",
    "Month–Year",
    "Title CTC",
  ]);
});

test("a new file needs four fields and an old one only its address", () => {
  const wrong = (schema, values) =>
    [...new Set(schema.safeParse(values).error?.issues.map(({ path }) => path[0]))].sort();
  const empty = { ...valuesOf(closed), propertyAddress: " ", closedOn: "" };
  assert.deepEqual(wrong(newBankFileSchema, empty), ["client", "lender", "propertyAddress", "receivedOn"]);
  assert.deepEqual(wrong(bankFileFormSchema, empty), ["propertyAddress"]);
  assert.deepEqual(wrong(bankFileFormSchema, valuesOf(closed)), []);

  const limits = { clioNumber: 40, propertyAddress: 300, client: 250, lender: 250, referredBy: 250, fileCategory: 150 };
  Object.assign(limits, { issues: 4000, titleCtc: 250, lenderCtc: 250, remarks: 4000 });
  for (const [field, limit] of Object.entries(limits)) {
    assert.deepEqual(wrong(newBankFileSchema, { ...valuesOf(active), [field]: "x".repeat(limit) }), [], field);
    assert.deepEqual(wrong(newBankFileSchema, { ...valuesOf(active), [field]: "x".repeat(limit + 1) }), [field]);
  }
  for (const closedOn of ["2026-02-30", "0026-12-07", "soon"]) {
    assert.deepEqual(wrong(newBankFileSchema, { ...valuesOf(active), closedOn }), ["closedOn"], closedOn);
  }
  assert.deepEqual(wrong(bankFileFormSchema, { ...valuesOf(active), status: "Open" }), ["status"]);
});

test("the actions send the fields of the form, and a change its version", async () => {
  const requests = [];
  const api = createServer(async (request, response) => {
    let body = "";
    for await (const chunk of request) body += chunk;
    requests.push([request.method, request.url, JSON.parse(body)]);
    response.writeHead(204).end();
  });
  await new Promise((resolve) => api.listen(0, "127.0.0.1", resolve));
  process.env.LUXORA_API_URL = `http://127.0.0.1:${api.address().port}`;
  const values = valuesOf(active);
  assert.deepEqual(await addBankFile({ ...values, firmId: "another" }), { ok: true });
  assert.deepEqual(await saveBankFile("f/1", 3, values), { ok: true });
  assert.equal((await saveBankFile("f-1", "3", values)).ok, false);
  assert.equal((await addBankFile({ ...values, client: "" })).ok, false);
  api.closeAllConnections();
  api.close();
  assert.deepEqual(requests, [
    ["POST", "/v1/bank-files", values],
    ["PUT", "/v1/bank-files/f%2F1", { ...values, version: 3 }],
  ]);
});
