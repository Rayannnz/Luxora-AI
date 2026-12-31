import type { Metadata } from "next";

import { getFailedJobs } from "./_components/data";
import { FailedJobsTable } from "./_components/failed-jobs-table";

export const metadata: Metadata = { title: "Failed jobs" };

export default async function Page() {
  const jobs = await getFailedJobs();

  return (
    <div className="flex flex-1 flex-col gap-4">
      <div className="space-y-1">
        <h1 className="text-3xl font-semibold tracking-tight">Failed jobs</h1>
        <p className="text-muted-foreground text-sm">
          Background jobs that gave up after their retries. Fix the cause where you can, then replay the job.
        </p>
      </div>
      <FailedJobsTable jobs={jobs} />
    </div>
  );
}
