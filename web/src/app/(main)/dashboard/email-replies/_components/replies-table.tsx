"use client";

import { useState } from "react";

import type { ColumnDef } from "@tanstack/react-table";

import { DataTable } from "@/components/data-table";
import type { DataTableFeatures } from "@/lib/data-table-features";

import { FromCell, GmailLink, MailboxCell, ReceivedCell, SubjectCell } from "../../_components/email/alert-cells";
import type { EmailReply } from "../../_components/email/data";
import { FilterChips } from "../../_components/email/filter-chips";
import { PreviewButton } from "../../_components/email/preview-button";
import { sentByText } from "../../_components/sent-by";
import { StatusBadge, type Tone } from "../../_components/status-badges";

/** A conversation with the mailbox it is in, so that the table can name it. */
export type ReplyRow = EmailReply & { mailbox: string; mailboxAddress: string };

type State = EmailReply["state"];

/** The three states, in the order a conversation goes through them. The API decides which one it is. */
const STATES: Record<State, { label: string; tone: Tone }> = {
  awaiting: { label: "Awaiting staff response", tone: "warning" },
  in_progress: { label: "In progress", tone: "info" },
  completed: { label: "Completed", tone: "success" },
};

const NONE = <span className="text-muted-foreground">—</span>;

/** What stands behind the state, so that nobody takes a draft for an answer. */
function reason(reply: EmailReply): string {
  if (reply.state === "completed") return "The firm sent the last email of this conversation.";
  if (reply.state === "in_progress") return "A draft waits in Gmail. Nothing was sent.";
  return reply.repliedAt
    ? "A reply arrived after the firm's last email, and waits for staff."
    : "Nobody of the firm has answered yet.";
}

const columns: ColumnDef<DataTableFeatures, ReplyRow>[] = [
  {
    id: "subject",
    accessorFn: (reply) => reply.subject.toLowerCase(),
    header: "Subject / Matter",
    cell: ({ row }) => <SubjectCell subject={row.original.subject} matter={row.original.matter} />,
  },
  {
    id: "from",
    accessorFn: (reply) => (reply.fromName || reply.fromEmail).toLowerCase(),
    header: "From",
    cell: ({ row }) => <FromCell name={row.original.fromName} email={row.original.fromEmail} />,
  },
  {
    accessorKey: "mailbox",
    header: "Mailbox",
    cell: ({ row }) => <MailboxCell name={row.original.mailbox} address={row.original.mailboxAddress} />,
  },
  {
    accessorKey: "receivedAt",
    header: "Received",
    cell: ({ row }) => <ReceivedCell iso={row.original.receivedAt} />,
  },
  {
    id: "repliedAt",
    accessorFn: (reply) => reply.repliedAt ?? "",
    header: "Firm's last email",
    cell: ({ row }) => {
      const { repliedAt, repliedBy } = row.original;
      if (!repliedAt) return NONE;
      return (
        <div className="max-w-56 min-w-36">
          <ReceivedCell iso={repliedAt} />
          {/* A person is named only where the API has proof of who sent it. */}
          {repliedBy && <p className="text-muted-foreground mt-1 text-xs whitespace-normal">{sentByText(repliedBy)}</p>}
        </div>
      );
    },
  },
  {
    accessorKey: "state",
    header: "Status",
    enableSorting: false,
    cell: ({ row }) => {
      const { label, tone } = STATES[row.original.state];
      return (
        <div className="max-w-64 min-w-40">
          <div className="flex flex-wrap gap-1.5">
            <StatusBadge tone={tone}>{label}</StatusBadge>
            {row.original.unread && row.original.state !== "completed" && (
              <StatusBadge tone="neutral">Unread</StatusBadge>
            )}
          </div>
          <p className="text-muted-foreground mt-1 text-xs whitespace-normal">{reason(row.original)}</p>
        </div>
      );
    },
  },
  {
    id: "open",
    header: "Open",
    enableSorting: false,
    cell: ({ row }) => (
      <div className="flex flex-col items-start gap-1.5">
        <PreviewButton id={row.original.id} subject={row.original.subject} />
        <GmailLink href={row.original.gmailUrl}>Open in Gmail</GmailLink>
        <span className="text-muted-foreground font-mono text-xs" title="Gmail's id of the conversation">
          {row.original.threadId}
        </span>
      </div>
    ),
  },
];

const getRowId = (reply: ReplyRow) => reply.id;

const searchText = (reply: ReplyRow) =>
  [
    reply.fromName,
    reply.fromEmail,
    reply.subject,
    reply.matter?.reference,
    reply.matter?.description,
    reply.mailbox,
    reply.mailboxAddress,
    reply.repliedBy?.name,
    reply.repliedBy?.address,
    reply.threadId,
  ].join(" ");

/** The conversations in one of the three states. It opens on what waits for staff. */
export function RepliesTable({ replies }: { replies: ReplyRow[] }) {
  const [state, setState] = useState<State>("awaiting");
  const shown = replies.filter((reply) => reply.state === state);

  return (
    <div className="flex flex-1 flex-col gap-3">
      <FilterChips
        label="Status"
        value={state}
        onChange={(key) => setState(key as State)}
        chips={(Object.keys(STATES) as State[]).map((key) => ({
          key,
          label: STATES[key].label,
          count: replies.filter((reply) => reply.state === key).length,
        }))}
      />
      <DataTable
        columns={columns}
        data={shown}
        getRowId={getRowId}
        searchText={searchText}
        searchPlaceholder="Search these conversations…"
        emptyMessage={`No conversation is ${STATES[state].label.toLowerCase()}.`}
      />
    </div>
  );
}
