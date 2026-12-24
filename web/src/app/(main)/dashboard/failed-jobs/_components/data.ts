import { z } from "zod";

import { apiGet } from "@/lib/api";

import { timestampSchema } from "../../_components/shared-schemas";

const failedJobSchema = z.object({
  id: z.string(),
  kind: z.string(),
  target: z.string(),
  attempts: z.number(),
  maxAttempts: z.number(),
  lastError: z.string(),
  failedAt: timestampSchema,
});

/** A background job that gave up after its retries (PRD FR-11). */
export type FailedJob = z.infer<typeof failedJobSchema>;

export const failedJobsSchema = z.array(failedJobSchema);

export async function getFailedJobs(): Promise<FailedJob[]> {
  return apiGet("/v1/failed-jobs", failedJobsSchema);
}
