import { z } from "zod";

import { apiGet } from "@/lib/api";

import { timestampSchema } from "../../_components/shared-schemas";
import { listQuery } from "../../matters/_components/list-query";

export const TASK_VIEWS = ["all", "pending", "in_progress", "completed", "overdue"] as const;
export type TaskView = (typeof TASK_VIEWS)[number];

/** One task of the firm, read from Clio for this page. Its text is Clio's: untrusted, shown as plain text. */
export const taskSchema = z.object({
  /** Clio's id. */
  id: z.string(),
  name: z.string(),
  /** Clio's id of the matter. The three are empty for a task without a matter. */
  matterId: z.string(),
  matterNumber: z.string(),
  matterName: z.string(),
  assignee: z.string(),
  dueOn: z.iso.date().nullable(),
  createdAt: timestampSchema.nullable(),
  /** Exactly the text Clio sends. */
  status: z.string(),
  /** Decided by the backend, in the firm's timezone. */
  overdue: z.boolean(),
  /** What Lexora's follow-up monitor last did with the task. Never Clio's status. */
  lexora: z.object({ on: z.iso.date(), text: z.string() }).nullable(),
  /** The custom reminder that waits for its day. */
  reminder: z.object({ on: z.iso.date(), setBy: z.string() }).nullable(),
  /** Lexora follows the task, and the person may see its mailbox. */
  canSetReminder: z.boolean(),
  /** Opens the task's matter in Clio. */
  clioUrl: z.url({ protocol: /^https?$/ }).nullable(),
});

export type Task = z.infer<typeof taskSchema>;

export const tasksSchema = z.object({
  tasks: z.array(taskSchema),
  page: z.number(),
  hasMore: z.boolean(),
  /** The firm's date. */
  today: z.iso.date(),
});

export type TaskPage = z.infer<typeof tasksSchema>;

export async function getTasks(filter: { view?: TaskView; q?: string; page?: number } = {}): Promise<TaskPage> {
  const { view = "all", q = "", page = 1 } = filter;
  return apiGet(`/v1/tasks${listQuery({ view: view === "all" ? "" : view, q, page })}`, tasksSchema);
}
