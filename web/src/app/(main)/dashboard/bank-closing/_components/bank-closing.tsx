"use client";

import { useState } from "react";

import { cn } from "cn";
import { Landmark, Plus } from "lucide-react";
import { flushSync } from "react-dom";

import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { Empty, EmptyContent, EmptyDescription, EmptyHeader, EmptyMedia, EmptyTitle } from "@/components/ui/empty";

import { COLUMNS, type Column, type ColumnKey, EMPTY_VIEW, isOpen, matchingFiles, type View } from "./bank-files";
import type { BankFile } from "./data";
import { ExportDialog, type ExportKind } from "./export-dialog";
import { FileDialog } from "./file-dialog";
import { FilesTable } from "./files-table";
import { PrintView } from "./print-view";
import { BIGGER } from "./size";
import { StatusPanel } from "./status-panel";
import { Toolbar } from "./toolbar";
import { toXlsx, XLSX_TYPE } from "./xlsx";

/** Today in the firm's timezone, as YYYY-MM-DD. */
const today = () => new Intl.DateTimeFormat("en-CA", { timeZone: "America/New_York" }).format(new Date());

function download(name: string, workbook: Uint8Array<ArrayBuffer>) {
  const url = URL.createObjectURL(new Blob([workbook], { type: XLSX_TYPE }));
  const link = document.createElement("a");
  link.href = url;
  link.download = name;
  link.click();
  URL.revokeObjectURL(url);
}

export function BankClosing({ files, firmName }: { files: BankFile[]; firmName: string }) {
  const [view, setView] = useState<View>(EMPTY_VIEW);
  const [page, setPage] = useState(0);
  const [hidden, setHidden] = useState<ColumnKey[]>([]);
  const [panelOpen, setPanelOpen] = useState(true);
  const [exporting, setExporting] = useState<ExportKind | null>(null);
  // What a person chose the last time for a file or a sheet. Until then: the columns of the table.
  const [included, setIncluded] = useState<ColumnKey[] | null>(null);
  const [printing, setPrinting] = useState<Column[] | null>(null);
  const [dialog, setDialog] = useState<{ file?: BankFile; opener: HTMLElement } | null>(null);

  const matching = matchingFiles(files, view);
  const columns = COLUMNS.filter(({ key }) => !hidden.includes(key));

  const change = (part: Partial<View>) => {
    setView((current) => ({ ...current, ...part }));
    setPage(0);
  };
  const hide = (next: ColumnKey[]) => {
    setHidden(next);
    // A filter on a column that nobody sees would hide rows without a reason on the screen.
    change({
      filters: Object.fromEntries(Object.entries(view.filters).filter(([key]) => !next.includes(key as ColumnKey))),
    });
  };
  /** The list leaves the screen with the columns a person chose: as an Excel file, or by the browser's print. */
  const leave = (keys: ColumnKey[]) => {
    const chosen = COLUMNS.filter(({ key }) => keys.includes(key));
    setIncluded(keys);
    if (exporting === "excel") {
      setExporting(null);
      download(`bank-closing-files-${today()}.xlsx`, toXlsx(matching, chosen));
      return;
    }
    // The rows must be in the page before the browser takes its picture of it.
    flushSync(() => {
      setExporting(null);
      setPrinting(chosen);
    });
    window.addEventListener("afterprint", () => setPrinting(null), { once: true });
    window.print();
  };

  const newFile = (
    <Button onClick={(event) => setDialog({ opener: event.currentTarget })}>
      <Plus data-icon="inline-start" />
      New File
    </Button>
  );

  return (
    <div className="flex flex-1 flex-col gap-4">
      <div className="flex flex-wrap items-end justify-between gap-4">
        <div className="space-y-1">
          <h1 className="text-3xl font-semibold tracking-tight">Bank Closing Status</h1>
          <p className="text-muted-foreground text-sm">
            The firm's bank closing files, kept by hand. Everyone in the firm can add and change them.
          </p>
        </div>
        <div className={cn("flex flex-wrap items-center gap-3", BIGGER)}>
          <dl className="flex gap-3">
            {[
              ["Total files", files.length],
              ["Open files", files.filter(({ status }) => isOpen(status)).length],
              ["Matching", matching.length],
            ].map(([label, count]) => (
              <Card key={label} size="sm" className="gap-0 px-4 py-2">
                <dt className="text-muted-foreground text-xs">{label}</dt>
                <dd className="text-lg font-semibold tabular-nums">{count}</dd>
              </Card>
            ))}
          </dl>
          {newFile}
        </div>
      </div>

      {files.length === 0 ? (
        <Card className={cn("flex-1 justify-center", BIGGER)}>
          <Empty className="py-16">
            <EmptyHeader>
              <EmptyMedia variant="icon">
                <Landmark />
              </EmptyMedia>
              <EmptyTitle>There are no bank closing files yet</EmptyTitle>
              <EmptyDescription>Create the first one, and it appears here.</EmptyDescription>
            </EmptyHeader>
            <EmptyContent>{newFile}</EmptyContent>
          </Empty>
        </Card>
      ) : (
        <div
          className={cn(
            // On a narrow screen the panel keeps its height and the table takes the rest.
            "grid flex-1 grid-rows-[auto_1fr] gap-4 lg:grid-rows-1",
            BIGGER,
            panelOpen ? "lg:grid-cols-[14rem_minmax(0,1fr)]" : "lg:grid-cols-[auto_minmax(0,1fr)]",
          )}
        >
          <StatusPanel
            files={files}
            chosen={view.status}
            onChoose={(status) => change({ status })}
            open={panelOpen}
            onOpenChange={setPanelOpen}
          />
          <Card className="min-w-0 gap-0 py-0">
            <Toolbar
              view={view}
              onChange={change}
              onClear={() => change({ ...EMPTY_VIEW, sort: view.sort })}
              hidden={hidden}
              onHiddenChange={hide}
              onExport={setExporting}
            />
            <FilesTable
              files={files}
              matching={matching}
              columns={columns}
              view={view}
              onChange={change}
              page={page}
              onPageChange={setPage}
              onOpen={(file, opener) => setDialog({ file, opener })}
            />
          </Card>
        </div>
      )}

      {dialog && <FileDialog file={dialog.file} files={files} opener={dialog.opener} onClose={() => setDialog(null)} />}
      {exporting && (
        <ExportDialog
          kind={exporting}
          count={matching.length}
          start={included ?? columns.map(({ key }) => key)}
          onClose={() => setExporting(null)}
          onGo={leave}
        />
      )}
      {printing && <PrintView files={matching} columns={printing} firmName={firmName} />}
    </div>
  );
}
