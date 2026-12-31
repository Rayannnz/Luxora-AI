"use client";

import { useState } from "react";

import { ArrowDown, ArrowUp, ListFilter } from "lucide-react";

import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Input } from "@/components/ui/input";
import { Popover, PopoverContent, PopoverDescription, PopoverTitle, PopoverTrigger } from "@/components/ui/popover";

import { type Column, columnValues, type View } from "./bank-files";
import type { BankFile } from "./data";
import { BIGGER } from "./size";

interface ColumnFilterProps {
  column: Column;
  files: BankFile[];
  view: View;
  onChange: (change: Partial<View>) => void;
}

/** A column's heading: it opens the order and the filter of the column. */
export function ColumnFilter({ column, files, view, onChange }: ColumnFilterProps) {
  const chosen = view.filters[column.key] ?? [];
  const descending = view.sort?.key === column.key ? view.sort.descending : null;

  return (
    <Popover>
      <PopoverTrigger asChild>
        <Button variant="ghost" size="sm" className="text-muted-foreground -ml-2.5">
          {column.label}
          {chosen.length > 0 && <span className="sr-only">, filtered</span>}
          {descending !== null && (descending ? <ArrowDown /> : <ArrowUp />)}
          <ListFilter data-icon="inline-end" className={chosen.length > 0 ? "text-primary" : "opacity-60"} />
        </Button>
      </PopoverTrigger>
      <PopoverContent align="start" aria-label={`Filter ${column.label}`} className={BIGGER}>
        <Choices column={column} files={files} view={view} onChange={onChange} />
      </PopoverContent>
    </Popover>
  );
}

/** Only rendered while the filter is open, because it counts the values of every file. */
function Choices({ column: { key, label }, files, view, onChange }: ColumnFilterProps) {
  const [search, setSearch] = useState("");
  const chosen = view.filters[key] ?? [];
  const needle = search.trim().toLowerCase();
  const values = columnValues(files, key).filter(({ value }) => value.toLowerCase().includes(needle));
  const choose = (next: string[]) => onChange({ filters: { ...view.filters, [key]: next } });

  return (
    <>
      <div>
        <PopoverTitle>Filter {label}</PopoverTitle>
        <PopoverDescription>Select one or more values.</PopoverDescription>
      </div>
      <div className="flex gap-2">
        {[false, true].map((descending) => {
          const active = view.sort?.key === key && view.sort.descending === descending;
          return (
            <Button
              key={String(descending)}
              variant={active ? "secondary" : "outline"}
              size="sm"
              className="flex-1"
              aria-pressed={active}
              // Pressed again, the table goes back to its default order.
              onClick={() => onChange({ sort: active ? null : { key, descending } })}
            >
              {descending ? <ArrowDown /> : <ArrowUp />}
              {descending ? "Descending" : "Ascending"}
            </Button>
          );
        })}
      </div>
      <Input
        type="search"
        aria-label={`Search the values of ${label}`}
        placeholder="Search values"
        value={search}
        onChange={(event) => setSearch(event.target.value)}
      />
      <div className="flex max-h-64 flex-col overflow-y-auto p-1">
        {values.map(({ value, count }) => (
          // biome-ignore lint/a11y/noLabelWithoutControl: the checkbox is the control
          <label key={value} className="hover:bg-muted flex items-start gap-2 rounded-md px-1.5 py-1">
            <Checkbox
              className="mt-0.5"
              checked={chosen.includes(value)}
              onCheckedChange={(checked) =>
                choose(checked === true ? [...chosen, value] : chosen.filter((other) => other !== value))
              }
            />
            <span className="line-clamp-2 min-w-0 flex-1 wrap-anywhere">{value || "—"}</span>
            <span className="text-muted-foreground tabular-nums">{count}</span>
          </label>
        ))}
        {values.length === 0 && <p className="text-muted-foreground px-1.5 py-1">No value matches.</p>}
      </div>
      <Button variant="outline" size="sm" disabled={chosen.length === 0} onClick={() => choose([])}>
        Clear filter
      </Button>
    </>
  );
}
