"use client";

import { useEffect } from "react";

import { useRouter } from "next/navigation";

/**
 * Reads the screen again while the tab is in view. Every minute for the report, which the monitor updates all
 * day; a screen that waits for a job asks more often.
 */
export function AutoRefresh({ ms = 60_000 }: { ms?: number }) {
  const router = useRouter();
  useEffect(() => {
    const timer = setInterval(() => {
      if (document.visibilityState === "visible") router.refresh();
    }, ms);
    return () => clearInterval(timer);
  }, [router, ms]);
  return null;
}
