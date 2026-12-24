import type { ReactNode } from "react";

import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { formatDateTime } from "@/lib/utils";

import { DueStatusBadge, GmailLabelBadge, StatusBadge } from "../../_components/status-badges";
import type { ReviewItem } from "./data";

const NONE = <span className="text-muted-foreground">—</span>;

export function ReviewThread({ item }: { item: ReviewItem }) {
  return (
    <Card>
      <CardHeader>
        <CardTitle className="leading-none">Email thread</CardTitle>
        <CardDescription>The whole conversation, oldest first. Shown as plain text.</CardDescription>
      </CardHeader>
      <CardContent>
        {item.thread.length === 0 ? (
          <p className="text-muted-foreground text-sm">No email thread is attached to this item.</p>
        ) : (
          <ol className="flex flex-col gap-3">
            {item.thread.map((message) => (
              <li key={message.id} className="rounded-lg border p-3">
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <div className="min-w-0 text-sm">
                    <span className="font-medium break-all">{message.from}</span>
                    <span className="text-muted-foreground break-all"> to {message.to}</span>
                  </div>
                  <div className="flex items-center gap-2">
                    <StatusBadge tone={message.fromFirm ? "neutral" : "info"}>
                      {message.fromFirm ? "Firm" : "Other party"}
                    </StatusBadge>
                    <time dateTime={message.sentAt} className="text-muted-foreground text-xs tabular-nums">
                      {formatDateTime(message.sentAt)}
                    </time>
                  </div>
                </div>
                {/* Email text is untrusted: React prints it as text, and it is never rendered as HTML. */}
                <p className="mt-2 text-sm whitespace-pre-wrap">{message.body}</p>
              </li>
            ))}
          </ol>
        )}
      </CardContent>
    </Card>
  );
}

export function ReviewEvidence({ item }: { item: ReviewItem }) {
  return (
    <Card>
      <CardHeader>
        <CardTitle className="leading-none">Evidence</CardTitle>
        <CardDescription>The records this item is based on.</CardDescription>
      </CardHeader>
      <CardContent>
        <ul className="flex flex-col gap-3">
          {item.evidence.map((evidence) => (
            <li key={evidence.reference} className="flex flex-col gap-1 text-sm sm:flex-row sm:items-start sm:gap-3">
              <div className="flex shrink-0 items-center gap-2">
                <StatusBadge tone="neutral">{evidence.source}</StatusBadge>
                <code className="text-muted-foreground text-xs break-all">{evidence.reference}</code>
              </div>
              <span>{evidence.description}</span>
            </li>
          ))}
        </ul>
      </CardContent>
    </Card>
  );
}

function Detail({ term, children }: { term: string; children: ReactNode }) {
  return (
    <>
      <dt className="text-muted-foreground">{term}</dt>
      <dd className="min-w-0">{children}</dd>
    </>
  );
}

export function ReviewDetails({ item }: { item: ReviewItem }) {
  return (
    <Card>
      <CardHeader>
        <CardTitle className="leading-none">Match</CardTitle>
        <CardDescription>What this item was matched to, and how sure the system is.</CardDescription>
      </CardHeader>
      <CardContent>
        <dl className="grid grid-cols-[auto_1fr] gap-x-4 gap-y-2 text-sm">
          <Detail term="Matter">{item.matter ?? NONE}</Detail>
          <Detail term="Clio task">{item.task ?? NONE}</Detail>
          <Detail term="Person">{item.person ?? NONE}</Detail>
          <Detail term="Task status">{item.dueStatus ? <DueStatusBadge status={item.dueStatus} /> : NONE}</Detail>
          <Detail term="Confidence">
            {item.confidence === null ? (
              NONE
            ) : (
              <span className="tabular-nums">{Math.round(item.confidence * 100)}%</span>
            )}
          </Detail>
          <Detail term="Gmail label">{item.label ? <GmailLabelBadge label={item.label} /> : NONE}</Detail>
          <Detail term="Instructions">{item.instructionVersion ?? NONE}</Detail>
          <Detail term="Model">{item.model ?? NONE}</Detail>
          <Detail term="Raised">
            <time dateTime={item.createdAt} className="tabular-nums">
              {formatDateTime(item.createdAt)}
            </time>
          </Detail>
        </dl>
      </CardContent>
    </Card>
  );
}

export function ReviewFields({ item }: { item: ReviewItem }) {
  if (item.customFields.length === 0) return null;

  return (
    <Card>
      <CardHeader>
        <CardTitle className="leading-none">Clio fields</CardTitle>
        <CardDescription>Only the fields relevant to this item, each with the record it came from.</CardDescription>
      </CardHeader>
      <CardContent>
        <dl className="flex flex-col gap-3 text-sm">
          {item.customFields.map((field) => (
            <div key={field.name} className="flex flex-col gap-0.5">
              <dt className="font-medium">{field.name}</dt>
              <dd className="wrap-anywhere">{field.value}</dd>
              <dd className="text-muted-foreground text-xs">{field.source}</dd>
            </div>
          ))}
        </dl>
      </CardContent>
    </Card>
  );
}
