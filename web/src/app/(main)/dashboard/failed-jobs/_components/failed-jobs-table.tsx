"use client";

import type { ColumnDef } from "@tanstack/react-table";

import { DataTable } from "@/components/data-table";
import { DateTime } from "@/components/date-time";
import type { DataTableFeatures } from "@/lib/data-table-features";

import { ConfirmButton } from "../../_components/confirm-button";
import { useAction } from "../../_components/use-action";
import { replayJob } from "./actions";
import type { FailedJob } from "./data";

function ReplayButton({ job }: { job: FailedJob }) {
  const { pending, run } = useAction();

  return (
    <ConfirmButton
      variant="outline"
      size="sm"
      disabled={pending}
      title={`Replay ${job.id}?`}
      description="The job runs again from the start. It first checks what was already done, so it cannot repeat a draft, a sent email or a Clio change."
      confirmLabel="Replay"
      onConfirm={() => run(() => replayJob(job.id), `Replayed ${job.id}`)}
    >
      Replay
    </ConfirmButton>
  );
}

const columns: ColumnDef<DataTableFeatures, FailedJob>[] = [
  {
    accessorKey: "id",
    header: "Job",
    cell: ({ row }) => (
      <div className="flex flex-col">
        <span className="font-medium">{row.original.kind}</span>
        <code className="text-muted-foreground text-xs">{row.original.id}</code>
      </div>
    ),
  },
  {
    accessorKey: "target",
    header: "Target",
    cell: ({ row }) => <span className="whitespace-nowrap">{row.original.target}</span>,
  },
  {
    id: "attempts",
    header: "Attempts",
    enableSorting: false,
    cell: ({ row }) => (
      <span className="tabular-nums">
        {row.original.attempts} of {row.original.maxAttempts}
      </span>
    ),
  },
  {
    accessorKey: "lastError",
    header: "Last error",
    enableSorting: false,
    cell: ({ row }) => <div className="text-destructive min-w-48">{row.original.lastError}</div>,
  },
  {
    accessorKey: "failedAt",
    header: "Failed",
    cell: ({ row }) => <DateTime iso={row.original.failedAt} />,
  },
  {
    id: "replay",
    header: () => <span className="sr-only">Actions</span>,
    enableSorting: false,
    cell: ({ row }) => (
      <div className="text-right">
        <ReplayButton job={row.original} />
      </div>
    ),
  },
];

const getRowId = (job: FailedJob) => job.id;
const searchText = (job: FailedJob) => [job.id, job.kind, job.target, job.lastError].join(" ");

export function FailedJobsTable({ jobs }: { jobs: FailedJob[] }) {
  return (
    <DataTable
      columns={columns}
      data={jobs}
      getRowId={getRowId}
      searchText={searchText}
      searchPlaceholder="Search failed jobs…"
      emptyMessage="No failed jobs."
    />
  );
}
