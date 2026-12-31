"use client";

import { useState } from "react";

import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";

import { COLUMNS, type ColumnKey } from "./bank-files";

/** The three ways the list leaves the screen. PDF and Print are both the browser's print window. */
export type ExportKind = "excel" | "pdf" | "print";

const WORDS: Record<ExportKind, { title: string; go: string; note: string }> = {
  excel: {
    title: "Excel file",
    go: "Download Excel file",
    note: "The file has a heading row and one row for each file, with Excel's filter on every column.",
  },
  pdf: {
    title: "PDF",
    go: "Save as PDF",
    note: "Your browser's print window opens: choose “Save as PDF” there as the printer. The firm's name stands under the title.",
  },
  print: {
    title: "Print",
    go: "Print",
    note: "Your browser's print window opens. The firm's name stands under the title.",
  },
};

/** What goes out: every file that matches, not the page on the screen. */
const what = (count: number) =>
  count === 0
    ? "No file matches the search and the filters, so only the headings go out."
    : `${count === 1 ? "The 1 file that matches" : `All ${count} files that match`} the search and the filters, in the order of the list.`;

interface ExportDialogProps {
  kind: ExportKind;
  /** How many files match the search and the filters: all of them go out, not the page on the screen. */
  count: number;
  /** The columns ticked at the start. */
  start: ColumnKey[];
  onClose: () => void;
  /** The chosen columns, in the order of the table. */
  onGo: (columns: ColumnKey[]) => void;
}

/** Before the list goes to Excel, to a PDF or to paper, a person chooses which columns go with it. */
export function ExportDialog({ kind, count, start, onClose, onGo }: ExportDialogProps) {
  const [chosen, setChosen] = useState(start);
  const { title, go, note } = WORDS[kind];
  const all = chosen.length === COLUMNS.length;

  return (
    <Dialog open onOpenChange={(open) => !open && onClose()}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>{title}</DialogTitle>
          <DialogDescription>
            {what(count)} {note}
          </DialogDescription>
        </DialogHeader>
        <fieldset className="flex flex-col gap-2">
          <div className="flex items-center justify-between gap-2">
            <legend className="text-sm font-medium">Columns to include</legend>
            <Button
              type="button"
              variant="ghost"
              size="sm"
              onClick={() => setChosen(all ? [] : COLUMNS.map(({ key }) => key))}
            >
              {all ? "Clear all" : "Select all"}
            </Button>
          </div>
          <div className="grid grid-cols-2 gap-x-4 gap-y-0.5">
            {COLUMNS.map(({ key, label }) => (
              // biome-ignore lint/a11y/noLabelWithoutControl: the checkbox is the control
              <label key={key} className="hover:bg-muted flex items-center gap-2 rounded-md px-1.5 py-1 text-sm">
                <Checkbox
                  checked={chosen.includes(key)}
                  onCheckedChange={(checked) =>
                    setChosen(checked === true ? [...chosen, key] : chosen.filter((other) => other !== key))
                  }
                />
                {label}
              </label>
            ))}
          </div>
          {chosen.length === 0 && (
            <p role="alert" className="text-destructive text-sm">
              Choose at least one column.
            </p>
          )}
        </fieldset>
        <DialogFooter>
          <Button type="button" variant="outline" onClick={onClose}>
            Cancel
          </Button>
          <Button
            type="button"
            disabled={chosen.length === 0}
            onClick={() => onGo(COLUMNS.map(({ key }) => key).filter((key) => chosen.includes(key)))}
          >
            {go}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
