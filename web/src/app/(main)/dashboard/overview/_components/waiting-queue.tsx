"use client";

import Link from "next/link";

import { cn } from "cn";
import { ArrowRight } from "lucide-react";
import { Tabs } from "radix-ui";

import { Card } from "@/components/ui/card";
import { formatDateTime } from "@/lib/utils";

import { ageText } from "../../_components/email/age";
import { type AlertRow, GmailLink } from "../../_components/email/alert-cells";
import { alertsOf, CATEGORIES, type Category, type ContactKind } from "../../_components/email/categories";
import type { EmailAlerts } from "../../_components/email/data";
import { PreviewButton } from "../../_components/email/preview-button";
import { StatusBadge, TONE_TEXT } from "../../_components/status-badges";
import { longestFirst, rowDetails, SHOWN, shownNote, waitNote } from "./queue";

/** What a row says for each list its sender is on. Every email is in a staff mailbox, so that is not said. */
const KINDS: Record<ContactKind, string> = { priority: "Priority", vip: "VIP", lead: "Lead" };

const toneOf = (kind: ContactKind) => CATEGORIES.find((category) => category.key === kind)?.tone ?? "neutral";

function QueueRow({ alert }: { alert: AlertRow }) {
  return (
    <li className="grid gap-x-5 gap-y-2 px-5 py-3.5 @2xl:grid-cols-[5.5rem_minmax(0,1fr)_auto] @2xl:items-center">
      <div className="tabular-nums">
        <div className="font-semibold">{ageText(alert.ageMinutes)}</div>
        <time dateTime={alert.receivedAt} className="text-muted-foreground block text-xs">
          {formatDateTime(alert.receivedAt, undefined, { weekday: "short", hour: "numeric", minute: "2-digit" })}
        </time>
      </div>
      <div className="min-w-0">
        <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
          <span className="font-medium wrap-anywhere">{alert.fromName || alert.fromEmail}</span>
          {alert.kinds.map((kind) => (
            <StatusBadge key={kind} tone={toneOf(kind)}>
              {KINDS[kind]}
            </StatusBadge>
          ))}
        </div>
        <p className="truncate">{alert.subject || "Untitled email"}</p>
        <p className="text-muted-foreground mt-0.5 text-xs wrap-anywhere">
          {alert.matter && (
            <>
              <Link
                href={`/dashboard/matters/${encodeURIComponent(alert.matter.clioId)}`}
                className="text-foreground font-medium underline-offset-4 hover:underline"
              >
                {[alert.matter.reference, alert.matter.description].filter(Boolean).join(" · ")}
              </Link>
              {" · "}
            </>
          )}
          {rowDetails(alert)}
        </p>
      </div>
      <div className="flex items-center gap-4">
        <PreviewButton id={alert.id} subject={alert.subject} variant="outline" />
        <GmailLink href={alert.gmailUrl}>Open in Gmail</GmailLink>
      </div>
    </li>
  );
}

function QueueList({ category, rows }: { category: Category; rows: AlertRow[] }) {
  return (
    <>
      {rows.length === 0 ? (
        <div className="flex flex-1 flex-col justify-center px-5 py-12 text-center">
          <p className="font-medium">{category.emptyTitle}</p>
          <p className="text-muted-foreground mt-1 text-pretty">{category.empty}</p>
        </div>
      ) : (
        <ul className="flex-1 divide-y">
          {longestFirst(rows)
            .slice(0, SHOWN)
            .map((alert) => (
              <QueueRow key={alert.id} alert={alert} />
            ))}
        </ul>
      )}
      <div className="bg-muted/40 text-muted-foreground flex flex-wrap items-center justify-between gap-x-4 gap-y-1 border-t px-5 py-3">
        <span>{shownNote(rows.length)}</span>
        <Link
          href={category.url}
          className="text-foreground inline-flex items-center gap-1 font-medium underline-offset-4 hover:underline"
        >
          Open {category.title}
          <ArrowRight className="size-4" aria-hidden="true" />
        </Link>
      </div>
    </>
  );
}

/**
 * The dashboard's one list: every waiting email once, and the four lists as tabs that narrow it. A tab carries
 * its list's count, so the counts and the filter are one control.
 */
export function WaitingQueue({ rows, counts }: { rows: AlertRow[]; counts: EmailAlerts["counts"] }) {
  return (
    <Card className="@container gap-0 p-0">
      <h2 className="sr-only">Waiting email</h2>
      <Tabs.Root defaultValue="staff" className="flex flex-1 flex-col">
        <Tabs.List aria-label="Email lists" className="bg-border grid grid-cols-2 gap-px border-b @[44rem]:grid-cols-4">
          {CATEGORIES.map((category) => {
            const mine = alertsOf(category.key, rows);
            const count = counts[category.key];
            return (
              <Tabs.Trigger
                key={category.key}
                value={category.key}
                className="group bg-card hover:bg-muted focus-visible:ring-ring/50 after:bg-primary relative flex min-w-0 flex-col items-start gap-1.5 px-5 py-4 text-left transition-colors outline-none after:absolute after:inset-x-0 after:bottom-0 after:h-0.5 after:opacity-0 focus-visible:z-10 focus-visible:ring-3 focus-visible:ring-inset data-[state=active]:after:opacity-100"
              >
                <span className="text-muted-foreground group-data-[state=active]:text-foreground flex w-full min-w-0 items-center gap-2 font-medium">
                  <span
                    className={cn("size-2 shrink-0 rounded-full bg-current", TONE_TEXT[category.tone])}
                    aria-hidden="true"
                  />
                  <span className="truncate">{category.title}</span>
                </span>
                <span
                  className={cn(
                    "text-2xl leading-none font-semibold tracking-tight tabular-nums",
                    count === 0 && "text-muted-foreground",
                  )}
                >
                  {count}
                </span>
                <span className="text-muted-foreground text-xs">{waitNote(mine)}</span>
              </Tabs.Trigger>
            );
          })}
        </Tabs.List>
        {CATEGORIES.map((category) => (
          <Tabs.Content key={category.key} value={category.key} className="flex flex-1 flex-col outline-none">
            <QueueList category={category} rows={alertsOf(category.key, rows)} />
          </Tabs.Content>
        ))}
      </Tabs.Root>
    </Card>
  );
}
