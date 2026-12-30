"use client";

import Link from "next/link";

import type { ColumnDef } from "@tanstack/react-table";

import { DataTable } from "@/components/data-table";
import { DateTime } from "@/components/date-time";
import type { DataTableFeatures } from "@/lib/data-table-features";

import { StatusBadge } from "../../_components/status-badges";
import type { Conversation } from "./data";
import { CONFIDENCE_WORDS, hiddenText, STATUS_WORDS } from "./words";

const NONE = <span className="text-muted-foreground">—</span>;

/** The first few of a list, each text once, and how many more there are. Two conversations often share a subject. */
function Few({ items, max = 2 }: { items: string[]; max?: number }) {
  const distinct = [...new Set(items)];
  if (distinct.length === 0) return NONE;
  return (
    <div className="flex min-w-48 flex-col gap-0.5 text-sm whitespace-normal">
      {distinct.slice(0, max).map((item) => (
        <span key={item} className="break-words">
          {item}
        </span>
      ))}
      {distinct.length > max ? <span className="text-muted-foreground">and {distinct.length - max} more</span> : null}
    </div>
  );
}

/** Who of the firm wrote: a name where one is proven, otherwise the address the email was sent from. */
const senderNames = (conversation: Conversation): string[] =>
  conversation.senders.map((by) => (by.how === "automatic" ? "Lexora" : by.name || by.address));

const columns: ColumnDef<DataTableFeatures, Conversation>[] = [
  {
    accessorKey: "matter",
    header: "Matter",
    cell: ({ row }) => (
      <div className="flex max-w-xl min-w-64 flex-col gap-0.5 whitespace-normal">
        <Link
          href={`/dashboard/conversations/${row.original.matterId}`}
          className="w-fit font-medium underline underline-offset-4"
        >
          {row.original.matter}
        </Link>
        <span className="text-sm">{row.original.client || "Client not named in Clio"}</span>
        {/* Why it is listed where it is, so that nobody has to open a matter to find out. */}
        <span className="text-muted-foreground text-sm">{row.original.reason}</span>
      </div>
    ),
  },
  {
    accessorKey: "threads",
    header: "Conversations",
    cell: ({ row }) => (
      <div className="flex flex-col gap-0.5">
        <span className="tabular-nums">{row.original.threads}</span>
        {row.original.hidden > 0 ? (
          <span className="text-muted-foreground text-sm">{hiddenText(row.original.hidden)}</span>
        ) : null}
      </div>
    ),
  },
  {
    id: "subjects",
    header: "Subjects",
    enableSorting: false,
    cell: ({ row }) => <Few items={row.original.subjects} />,
  },
  {
    id: "people",
    header: "With",
    enableSorting: false,
    cell: ({ row }) => <Few items={row.original.participants} />,
  },
  {
    id: "senders",
    header: "Sent by",
    enableSorting: false,
    cell: ({ row }) => <Few items={senderNames(row.original)} />,
  },
  {
    id: "lastMessageAt",
    accessorFn: (conversation) => conversation.lastMessageAt ?? "",
    header: "Last email",
    cell: ({ row }) =>
      row.original.lastMessageAt ? (
        <DateTime iso={row.original.lastMessageAt} />
      ) : (
        <span className="text-muted-foreground">Not read yet</span>
      ),
  },
  {
    accessorKey: "confidence",
    header: "Overlap",
    enableSorting: false,
    cell: ({ row }) => {
      const { label, tone } = CONFIDENCE_WORDS[row.original.confidence];
      return <StatusBadge tone={tone}>{label}</StatusBadge>;
    },
  },
  {
    accessorKey: "status",
    header: "Status",
    cell: ({ row }) => {
      const { label, tone } = STATUS_WORDS[row.original.status];
      return <StatusBadge tone={tone}>{label}</StatusBadge>;
    },
  },
];

const getRowId = (conversation: Conversation) => conversation.matterId;
const searchText = (conversation: Conversation) =>
  [
    conversation.matter,
    conversation.client,
    ...conversation.subjects,
    ...conversation.participants,
    ...senderNames(conversation),
    STATUS_WORDS[conversation.status].label,
  ].join(" ");

export function ConversationsTable({ conversations }: { conversations: Conversation[] }) {
  return (
    <DataTable
      columns={columns}
      data={conversations}
      getRowId={getRowId}
      searchText={searchText}
      searchPlaceholder="Search matters, people and subjects…"
      emptyMessage="No matter has more than one conversation."
    />
  );
}
