import { cn } from "cn";
import { PanelLeftClose, PanelLeftOpen } from "lucide-react";

import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";

import { TONE_TEXT } from "../../_components/status-badges";
import type { BankFile } from "./data";
import { STATUS_TONES } from "./file-status";
import { BANK_STATUSES, type BankStatus } from "./schema";

interface StatusPanelProps {
  files: BankFile[];
  chosen: BankStatus | null;
  onChoose: (status: BankStatus | null) => void;
  open: boolean;
  onOpenChange: (open: boolean) => void;
}

/** The statuses with how many files have each. Choosing one shows its files. */
export function StatusPanel({ files, chosen, onChoose, open, onOpenChange }: StatusPanelProps) {
  return (
    <Card className={cn("gap-3 p-3", !open && "w-fit")}>
      <div className="flex items-center justify-between gap-2">
        {open && <h2 className="px-2 text-sm font-medium">File status</h2>}
        <Button
          variant="ghost"
          size="icon-sm"
          aria-expanded={open}
          aria-label={open ? "Collapse the file status panel" : "Show the file status panel"}
          onClick={() => onOpenChange(!open)}
        >
          {open ? <PanelLeftClose /> : <PanelLeftOpen />}
        </Button>
      </div>
      {open && (
        <>
          <ul aria-label="File status" className="flex flex-col gap-0.5">
            {[null, ...BANK_STATUSES].map((status) => (
              <li key={status ?? "all"}>
                <button
                  type="button"
                  aria-pressed={chosen === status}
                  onClick={() => onChoose(status)}
                  className="hover:bg-muted focus-visible:ring-ring/50 aria-pressed:bg-primary/10 flex w-full items-center gap-2 rounded-lg px-2 py-1.5 text-left outline-none focus-visible:ring-3 aria-pressed:font-medium aria-pressed:text-blue-700 dark:aria-pressed:text-blue-300"
                >
                  {status && (
                    <span
                      aria-hidden="true"
                      className={cn("size-2 rounded-full bg-current", TONE_TEXT[STATUS_TONES[status]])}
                    />
                  )}
                  <span className="flex-1">{status ?? "All statuses"}</span>{" "}
                  <span className="tabular-nums">
                    {status ? files.filter((file) => file.status === status).length : files.length}
                  </span>
                </button>
              </li>
            ))}
          </ul>
          <p className="text-muted-foreground px-2 text-xs">
            Open files include Scheduled, Active, Adjourned, and Hold.
          </p>
        </>
      )}
    </Card>
  );
}
