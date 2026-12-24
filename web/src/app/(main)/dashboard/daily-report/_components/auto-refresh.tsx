"use client";

import { useEffect } from "react";

import { useRouter } from "next/navigation";

const REFRESH_MS = 60_000;

/** Reads the report again every minute while the tab is in view: the monitor updates it all day. */
export function AutoRefresh() {
  const router = useRouter();
  useEffect(() => {
    const timer = setInterval(() => {
      if (document.visibilityState === "visible") router.refresh();
    }, REFRESH_MS);
    return () => clearInterval(timer);
  }, [router]);
  return null;
}
