import type { ReactNode } from "react";

import { ChevronRight } from "lucide-react";

import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { formatDateTime } from "@/lib/utils";

import { DueStatusBadge, GmailLabelBadge, StatusBadge } from "../../_components/status-badges";
import type { ReviewItem } from "./data";
import { splitQuoted } from "./thread-text";

const NONE = <span className="text-muted-foreground">—</span>;

export function ReviewThread({ item }: { item: ReviewItem }) {
  return (
    <Card>
      <CardHeader>
        <CardTitle className="leading-none">Email thread</CardTitle>
        <CardDescription>
          The whole conversation, oldest first. The latest message is open: select an earlier one to read it. Shown as
          plain text.
        </CardDescription>
      </CardHeader>
      <CardContent>
        {item.thread.length === 0 ? (
          <p className="text-muted-foreground text-sm">No email thread is attached to this item.</p>
        ) : (
          <ol className="flex flex-col gap-3">
            {item.thread.map((message, i) => {
              const { text, quoted } = splitQuoted(message.body);
              return (
                <li key={message.id} className="rounded-lg border">
                  {/* A long conversation hid the one message to read. Only the latest is open. */}
                  <details open={i === item.thread.length - 1} className="group">
                    <summary className="flex cursor-pointer list-none flex-wrap items-center justify-between gap-2 rounded-lg p-3 [&::-webkit-details-marker]:hidden">
                      <div className="flex min-w-0 items-center gap-2 text-sm">
                        <ChevronRight
                          className="text-muted-foreground size-4 shrink-0 transition-transform group-open:rotate-90"
                          aria-hidden="true"
                        />
                        <span className="min-w-0">
                          <span className="font-medium break-all">{message.from}</span>
                          <span className="text-muted-foreground break-all"> to {message.to}</span>
                        </span>
                      </div>
                      <div className="flex items-center gap-2">
                        <StatusBadge tone={message.fromFirm ? "neutral" : "info"}>
                          {message.fromFirm ? "Firm" : "Other party"}
                        </StatusBadge>
                        <time dateTime={message.sentAt} className="text-muted-foreground text-xs tabular-nums">
                          {formatDateTime(message.sentAt)}
                        </time>
                      </div>
                    </summary>
                    <div className="px-3 pb-3">
                      {/* Email text is untrusted: React prints it as text, and it is never rendered as HTML. */}
                      <p className="text-sm whitespace-pre-wrap">{text}</p>
                      {quoted ? (
                        <details className="mt-3">
                          <summary className="text-muted-foreground cursor-pointer text-xs">
                            Earlier messages repeated in this email
                          </summary>
                          <p className="text-muted-foreground mt-2 text-sm whitespace-pre-wrap">{quoted}</p>
                        </details>
                      ) : null}
                    </div>
                  </details>
                </li>
              );
            })}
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
