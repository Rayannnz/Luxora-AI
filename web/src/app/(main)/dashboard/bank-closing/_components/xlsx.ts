// The list as an Excel file (.xlsx), written here without a library: a workbook is a ZIP archive of a few XML files.
import { type Column, type ColumnKey, cellText } from "./bank-files";
import type { BankFile } from "./data";

export const XLSX_TYPE = "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet";

const SHEET = "Bank Closing Status";
/** The heading row: white bold letters on this green, as in the sheets the firm knows. */
const HEADING_GREEN = "FF107C41";

const MAIN = "http://schemas.openxmlformats.org/spreadsheetml/2006/main";
const RELATIONSHIPS = "http://schemas.openxmlformats.org/officeDocument/2006/relationships";
const PACKAGE = "http://schemas.openxmlformats.org/package/2006";
const DECLARATION = '<?xml version="1.0" encoding="UTF-8" standalone="yes"?>\n';

/** Text inside XML. XML has no place for most control characters, and Excel refuses a file that holds one. */
const xml = (text: string) =>
  text
    .replace(/[^\t\n\r\u0020-\uD7FF\uE000-\uFFFD\u{10000}-\u{10FFFF}]/gu, "")
    .replaceAll("&", "&amp;")
    .replaceAll("<", "&lt;")
    .replaceAll(">", "&gt;")
    .replaceAll('"', "&quot;");

/** The letters of a column: A for the first, AA for the 27th. */
const letters = (index: number): string =>
  (index >= 26 ? letters(Math.floor(index / 26) - 1) : "") + String.fromCharCode(65 + (index % 26));

/** "Received on" as "Received On": a heading as the firm's own sheets write it. */
export const heading = (label: string) =>
  label.replace(/(^|[\s–-])(\p{Ll})/gu, (_, before: string, first: string) => before + first.toUpperCase());

/** A cell of the sheet. A date is written as 2026-12-07, which Excel sorts and filters in the order of time. */
const sheetText = (file: BankFile, key: ColumnKey) =>
  key === "receivedOn" || key === "closedOn" ? (file[key] ?? "") : cellText(file, key);

/**
 * A cell that holds text and nothing else. Excel runs no formula from it, whatever a person typed: only a cell with
 * a formula element is one.
 */
const cell = (column: number, row: number, text: string, style = "") =>
  text === ""
    ? ""
    : `<c r="${letters(column)}${row}" t="inlineStr"${style}><is><t xml:space="preserve">${xml(text)}</t></is></c>`;

function sheet(rows: string[][]) {
  const [head, ...body] = rows;
  const last = `${letters(head.length - 1)}${rows.length}`;
  // As wide as the longest text of the column, within reason.
  const widths = head.map((_, column) =>
    Math.min(Math.max(...rows.map((row) => row[column].split("\n")[0].length)) + 4, 60),
  );
  return {
    range: `$A$1:$${letters(head.length - 1)}$${rows.length}`,
    xml: `${DECLARATION}<worksheet xmlns="${MAIN}"><sheetViews><sheetView workbookViewId="0"><pane ySplit="1" topLeftCell="A2" activePane="bottomLeft" state="frozen"/></sheetView></sheetViews><cols>${widths
      .map((width, column) => `<col min="${column + 1}" max="${column + 1}" width="${width}" customWidth="1"/>`)
      .join("")}</cols><sheetData><row r="1">${head
      .map((text, column) => cell(column, 1, text, ' s="1"'))
      .join("")}</row>${body
      .map((row, at) => `<row r="${at + 2}">${row.map((text, column) => cell(column, at + 2, text)).join("")}</row>`)
      .join("")}</sheetData><autoFilter ref="A1:${last}"/></worksheet>`,
  };
}

const STYLES = `${DECLARATION}<styleSheet xmlns="${MAIN}"><fonts count="2"><font><sz val="11"/><name val="Calibri"/></font><font><b/><sz val="11"/><color rgb="FFFFFFFF"/><name val="Calibri"/></font></fonts><fills count="3"><fill><patternFill patternType="none"/></fill><fill><patternFill patternType="gray125"/></fill><fill><patternFill patternType="solid"><fgColor rgb="${HEADING_GREEN}"/><bgColor indexed="64"/></patternFill></fill></fills><borders count="1"><border><left/><right/><top/><bottom/><diagonal/></border></borders><cellStyleXfs count="1"><xf numFmtId="0" fontId="0" fillId="0" borderId="0"/></cellStyleXfs><cellXfs count="2"><xf numFmtId="0" fontId="0" fillId="0" borderId="0" xfId="0"/><xf numFmtId="0" fontId="1" fillId="2" borderId="0" xfId="0" applyFont="1" applyFill="1"/></cellXfs><cellStyles count="1"><cellStyle name="Normal" xfId="0" builtinId="0"/></cellStyles></styleSheet>`;

const CRC_TABLE = Uint32Array.from({ length: 256 }, (_, start) => {
  let value = start;
  for (let bit = 0; bit < 8; bit++) value = value & 1 ? 0xedb88320 ^ (value >>> 1) : value >>> 1;
  return value >>> 0;
});

function crc32(bytes: Uint8Array) {
  let value = 0xffffffff;
  for (const byte of bytes) value = CRC_TABLE[(value ^ byte) & 0xff] ^ (value >>> 8);
  return (value ^ 0xffffffff) >>> 0;
}

type Field = [at: number, value: number, bytes: 2 | 4];

/** One record of a ZIP archive: its numbers, low byte first, and the name of the file after them. */
function record(size: number, name: Uint8Array, fields: Field[]) {
  const out = new Uint8Array(size + name.length);
  const view = new DataView(out.buffer);
  for (const [at, value, bytes] of fields) {
    if (bytes === 2) view.setUint16(at, value, true);
    else view.setUint32(at, value, true);
  }
  out.set(name, size);
  return out;
}

/**
 * A ZIP archive of text files. Every file carries the same date, 1 January 1980, so the same list gives the same
 * bytes. ponytail: the files are stored, not compressed, which is about 150 bytes a cell; CompressionStream with
 * "deflate-raw" if a list ever grows past some ten thousand files.
 */
function zip(files: [name: string, text: string][]) {
  const encoder = new TextEncoder();
  const stored: Uint8Array[] = [];
  const directory: Uint8Array[] = [];
  let at = 0;
  for (const [path, text] of files) {
    const name = encoder.encode(path);
    const data = encoder.encode(text);
    // What a file's own record and its line in the directory both say, from this place on in each.
    const about = (from: number): Field[] => [
      [from, 20, 2], // the version of ZIP that can read it
      [from + 2, 0x0800, 2], // names are UTF-8
      [from + 4, 0, 2], // stored as it is
      [from + 6, 0, 2], // midnight
      [from + 8, 0x0021, 2], // 1 January 1980
      [from + 10, crc32(data), 4],
      [from + 14, data.length, 4],
      [from + 18, data.length, 4],
      [from + 22, name.length, 2],
    ];
    const local = record(30, name, [[0, 0x04034b50, 4], ...about(4)]);
    directory.push(record(46, name, [[0, 0x02014b50, 4], [4, 20, 2], ...about(6), [42, at, 4]]));
    stored.push(local, data);
    at += local.length + data.length;
  }
  const listed = directory.reduce((sum, entry) => sum + entry.length, 0);
  const end = record(22, new Uint8Array(), [
    [0, 0x06054b50, 4],
    [8, files.length, 2],
    [10, files.length, 2],
    [12, listed, 4],
    [16, at, 4],
  ]);
  const out = new Uint8Array(at + listed + end.length);
  let to = 0;
  for (const part of [...stored, ...directory, end]) {
    out.set(part, to);
    to += part.length;
  }
  return out;
}

/** The rows as an Excel file: a green heading row that stays in view, with Excel's own filter on every column. */
export function toXlsx(files: BankFile[], columns: readonly Column[]) {
  const { xml: sheetXml, range } = sheet([
    columns.map(({ label }) => heading(label)),
    ...files.map((file) => columns.map(({ key }) => sheetText(file, key))),
  ]);
  return zip([
    [
      "[Content_Types].xml",
      `${DECLARATION}<Types xmlns="${PACKAGE}/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/><Override PartName="/xl/workbook.xml" ContentType="${XLSX_TYPE}.main+xml"/><Override PartName="/xl/worksheets/sheet1.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/><Override PartName="/xl/styles.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.styles+xml"/></Types>`,
    ],
    [
      "_rels/.rels",
      `${DECLARATION}<Relationships xmlns="${PACKAGE}/relationships"><Relationship Id="rId1" Type="${RELATIONSHIPS}/officeDocument" Target="xl/workbook.xml"/></Relationships>`,
    ],
    [
      "xl/workbook.xml",
      // The name tells Excel that the filter of the sheet is its own filter, as in a file it saved itself.
      `${DECLARATION}<workbook xmlns="${MAIN}" xmlns:r="${RELATIONSHIPS}"><bookViews><workbookView/></bookViews><sheets><sheet name="${SHEET}" sheetId="1" r:id="rId1"/></sheets><definedNames><definedName name="_xlnm._FilterDatabase" localSheetId="0" hidden="1">'${SHEET}'!${range}</definedName></definedNames></workbook>`,
    ],
    [
      "xl/_rels/workbook.xml.rels",
      `${DECLARATION}<Relationships xmlns="${PACKAGE}/relationships"><Relationship Id="rId1" Type="${RELATIONSHIPS}/worksheet" Target="worksheets/sheet1.xml"/><Relationship Id="rId2" Type="${RELATIONSHIPS}/styles" Target="styles.xml"/></Relationships>`,
    ],
    ["xl/styles.xml", STYLES],
    ["xl/worksheets/sheet1.xml", sheetXml],
  ]);
}
