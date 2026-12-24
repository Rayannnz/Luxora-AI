"use client";

import { useTransition } from "react";

import { toast } from "sonner";

import type { ActionResult } from "@/lib/api";

/** Runs a Server Action and says how it went in a toast. `pending` is true until the screen is up to date. */
export function useAction() {
  const [pending, startTransition] = useTransition();

  const run = (
    action: () => Promise<ActionResult>,
    success: string,
    { onStart, onResult }: { onStart?: () => void; onResult?: (result: ActionResult) => void } = {},
  ) =>
    startTransition(async () => {
      onStart?.();
      // The action itself reports a failing API. It rejects only when the web app cannot be reached.
      const result = await action().catch(
        (): ActionResult => ({
          ok: false,
          code: "unreachable",
          message: "The server could not be reached. Reload the page and try again.",
          fields: {},
        }),
      );
      if (result.ok) toast.success(success);
      else toast.error(result.message);
      onResult?.(result);
    });

  return { pending, run };
}
