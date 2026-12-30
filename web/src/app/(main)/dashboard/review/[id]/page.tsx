import Link from "next/link";
import { notFound } from "next/navigation";

import { ArrowLeft, Info } from "lucide-react";
import type { Metadata } from "next";

import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert";

import { StatusBadge } from "../../_components/status-badges";
import { getReviewItem } from "../_components/data";
import { ReviewActions } from "../_components/review-actions";
import { ReviewDetails, ReviewEvidence, ReviewFields, ReviewThread } from "../_components/review-context";
import { REVIEW_KINDS } from "../_components/review-kinds";

interface Props {
  params: Promise<{ id: string }>;
}

export async function generateMetadata({ params }: Props): Promise<Metadata> {
  const { id } = await params;
  return { title: `Review ${id}` };
}

export default async function Page({ params }: Props) {
  const { id } = await params;
  const item = await getReviewItem(id);

  if (!item) notFound();

  const kind = REVIEW_KINDS[item.kind];

  return (
    <div className="flex flex-col gap-4 md:gap-6">
      <div className="space-y-2">
        <Link
          href="/dashboard/review"
          className="text-muted-foreground hover:text-foreground inline-flex items-center gap-1 text-sm"
        >
          <ArrowLeft className="size-4" aria-hidden="true" />
          Back to the queue
        </Link>
        <div className="flex flex-wrap items-center gap-3">
          <h1 className="text-3xl font-semibold tracking-tight">{item.id}</h1>
          <StatusBadge tone={kind.tone}>{kind.label}</StatusBadge>
        </div>
        <p className="text-muted-foreground text-sm">{item.title}</p>
      </div>

      <Alert>
        <Info aria-hidden="true" />
        <AlertTitle>Why this needs a person</AlertTitle>
        <AlertDescription>{item.reason}</AlertDescription>
      </Alert>

      <div className="grid grid-cols-1 gap-4 xl:grid-cols-5">
        <div className="flex flex-col gap-4 xl:col-span-3">
          <ReviewThread item={item} />
          <ReviewEvidence item={item} />
        </div>
        <div className="flex flex-col gap-4 xl:col-span-2">
          <ReviewActions item={item} />
          <ReviewDetails item={item} />
          <ReviewFields item={item} />
        </div>
      </div>
    </div>
  );
}
