import type { Metadata } from "next";

import { getReviewItems } from "../_components/data";
import { ReviewTable } from "../_components/review-table";

export const metadata: Metadata = { title: "Review" };

export default async function Page() {
  const items = await getReviewItems();

  return (
    <div className="flex flex-col gap-4">
      <div className="space-y-1">
        <h1 className="text-3xl tracking-tight">Review</h1>
        <p className="text-muted-foreground text-sm">
          Items the system will not decide alone: proposed Clio changes, drafts that failed a check, unclear matches and
          tasks it could not handle. Reminders are not here: they wait as drafts in Gmail, or are sent if the firm has
          switched that on.
        </p>
      </div>
      <ReviewTable items={items} />
    </div>
  );
}
