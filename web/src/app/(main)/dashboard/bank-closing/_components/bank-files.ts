// What the screen does with the list of files in the browser: columns, search, filters and order. The Excel file is
// written in xlsx.ts.
import { formatDate } from "@/lib/utils";

import type { BankFile } from "./data";
import { BANK_STATUSES, type BankFileValues, type BankStatus } from "./schema";

/** The columns in the order of the table. Every key is also a field of a file. */
export const COLUMNS = [
  { key: "status", label: "File status" },
  { key: "clioNumber", label: "CLIO number" },
  { key: "receivedOn", label: "Received on" },
  { key: "propertyAddress", label: "Property address" },
  { key: "client", label: "Client" },
  { key: "lender", label: "Lender" },
  { key: "referredBy", label: "Referred by" },
  { key: "fileCategory", label: "File category" },
  { key: "issues", label: "Issues" },
  { key: "titleCtc", label: "Title CTC" },
  { key: "lenderCtc", label: "Lender CTC" },
  { key: "closedOn", label: "Closed on" },
  { key: "monthYear", label: "Month–year" },
  { key: "remarks", label: "Remarks" },
] as const;

export type Column = (typeof COLUMNS)[number];
export type ColumnKey = Column["key"];

export const DATE_FIELDS = ["receivedOn", "closedOn", "titleCtc", "lenderCtc"] as const satisfies ColumnKey[];
export type DateField = (typeof DATE_FIELDS)[number];

export const PAGE_SIZE = 20;

export const isOpen = (status: BankStatus) => status !== "Closed" && status !== "Dead";

/** "2026-12" as "Dec 2026". */
export const formatMonth = (month: string) =>
  new Intl.DateTimeFormat("en-US", { timeZone: "UTC", month: "short", year: "numeric" }).format(
    new Date(`${month}-01`),
  );

/** A cell as the screen prints it. An empty one is "", which the table shows as a dash. */
export function cellText(file: BankFile, key: ColumnKey): string {
  const value = file[key] ?? "";
  if (value === "") return "";
  if (key === "receivedOn" || key === "closedOn") return formatDate(value);
  return key === "monthYear" ? formatMonth(value) : value;
}

/** What the form starts with for an existing file. */
export function valuesOf({ id: _id, version: _version, monthYear: _monthYear, ...file }: BankFile): BankFileValues {
  return { ...file, receivedOn: file.receivedOn ?? "", closedOn: file.closedOn ?? "" };
}

export interface View {
  query: string;
  /** The status chosen in the panel. */
  status: BankStatus | null;
  openOnly: boolean;
  dateField: DateField;
  /** YYYY-MM-DD or "", both ends included. */
  start: string;
  end: string;
  /** The chosen values of a column, as the table prints them. A column without any is not filtered. */
  filters: Partial<Record<ColumnKey, string[]>>;
  /** Null is the default order. */
  sort: { key: ColumnKey; descending: boolean } | null;
}

export const EMPTY_VIEW: View = {
  query: "",
  status: null,
  openOnly: false,
  dateField: "receivedOn",
  start: "",
  end: "",
  filters: {},
  sort: null,
};

const ISO_DATE = /^\d{4}-\d{2}-\d{2}$/;

/** Whether a text is a real date. JavaScript would read February 30 as March 2. */
function isDate(value: string) {
  if (!ISO_DATE.test(value)) return false;
  const time = Date.parse(value);
  return !Number.isNaN(time) && new Date(time).toISOString().startsWith(value);
}

function inRange(file: BankFile, { dateField, start, end }: View) {
  if (!start && !end) return true;
  const value = file[dateField] ?? "";
  return isDate(value) && (!start || value >= start) && (!end || value <= end);
}

function found(file: BankFile, needle: string) {
  // A date is found as it is printed and as it is typed in a form.
  return COLUMNS.some(({ key }) => `${cellText(file, key)}\n${file[key] ?? ""}`.toLowerCase().includes(needle));
}

const statusRank = (file: BankFile) => BANK_STATUSES.indexOf(file.status);

/** Compares two texts with empty ones last, whichever the direction. */
function compareText(a: string, b: string, descending: boolean) {
  if (a === "" || b === "") return Number(a === "") - Number(b === "");
  const order = a.localeCompare(b, "en", { numeric: true, sensitivity: "base" });
  return descending ? -order : order;
}

function compareBy(key: ColumnKey, descending: boolean) {
  return (a: BankFile, b: BankFile) =>
    key === "status"
      ? (statusRank(a) - statusRank(b)) * (descending ? -1 : 1)
      : compareText(a[key] ?? "", b[key] ?? "", descending);
}

/** Open statuses first, in the order of the list, and in each the file received last first. */
const defaultOrder = (a: BankFile, b: BankFile) =>
  compareBy("status", false)(a, b) || compareBy("receivedOn", true)(a, b);

/** The files that pass the search and every filter, in the chosen order. */
export function matchingFiles(files: BankFile[], view: View): BankFile[] {
  const needle = view.query.trim().toLowerCase();
  const filters = COLUMNS.flatMap(({ key }) => {
    const chosen = view.filters[key];
    return chosen?.length ? [{ key, chosen: new Set(chosen) }] : [];
  });
  const matching = files.filter(
    (file) =>
      (!view.status || file.status === view.status) &&
      (!view.openOnly || isOpen(file.status)) &&
      inRange(file, view) &&
      filters.every(({ key, chosen }) => chosen.has(cellText(file, key))) &&
      (!needle || found(file, needle)),
  );
  matching.sort(defaultOrder);
  return view.sort ? matching.sort(compareBy(view.sort.key, view.sort.descending)) : matching;
}

/** The different values of a column with how many files have each, in the order of the column. */
export function columnValues(files: BankFile[], key: ColumnKey): { value: string; count: number }[] {
  const counts = new Map<string, number>();
  for (const file of [...files].sort(compareBy(key, false))) {
    const value = cellText(file, key);
    counts.set(value, (counts.get(value) ?? 0) + 1);
  }
  return [...counts].map(([value, count]) => ({ value, count }));
}

/** One page of the rows, with the page kept inside what there is. */
export function pageOf<T>(rows: T[], page: number) {
  const pages = Math.max(Math.ceil(rows.length / PAGE_SIZE), 1);
  const current = Math.min(Math.max(page, 0), pages - 1);
  const start = current * PAGE_SIZE;
  const shown = rows.slice(start, start + PAGE_SIZE);
  return { rows: shown, page: current, pages, from: shown.length ? start + 1 : 0, to: start + shown.length };
}
