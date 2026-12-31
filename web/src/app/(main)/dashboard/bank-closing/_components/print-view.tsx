"use client";

import { createPortal } from "react-dom";

import { type Column, cellText } from "./bank-files";
import type { BankFile } from "./data";

// globals.css prints only what is in [data-print-root], on one upright sheet. A list needs as many sheets as it has
// rows, turned sideways for its columns. These selectors are more specific than those, so they win.
const SHEETS = `
@page { size: letter landscape; margin: 0.4in; }
@media print {
  html:has([data-bank-print]), html:has([data-bank-print]) body {
    width: auto !important; height: auto !important; overflow: visible !important;
  }
  [data-print-root][data-bank-print] { width: auto !important; height: auto !important; overflow: visible !important; }
}`;

interface PrintViewProps {
  files: BankFile[];
  columns: readonly Column[];
  firmName: string;
}

/** All matching rows on paper, under the firm's name. It is in the page only while the print dialog is open. */
export function PrintView({ files, columns, firmName }: PrintViewProps) {
  return createPortal(
    <div data-print-root data-bank-print className="text-black">
      <style>{SHEETS}</style>
      <h1 className="text-base font-semibold">Bank Closing Status</h1>
      <p className="mb-2 text-[9pt]">{firmName}</p>
      <table className="w-full table-fixed border-collapse text-[7pt] leading-tight">
        <thead>
          <tr>
            {columns.map(({ key, label }) => (
              <th key={key} className="border border-neutral-400 p-1 text-left align-top wrap-anywhere">
                {label}
              </th>
            ))}
          </tr>
        </thead>
        <tbody>
          {files.map((file) => (
            <tr key={file.id} className="break-inside-avoid">
              {columns.map(({ key }) => (
                <td key={key} className="border border-neutral-400 p-1 align-top wrap-anywhere whitespace-pre-line">
                  {cellText(file, key) || "—"}
                </td>
              ))}
            </tr>
          ))}
        </tbody>
      </table>
    </div>,
    document.body,
  );
}
