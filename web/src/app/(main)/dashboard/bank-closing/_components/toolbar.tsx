"use client";

import { CalendarRange, Columns3, FileSpreadsheet, FileText, FilterX, Printer } from "lucide-react";

import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { NativeSelect, NativeSelectOption } from "@/components/ui/native-select";
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover";

import { COLUMNS, type ColumnKey, DATE_FIELDS, type DateField, type View } from "./bank-files";
import type { ExportKind } from "./export-dialog";
import { BIGGER } from "./size";

const SEARCH = "Search CLIO number, address, client, lender, dates, or notes";
const PRESSED =
  "aria-pressed:border-primary/25 aria-pressed:bg-primary/10 aria-pressed:text-blue-700 dark:aria-pressed:text-blue-300";

interface ToolbarProps {
  view: View;
  onChange: (change: Partial<View>) => void;
  onClear: () => void;
  hidden: ColumnKey[];
  onHiddenChange: (hidden: ColumnKey[]) => void;
  /** Each of the three opens the window in which a person chooses the columns that go out. */
  onExport: (kind: ExportKind) => void;
}

export function Toolbar({ view, onChange, onClear, hidden, onHiddenChange, onExport }: ToolbarProps) {
  const dated = view.start !== "" || view.end !== "";

  return (
    <div className="flex flex-wrap items-center gap-2 border-b p-4">
      <Input
        type="search"
        aria-label={SEARCH}
        placeholder={SEARCH}
        value={view.query}
        onChange={(event) => onChange({ query: event.target.value })}
        className="basis-full"
      />
      <Button
        variant="outline"
        className={PRESSED}
        aria-pressed={view.openOnly}
        onClick={() => onChange({ openOnly: !view.openOnly })}
      >
        Open files only
      </Button>
      <Popover>
        <PopoverTrigger asChild>
          <Button
            variant="outline"
            className={dated ? "border-primary/25 bg-primary/10 text-blue-700 dark:text-blue-300" : ""}
          >
            <CalendarRange data-icon="inline-start" />
            Dates
            {dated && <span className="sr-only">, filtered</span>}
          </Button>
        </PopoverTrigger>
        <PopoverContent align="start" aria-label="Dates" className={BIGGER}>
          <Label htmlFor="bank-date-field">Date field</Label>
          <NativeSelect
            id="bank-date-field"
            className="w-full"
            value={view.dateField}
            onChange={(event) => onChange({ dateField: event.target.value as DateField })}
          >
            {DATE_FIELDS.map((key) => (
              <NativeSelectOption key={key} value={key}>
                {COLUMNS.find((column) => column.key === key)?.label}
              </NativeSelectOption>
            ))}
          </NativeSelect>
          <Label htmlFor="bank-date-start">Start date</Label>
          <Input
            id="bank-date-start"
            type="date"
            value={view.start}
            onChange={(event) => onChange({ start: event.target.value })}
          />
          <Label htmlFor="bank-date-end">End date</Label>
          <Input
            id="bank-date-end"
            type="date"
            value={view.end}
            onChange={(event) => onChange({ end: event.target.value })}
          />
          <Button variant="outline" size="sm" disabled={!dated} onClick={() => onChange({ start: "", end: "" })}>
            Clear dates
          </Button>
        </PopoverContent>
      </Popover>
      <Popover>
        <PopoverTrigger asChild>
          <Button variant="outline">
            <Columns3 data-icon="inline-start" />
            Columns {COLUMNS.length - hidden.length}/{COLUMNS.length}
          </Button>
        </PopoverTrigger>
        <PopoverContent align="start" aria-label="Columns" className={`w-56 gap-1 ${BIGGER}`}>
          {COLUMNS.map(({ key, label }) => (
            // biome-ignore lint/a11y/noLabelWithoutControl: the checkbox is the control
            <label key={key} className="hover:bg-muted flex items-center gap-2 rounded-md px-1.5 py-1">
              <Checkbox
                checked={!hidden.includes(key)}
                // The status holds the button that opens the file.
                disabled={key === "status"}
                onCheckedChange={(checked) =>
                  onHiddenChange(checked === true ? hidden.filter((other) => other !== key) : [...hidden, key])
                }
              />
              {label}
            </label>
          ))}
        </PopoverContent>
      </Popover>
      <Button variant="outline" aria-haspopup="dialog" onClick={() => onExport("excel")}>
        <FileSpreadsheet data-icon="inline-start" />
        Excel
      </Button>
      {/* Both end in the browser's print window, which can save as PDF. */}
      <Button variant="outline" aria-haspopup="dialog" onClick={() => onExport("pdf")}>
        <FileText data-icon="inline-start" />
        PDF
      </Button>
      <Button variant="outline" aria-haspopup="dialog" onClick={() => onExport("print")}>
        <Printer data-icon="inline-start" />
        Print
      </Button>
      <Button variant="ghost" onClick={onClear}>
        <FilterX data-icon="inline-start" />
        Clear filters
      </Button>
    </div>
  );
}
