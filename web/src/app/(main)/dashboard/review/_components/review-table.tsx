"use client";

import Link from "next/link";

import type { ColumnDef } from "@tanstack/react-table";

import { DataTable } from "@/components/data-table";
import { DateTime } from "@/components/date-time";
import type { DataTableFeatures } from "@/lib/data-table-features";

import { DueStatusBadge, StatusBadge } from "../../_components/status-badges";
import type { ReviewItem } from "./data";
import { REVIEW_KINDS } from "./review-kinds";

const NONE = <span className="text-muted-foreground">—</span>;

const columns: ColumnDef<DataTableFeatures, ReviewItem>[] = [
  {
    accessorKey: "id",
    header: "Item",
    cell: ({ row }) => (
      <div className="flex max-w-xl min-w-64 flex-col gap-0.5 whitespace-normal">
        <Link href={`/dashboard/review/${row.original.id}`} className="w-fit font-medium underline underline-offset-4">
          {row.original.id}
        </Link>
        <span className="text-sm">{row.original.title}</span>
        {/* Why it waits, so that nobody has to open an item to find out. */}
        <span className="text-muted-foreground text-sm">{row.original.reason}</span>
      </div>
    ),
  },
  {
    accessorKey: "kind",
    header: "Kind",
    cell: ({ row }) => {
      const kind = REVIEW_KINDS[row.original.kind];
      return <StatusBadge tone={kind.tone}>{kind.label}</StatusBadge>;
    },
  },
  {
    id: "matter",
    accessorFn: (item) => item.matter ?? "",
    header: "Matter and person",
    cell: ({ row }) => (
      <div className="flex min-w-40 flex-col gap-0.5">
        <span className="whitespace-nowrap">{row.original.matter ?? NONE}</span>
        <span className="text-muted-foreground text-sm">{row.original.person ?? "Person not known"}</span>
      </div>
    ),
  },
  {
    id: "dueStatus",
    header: "Task",
    enableSorting: false,
    cell: ({ row }) => (row.original.dueStatus ? <DueStatusBadge status={row.original.dueStatus} /> : NONE),
  },
  {
    accessorKey: "createdAt",
    header: "Raised",
    cell: ({ row }) => <DateTime iso={row.original.createdAt} />,
  },
];

const getRowId = (item: ReviewItem) => item.id;
const searchText = (item: ReviewItem) =>
  [item.id, item.title, item.matter, item.person, item.reason, REVIEW_KINDS[item.kind].label].join(" ");

export function ReviewTable({ items }: { items: ReviewItem[] }) {
  return (
    <DataTable
      columns={columns}
      data={items}
      getRowId={getRowId}
      searchText={searchText}
      searchPlaceholder="Search the queue…"
      emptyMessage="Nothing needs review."
    />
  );
}
