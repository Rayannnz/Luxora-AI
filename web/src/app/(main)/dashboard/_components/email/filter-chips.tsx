"use client";

import { cn } from "cn";

export interface Chip {
  key: string;
  label: string;
  count: number;
}

/** A row of choices, each with its count: which mailbox, or which state. One is always chosen. */
export function FilterChips({
  label,
  chips,
  value,
  onChange,
}: {
  label: string;
  chips: Chip[];
  value: string;
  onChange: (key: string) => void;
}) {
  return (
    <fieldset className="flex flex-wrap gap-2">
      <legend className="sr-only">{label}</legend>
      {chips.map((chip) => (
        <button
          key={chip.key}
          type="button"
          aria-pressed={chip.key === value}
          onClick={() => onChange(chip.key)}
          className={cn(
            "bg-card inline-flex h-9 items-center gap-2 rounded-full border px-3.5 text-sm font-medium shadow-xs transition-colors",
            "focus-visible:ring-ring/50 outline-none focus-visible:ring-3",
            chip.key === value ? "border-primary/40 bg-primary/10 text-blue-700 dark:text-blue-300" : "hover:bg-muted",
          )}
        >
          {chip.label}
          <span className="bg-muted text-muted-foreground rounded-full px-2 py-0.5 text-xs tabular-nums">
            {chip.count}
          </span>
        </button>
      ))}
    </fieldset>
  );
}
