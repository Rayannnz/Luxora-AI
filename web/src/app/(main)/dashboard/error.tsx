"use client";

import { ServerOff } from "lucide-react";

import { Button } from "@/components/ui/button";
import { Empty, EmptyContent, EmptyDescription, EmptyHeader, EmptyMedia, EmptyTitle } from "@/components/ui/empty";

/** Shown when a screen could not get its data. The error itself is never printed: it is for the server log. */
export default function ErrorPage({ retry }: { error: unknown; retry: () => void }) {
  return (
    <Empty role="alert" className="min-h-96 border">
      <EmptyHeader>
        <EmptyMedia variant="icon">
          <ServerOff aria-hidden="true" />
        </EmptyMedia>
        <EmptyTitle role="heading" aria-level={1}>
          This page could not be loaded
        </EmptyTitle>
        <EmptyDescription>
          The server could not be reached, or it could not answer. Nothing was changed. Wait a moment, then try again.
        </EmptyDescription>
      </EmptyHeader>
      <EmptyContent>
        <Button onClick={() => retry()}>Try again</Button>
      </EmptyContent>
    </Empty>
  );
}
