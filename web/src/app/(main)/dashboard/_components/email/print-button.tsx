"use client";

import { useState } from "react";

import { Printer } from "lucide-react";
import { createPortal } from "react-dom";

import { Button } from "@/components/ui/button";

// globals.css prints only what is in [data-print-root], on one upright sheet. A list needs as many sheets as it
// has rows, turned sideways for its columns. These selectors are more specific than those, so they win.
const SHEETS = `
@page { size: letter landscape; margin: 0.4in; }
@media print {
  html:has([data-list-print]), html:has([data-list-print]) body {
    width: auto !important; height: auto !important; overflow: visible !important;
  }
  [data-print-root][data-list-print] { width: auto !important; height: auto !important; overflow: visible !important; }
}`;

/**
 * Prints a list as a plain table: every row, whatever page of it the screen shows. The table is in the page
 * only while the print dialog is open. "Save as PDF" in that dialog makes the PDF.
 */
export function PrintButton({ title, headings, rows }: { title: string; headings: string[]; rows: string[][] }) {
  const [printing, setPrinting] = useState(false);

  const print = () => {
    setPrinting(true);
    window.addEventListener("afterprint", () => setPrinting(false), { once: true });
    // After React has put the table into the page.
    requestAnimationFrame(() => window.print());
  };

  return (
    <>
      <Button variant="outline" size="sm" onClick={print}>
        <Printer data-icon="inline-start" />
        Print list
      </Button>
      {printing &&
        createPortal(
          <div data-print-root data-list-print className="text-black">
            <style>{SHEETS}</style>
            <p className="mb-2 text-base font-semibold">{title}</p>
            {rows.length === 0 ? (
              <p className="text-[9pt]">Nothing is listed.</p>
            ) : (
              <table className="w-full border-collapse text-[8pt] leading-tight">
                <thead>
                  <tr>
                    {headings.map((heading) => (
                      <th key={heading} className="border border-neutral-400 p-1 text-left align-top">
                        {heading}
                      </th>
                    ))}
                  </tr>
                </thead>
                <tbody>
                  {rows.map((row) => (
                    <tr key={row.join("\u0000")} className="break-inside-avoid">
                      {headings.map((heading, at) => (
                        <td key={heading} className="border border-neutral-400 p-1 align-top wrap-anywhere">
                          {row[at] ? row[at] : "—"}
                        </td>
                      ))}
                    </tr>
                  ))}
                </tbody>
              </table>
            )}
          </div>,
          document.body,
        )}
    </>
  );
}
