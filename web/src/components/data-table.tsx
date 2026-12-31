"use client";

import * as React from "react";

import { type ColumnDef, type PaginationState, type RowData, type SortingState, useTable } from "@tanstack/react-table";
import { ArrowDown, ArrowUp, ArrowUpDown } from "lucide-react";

import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { type DataTableFeatures, dataTableFeatures } from "@/lib/data-table-features";

interface DataTableProps<TData extends RowData> {
  columns: ColumnDef<DataTableFeatures, TData>[];
  data: TData[];
  getRowId: (row: TData) => string;
  /**
   * The text of a row that the search box matches against. Leave it out for a table with no search box.
   * Pass a function declared outside the component, so the filtered rows stay the same between renders.
   */
  searchText?: (row: TData) => string;
  searchPlaceholder?: string;
  emptyMessage?: string;
}

const ARIA_SORT = { asc: "ascending", desc: "descending" } as const;

function SortIcon({ direction }: { direction: false | "asc" | "desc" }) {
  if (direction === "asc") return <ArrowUp data-icon="inline-end" />;
  if (direction === "desc") return <ArrowDown data-icon="inline-end" />;
  return <ArrowUpDown data-icon="inline-end" />;
}

/**
 * The one table every list screen uses: click a column heading to sort, optional search box, paging.
 * It follows the template's tasks table (TanStack Table v9, features from `data-table-features`).
 */
export function DataTable<TData extends RowData>({
  columns,
  data,
  getRowId,
  searchText,
  searchPlaceholder = "Search…",
  emptyMessage = "No results.",
}: DataTableProps<TData>) {
  const [query, setQuery] = React.useState("");
  const [sorting, setSorting] = React.useState<SortingState>([]);
  const [pagination, setPagination] = React.useState<PaginationState>({ pageIndex: 0, pageSize: 10 });

  // ponytail: plain substring search in the browser. Move search to the API when a list can outgrow one page load.
  const needle = query.trim().toLowerCase();
  const rows = React.useMemo(
    () => (searchText && needle ? data.filter((row) => searchText(row).toLowerCase().includes(needle)) : data),
    [data, searchText, needle],
  );

  const table = useTable({
    features: dataTableFeatures,
    data: rows,
    columns,
    state: { sorting, pagination },
    getRowId,
    onSortingChange: setSorting,
    onPaginationChange: setPagination,
  });

  const pageCount = Math.max(table.getPageCount(), 1);
  const currentPage = Math.min(table.state.pagination.pageIndex + 1, pageCount);
  const visibleRows = table.getRowModel().rows;

  return (
    // In a screen that fills the window (a column with flex-1) the table grows with it, and the rows keep to
    // the top. Anywhere else flex-1 does nothing.
    <div className="bg-card flex flex-1 flex-col overflow-hidden rounded-xl border shadow-xs">
      {searchText && (
        <div className="border-b px-4 py-4">
          <Input
            type="search"
            aria-label={searchPlaceholder}
            placeholder={searchPlaceholder}
            value={query}
            onChange={(event) => {
              setQuery(event.target.value);
              setPagination((current) => ({ ...current, pageIndex: 0 }));
            }}
            className="w-full sm:w-64"
          />
        </div>
      )}
      {/* The table's scrolling area takes the room, so a sideways scrollbar stands at the bottom of the box. */}
      <div className="flex flex-1 flex-col *:data-[slot=table-container]:flex-1">
        <Table className="**:data-[slot=table-cell]:px-4 **:data-[slot=table-head]:px-4">
          <TableHeader>
            {table.getHeaderGroups().map((headerGroup) => (
              <TableRow key={headerGroup.id} className="bg-muted/60 hover:bg-muted/60">
                {headerGroup.headers.map((header) => {
                  const label = header.isPlaceholder ? null : <table.FlexRender header={header} />;
                  const sorted = header.column.getIsSorted();

                  return (
                    <TableHead
                      key={header.id}
                      className="text-muted-foreground h-11 font-medium"
                      colSpan={header.colSpan}
                      aria-sort={sorted ? ARIA_SORT[sorted] : undefined}
                    >
                      {label && header.column.getCanSort() ? (
                        <Button
                          variant="ghost"
                          size="sm"
                          className="text-muted-foreground -ml-2.5"
                          onClick={() => header.column.toggleSorting(sorted === "asc")}
                        >
                          {label}
                          <SortIcon direction={sorted} />
                        </Button>
                      ) : (
                        label
                      )}
                    </TableHead>
                  );
                })}
              </TableRow>
            ))}
          </TableHeader>
          <TableBody>
            {visibleRows.length ? (
              visibleRows.map((row) => (
                <TableRow key={row.id}>
                  {row.getVisibleCells().map((cell) => (
                    <TableCell key={cell.id} className="py-3 align-middle whitespace-normal">
                      <table.FlexRender cell={cell} />
                    </TableCell>
                  ))}
                </TableRow>
              ))
            ) : (
              <TableRow>
                <TableCell
                  colSpan={table.getVisibleLeafColumns().length}
                  className="text-muted-foreground h-24 text-center"
                >
                  {emptyMessage}
                </TableCell>
              </TableRow>
            )}
          </TableBody>
        </Table>
      </div>
      <div className="bg-muted/40 flex flex-col gap-3 border-t px-4 py-3 sm:flex-row sm:items-center sm:justify-between">
        <div className="text-muted-foreground text-sm">
          {rows.length} {rows.length === 1 ? "row" : "rows"}
        </div>
        <div className="flex items-center gap-2">
          <span className="mr-2 text-sm font-medium">
            Page {currentPage} of {pageCount}
          </span>
          <Button
            variant="outline"
            size="sm"
            onClick={() => table.previousPage()}
            disabled={!table.getCanPreviousPage()}
          >
            Previous
          </Button>
          <Button variant="outline" size="sm" onClick={() => table.nextPage()} disabled={!table.getCanNextPage()}>
            Next
          </Button>
        </div>
      </div>
    </div>
  );
}
