import type { ReactNode } from "react";

import Link from "next/link";

import { DateTime } from "@/components/date-time";
import { formatDate } from "@/lib/utils";

import { StatusBadge, type Tone } from "../../_components/status-badges";
import { type Column, ListTable, OpenInClio, OrNone } from "../../matters/_components/clio-list";
import type { Task } from "./data";
import { TaskReminder } from "./task-reminder";

const TONES: Record<string, Tone> = {
  pending: "warning",
  in_progress: "info",
  in_review: "teal",
  complete: "success",
};

function MatterCell({ task }: { task: Task }) {
  if (!task.matterId) return <OrNone value="" />;
  return (
    <div className="flex flex-col gap-0.5">
      <Link href={`/dashboard/matters/${task.matterId}`} prefetch={false} className="font-medium hover:underline">
        {task.matterNumber || "No number"}
      </Link>
      {task.matterName ? <span className="text-muted-foreground break-words">{task.matterName}</span> : null}
    </div>
  );
}

const columnsOn = (today: string): Column<Task>[] => [
  { header: "Task", cell: (task) => <span className="font-medium break-words">{task.name || "No name"}</span> },
  { header: "Matter", cell: (task) => <MatterCell task={task} /> },
  { header: "Assignee", cell: (task) => <OrNone value={task.assignee} /> },
  {
    header: "Due",
    cell: (task) => (
      <div className="flex flex-col items-start gap-1">
        <OrNone value={task.dueOn ? formatDate(task.dueOn) : ""} />
        {task.overdue ? <StatusBadge tone="danger">Overdue</StatusBadge> : null}
      </div>
    ),
  },
  {
    header: "Clio status",
    // Clio's own text, as it is.
    cell: (task) => (
      <StatusBadge tone={TONES[task.status.toLowerCase()] ?? "neutral"}>{task.status || "No status"}</StatusBadge>
    ),
  },
  {
    header: "Created",
    cell: (task) => (task.createdAt ? <DateTime iso={task.createdAt} /> : <OrNone value="" />),
  },
  {
    header: "What Lexora did",
    cell: (task) =>
      task.lexora ? (
        <div className="flex flex-col gap-0.5">
          <span>{task.lexora.text}</span>
          <span className="text-muted-foreground">{formatDate(task.lexora.on)}</span>
        </div>
      ) : (
        <OrNone value="" />
      ),
  },
  { header: "Reminder", cell: (task) => <TaskReminder task={task} today={today} /> },
  { header: "Clio", cell: (task) => <OpenInClio href={task.clioUrl} about={`the matter of ${task.name}`} /> },
];

/** Tasks as Clio has them. `ofMatter` leaves out the column that would say the same on every line. */
export function TasksTable({
  tasks,
  today,
  emptyMessage,
  ofMatter = false,
  children,
}: {
  tasks: Task[];
  /** The firm's date. */
  today: string;
  emptyMessage: string;
  ofMatter?: boolean;
  children?: ReactNode;
}) {
  const columns = columnsOn(today);
  return (
    <ListTable
      columns={ofMatter ? columns.filter(({ header }) => header !== "Matter" && header !== "Clio") : columns}
      rows={tasks}
      getRowId={(task) => task.id}
      emptyMessage={emptyMessage}
    >
      {children}
    </ListTable>
  );
}
