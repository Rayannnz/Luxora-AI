"use client";

import type { ColumnDef } from "@tanstack/react-table";

import { DataTable } from "@/components/data-table";
import { DateTime } from "@/components/date-time";
import type { DataTableFeatures } from "@/lib/data-table-features";

import { StatusBadge } from "../../_components/status-badges";
import type { AuditEvent } from "./data";

const columns: ColumnDef<DataTableFeatures, AuditEvent>[] = [
  {
    accessorKey: "createdAt",
    header: "Time",
    cell: ({ row }) => <DateTime iso={row.original.createdAt} seconds />,
  },
  {
    accessorKey: "actor",
    header: "Actor",
    cell: ({ row }) => (
      <div className="flex items-center gap-2">
        <StatusBadge tone={row.original.actorType === "user" ? "info" : "neutral"}>
          {row.original.actorType === "user" ? "User" : "System"}
        </StatusBadge>
        {row.original.actorType === "user" && <span>{row.original.actor}</span>}
      </div>
    ),
  },
  {
    accessorKey: "event",
    header: "Event",
    cell: ({ row }) => <code className="text-xs">{row.original.event}</code>,
  },
  {
    accessorKey: "resource",
    header: "Resource",
    cell: ({ row }) => <span className="whitespace-nowrap">{row.original.resource}</span>,
  },
  {
    accessorKey: "details",
    header: "Details",
    enableSorting: false,
    cell: ({ row }) => <div className="min-w-48">{row.original.details}</div>,
  },
];

const getRowId = (event: AuditEvent) => event.id;
const searchText = (event: AuditEvent) => [event.actor, event.event, event.resource, event.details].join(" ");

export function AuditTable({ events }: { events: AuditEvent[] }) {
  return (
    <DataTable
      columns={columns}
      data={events}
      getRowId={getRowId}
      searchText={searchText}
      searchPlaceholder="Search the log…"
      emptyMessage="No events."
    />
  );
}
