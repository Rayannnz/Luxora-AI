import { Skeleton } from "@/components/ui/skeleton";

/**
 * Shown while a screen waits for the API. Each list screen has its own `loading.tsx` that uses it. There is none
 * at `dashboard/` on purpose: it would also cover `review/[id]`, whose unknown ids must answer with a real 404,
 * and Next.js can no longer send a 404 once a loading state has been sent.
 */
export default function PageLoading() {
  return (
    <div role="status" className="flex flex-col gap-4 md:gap-6">
      <span className="sr-only">Loading…</span>
      <div className="space-y-2">
        <Skeleton className="h-9 w-56" />
        <Skeleton className="h-4 w-full max-w-xl" />
      </div>
      <Skeleton className="h-96 w-full rounded-xl" />
    </div>
  );
}
