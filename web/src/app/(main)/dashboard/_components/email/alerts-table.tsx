"use client";

import { useState } from "react";

import type { ColumnDef } from "@tanstack/react-table";

import { DataTable } from "@/components/data-table";
import type { DataTableFeatures } from "@/lib/data-table-features";

import {
  AgeBadge,
  type AlertRow,
  FromCell,
  MailboxCell,
  OpenCell,
  ReceivedCell,
  StatusCell,
  SubjectCell,
} from "./alert-cells";
import { FilterChips } from "./filter-chips";

const columns: ColumnDef<DataTableFeatures, AlertRow>[] = [
  {
    accessorKey: "receivedAt",
    header: "Received",
    cell: ({ row }) => <ReceivedCell iso={row.original.receivedAt} />,
  },
  {
    accessorKey: "ageMinutes",
    header: "Age",
    cell: ({ row }) => <AgeBadge minutes={row.original.ageMinutes} />,
  },
  {
    id: "from",
    accessorFn: (alert) => (alert.fromName || alert.fromEmail).toLowerCase(),
    header: "From",
    cell: ({ row }) => <FromCell name={row.original.fromName} email={row.original.fromEmail} />,
  },
  {
    id: "subject",
    accessorFn: (alert) => alert.subject.toLowerCase(),
    header: "Subject / Matter",
    cell: ({ row }) => <SubjectCell subject={row.original.subject} matter={row.original.matter} />,
  },
  {
    accessorKey: "mailbox",
    header: "Mailbox",
    cell: ({ row }) => <MailboxCell name={row.original.mailbox} address={row.original.mailboxAddress} />,
  },
  {
    id: "status",
    header: "Status",
    enableSorting: false,
    cell: ({ row }) => <StatusCell followUp={row.original.followUp} minutes={row.original.responseMinutes} />,
  },
  {
    id: "open",
    header: "Open",
    enableSorting: false,
    cell: ({ row }) => <OpenCell alert={row.original} />,
  },
];

const getRowId = (alert: AlertRow) => alert.id;

const searchText = (alert: AlertRow) =>
  [
    alert.fromName,
    alert.fromEmail,
    alert.subject,
    alert.matter?.reference,
    alert.matter?.description,
    alert.mailbox,
    alert.mailboxAddress,
  ].join(" ");

/**
 * The full list of one of the four email lists. `byMailbox` adds a choice of mailbox above it, for a list
 * that holds the mail of several.
 */
export function AlertsTable({
  alerts,
  byMailbox = false,
  emptyMessage,
}: {
  alerts: AlertRow[];
  byMailbox?: boolean;
  emptyMessage: string;
}) {
  const [mailbox, setMailbox] = useState("all");
  const names = [...new Map(alerts.map((alert) => [alert.mailboxId, alert.mailbox])).entries()];
  // The chosen mailbox may have emptied since: the list then shows every mailbox again.
  const chosen = names.some(([id]) => id === mailbox) ? mailbox : "all";
  const shown = chosen === "all" ? alerts : alerts.filter((alert) => alert.mailboxId === chosen);

  return (
    <div className="flex flex-1 flex-col gap-3">
      {byMailbox && names.length > 1 && (
        <FilterChips
          label="Mailbox"
          value={chosen}
          onChange={setMailbox}
          chips={[
            { key: "all", label: "All mailboxes", count: alerts.length },
            ...names.map(([id, name]) => ({
              key: id,
              label: name,
              count: alerts.filter((alert) => alert.mailboxId === id).length,
            })),
          ]}
        />
      )}
      <DataTable
        columns={columns}
        data={shown}
        getRowId={getRowId}
        searchText={searchText}
        searchPlaceholder="Search these emails…"
        emptyMessage={emptyMessage}
      />
    </div>
  );
}
