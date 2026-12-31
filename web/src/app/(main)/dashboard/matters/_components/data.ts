import { z } from "zod";

import { ApiError, apiGet } from "@/lib/api";

import { taskSchema } from "../../tasks/_components/data";
import { listQuery } from "./list-query";

export const MATTER_STATUSES = ["", "open", "pending", "closed"] as const;
export type MatterStatus = (typeof MATTER_STATUSES)[number];

/** The orders of the list. "-" is the other direction. */
export const MATTER_SORTS = [
  "number",
  "-number",
  "client",
  "-client",
  "attorney",
  "-attorney",
  "practiceArea",
  "-practiceArea",
  "opened",
  "-opened",
] as const;
export type MatterSort = (typeof MATTER_SORTS)[number];
/** What the API does without a sort. */
export const USUAL_SORT: MatterSort = "-opened";

/** One matter of the firm, read from Clio for this page. Its text is Clio's: untrusted, shown as plain text. */
export const matterSchema = z.object({
  /** Clio's id. */
  id: z.string(),
  number: z.string(),
  name: z.string(),
  client: z.string(),
  responsibleAttorney: z.string(),
  /** Exactly the text Clio sends. */
  status: z.string(),
  practiceArea: z.string(),
  openedOn: z.iso.date().nullable(),
  pendingOn: z.iso.date().nullable(),
  closedOn: z.iso.date().nullable(),
  clioUrl: z.url({ protocol: /^https?$/ }),
});

export type Matter = z.infer<typeof matterSchema>;

export const mattersSchema = z.object({ matters: z.array(matterSchema), page: z.number(), hasMore: z.boolean() });

export type MatterPage = z.infer<typeof mattersSchema>;

export const matterDetailSchema = matterSchema.extend({
  /** An empty value means that the field has none. */
  customFields: z.array(z.object({ name: z.string(), value: z.string() })),
  contacts: z.array(
    z.object({ name: z.string(), role: z.string(), isClient: z.boolean(), email: z.string(), phone: z.string() }),
  ),
  tasks: z.array(taskSchema),
  /** The matter has more tasks in Clio than are listed. */
  moreTasks: z.boolean(),
  /** The firm's date. */
  today: z.iso.date(),
});

export type MatterDetail = z.infer<typeof matterDetailSchema>;

export async function getMatters(
  filter: { status?: MatterStatus; q?: string; sort?: MatterSort; page?: number } = {},
): Promise<MatterPage> {
  const { status = "", q = "", sort = USUAL_SORT, page = 1 } = filter;
  return apiGet(`/v1/matters${listQuery({ status, q, sort: sort === USUAL_SORT ? "" : sort, page })}`, mattersSchema);
}

/** One matter, or undefined when Clio has none with this id, or does not show it to the firm. */
export async function getMatter(id: string): Promise<MatterDetail | undefined> {
  try {
    return await apiGet(`/v1/matters/${encodeURIComponent(id)}`, matterDetailSchema);
  } catch (error) {
    if (error instanceof ApiError && error.status === 404) return undefined;
    throw error;
  }
}

/**
 * What was read, or the API's sentence when Clio could not be read: that is a state of these screens, with something
 * the person can do. Any other failure is the error page's.
 */
export async function orProblem<T>(read: Promise<T>): Promise<{ data: T } | { problem: string }> {
  try {
    return { data: await read };
  } catch (error) {
    if (error instanceof ApiError && (error.code === "clio_unavailable" || error.code === "view_not_available")) {
      return { problem: error.message };
    }
    throw error;
  }
}
