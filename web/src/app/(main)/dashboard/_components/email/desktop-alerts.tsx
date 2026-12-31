"use client";

import { useEffect, useState } from "react";

import { BellRing } from "lucide-react";

import { Button } from "@/components/ui/button";

export interface DesktopAlert {
  id: string;
  title: string;
  body: string;
}

/** The alerts this computer has shown already, so that a refresh does not show one twice. */
const SEEN = "lexora-email-alerts-shown";
const MOST = 300;

type Permission = "default" | "granted" | "denied" | "unsupported";

function remembered(): string[] {
  try {
    const kept: unknown = JSON.parse(window.localStorage.getItem(SEEN) ?? "[]");
    return Array.isArray(kept) ? kept.filter((id): id is string => typeof id === "string") : [];
  } catch {
    return [];
  }
}

/**
 * Desktop alerts for the emails on the screen: the browser asks once on each computer, and an email is
 * announced the first time this computer sees it listed.
 *
 * ponytail: alerts come only while one of the email screens is open in a tab. Read the list in the
 * dashboard's layout if staff want them on every screen.
 */
export function DesktopAlerts({ alerts }: { alerts: DesktopAlert[] }) {
  // The server cannot know what the browser allows, so the button appears after the page has loaded.
  const [permission, setPermission] = useState<Permission | null>(null);

  useEffect(() => {
    setPermission("Notification" in window ? Notification.permission : "unsupported");
  }, []);

  useEffect(() => {
    if (permission !== "granted") return;
    const seen = remembered();
    const fresh = alerts.filter((alert) => !seen.includes(alert.id));
    if (fresh.length === 0) return;
    for (const alert of fresh) new Notification(alert.title, { body: alert.body, tag: alert.id });
    try {
      window.localStorage.setItem(SEEN, JSON.stringify([...seen, ...fresh.map((alert) => alert.id)].slice(-MOST)));
    } catch {
      // A browser that keeps nothing shows an alert again after a reload. That is all.
    }
  }, [alerts, permission]);

  if (permission === null || permission === "unsupported") return null;
  if (permission === "granted") {
    return (
      <span className="text-muted-foreground inline-flex h-8 items-center gap-1.5 text-sm">
        <span className="size-2 rounded-full bg-green-500" aria-hidden="true" />
        Desktop alerts on
      </span>
    );
  }
  if (permission === "denied") {
    return (
      <span className="text-muted-foreground inline-flex h-8 items-center text-sm">
        Desktop alerts are blocked in this browser&apos;s settings
      </span>
    );
  }
  return (
    <Button variant="outline" size="sm" onClick={() => Notification.requestPermission().then(setPermission)}>
      <BellRing data-icon="inline-start" />
      Enable desktop alerts
    </Button>
  );
}
