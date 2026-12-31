"use client";

import { useOptimistic } from "react";

import { cn } from "cn";

import { Button } from "@/components/ui/button";
import { NativeSelect, NativeSelectOption } from "@/components/ui/native-select";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";

import { toneClasses } from "../../_components/status-badges";
import { useAction } from "../../_components/use-action";
import { saveBankFile } from "./actions";
import { type Column, type ColumnKey, cellText, PAGE_SIZE, pageOf, type View, valuesOf } from "./bank-files";
import { ColumnFilter } from "./column-filter";
import type { BankFile } from "./data";
import { STATUS_TONES } from "./file-status";
import { BANK_STATUSES, type BankStatus } from "./schema";

/** Columns of longer text get room; the others are as wide as what is in them. */
const WIDTHS: Partial<Record<ColumnKey, string>> = {
  propertyAddress: "min-w-56 max-w-72",
  client: "min-w-40 max-w-64",
  lender: "min-w-40 max-w-64",
  referredBy: "min-w-36 max-w-64",
  fileCategory: "min-w-32 max-w-56",
  issues: "min-w-56 max-w-80",
  titleCtc: "min-w-32 max-w-56",
  lenderCtc: "min-w-32 max-w-56",
  remarks: "min-w-56 max-w-80",
};

interface FilesTableProps {
  /** Every file, for the values that a filter offers. */
  files: BankFile[];
  matching: BankFile[];
  columns: readonly Column[];
  view: View;
  onChange: (change: Partial<View>) => void;
  page: number;
  onPageChange: (page: number) => void;
  onOpen: (file: BankFile, opener: HTMLElement) => void;
}

export function FilesTable({ files, matching, columns, view, onChange, page, onPageChange, onOpen }: FilesTableProps) {
  const shown = pageOf(matching, page);
  const pager = (place: "above" | "below") => (
    <nav
      aria-label={`Pages, ${place} the table`}
      className="flex flex-wrap items-center justify-between gap-3 px-4 py-3"
    >
      <span className="text-muted-foreground tabular-nums">
        Showing {shown.from}–{shown.to} of {matching.length}
      </span>
      <div className="flex items-center gap-2">
        <Button variant="outline" size="sm" disabled={shown.page === 0} onClick={() => onPageChange(shown.page - 1)}>
          Previous {PAGE_SIZE}
        </Button>
        <span className="font-medium tabular-nums">
          Page {shown.page + 1} of {shown.pages}
        </span>
        <Button
          variant="outline"
          size="sm"
          disabled={shown.page + 1 >= shown.pages}
          onClick={() => onPageChange(shown.page + 1)}
        >
          Next {PAGE_SIZE}
        </Button>
      </div>
    </nav>
  );

  const ariaSort = (key: ColumnKey) => {
    if (view.sort?.key !== key) return undefined;
    return view.sort.descending ? "descending" : "ascending";
  };

  return (
    <>
      {pager("above")}
      {/* The rows keep to the top. The sideways scrollbar and the lower page buttons stand at the bottom. */}
      <div className="flex flex-1 flex-col border-b *:data-[slot=table-container]:flex-1">
        <Table className="border-t **:data-[slot=table-cell]:px-4 **:data-[slot=table-head]:px-4">
          <TableHeader>
            <TableRow className="bg-muted/60 hover:bg-muted/60">
              {columns.map((column) => (
                <TableHead key={column.key} className="h-11" aria-sort={ariaSort(column.key)}>
                  <ColumnFilter column={column} files={files} view={view} onChange={onChange} />
                </TableHead>
              ))}
            </TableRow>
          </TableHeader>
          <TableBody>
            {shown.rows.map((file) => (
              <TableRow key={file.id}>
                {columns.map(({ key }) => (
                  <TableCell key={key} className="py-3 align-top">
                    {key === "status" ? (
                      <StatusCell file={file} onOpen={onOpen} />
                    ) : (
                      <div
                        className={cn("line-clamp-6 wrap-anywhere", WIDTHS[key] && "whitespace-pre-line", WIDTHS[key])}
                      >
                        {cellText(file, key) || "—"}
                      </div>
                    )}
                  </TableCell>
                ))}
              </TableRow>
            ))}
            {shown.rows.length === 0 && (
              <TableRow>
                <TableCell colSpan={columns.length} className="text-muted-foreground h-24">
                  No file matches the search and the filters.
                </TableCell>
              </TableRow>
            )}
          </TableBody>
        </Table>
      </div>
      {pager("below")}
    </>
  );
}

function StatusCell({ file, onOpen }: { file: BankFile; onOpen: FilesTableProps["onOpen"] }) {
  const { pending, run } = useAction();
  // The new status shows while it is saved, and the old one comes back when the API refuses it.
  const [status, showStatus] = useOptimistic(file.status);

  return (
    <div className="flex w-32 flex-col gap-1.5">
      <NativeSelect
        size="sm"
        aria-label={`Status of ${file.propertyAddress}`}
        className={cn("w-full rounded-lg", toneClasses(STATUS_TONES[status]))}
        value={status}
        disabled={pending}
        onChange={(event) => {
          const next = event.target.value as BankStatus;
          run(
            () => saveBankFile(file.id, file.version, { ...valuesOf(file), status: next }),
            `Status changed to ${next}`,
            { onStart: () => showStatus(next) },
          );
        }}
      >
        {BANK_STATUSES.map((one) => (
          <NativeSelectOption key={one} value={one}>
            {one}
          </NativeSelectOption>
        ))}
      </NativeSelect>
      <Button
        variant="outline"
        size="sm"
        aria-label={`Open file: ${file.propertyAddress}`}
        onClick={(event) => onOpen(file, event.currentTarget)}
      >
        Open file
      </Button>
    </div>
  );
}
