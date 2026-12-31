import Link from "next/link";

import { ExternalLink } from "lucide-react";

import { formatDateTime } from "@/lib/utils";

import { StatusBadge } from "../status-badges";
import { ageText } from "./age";
import type { EmailAlert } from "./data";
import { PreviewButton } from "./preview-button";

/** An alert with the mailbox it is in and the firm's response time, so that a table can say both. */
export type AlertRow = EmailAlert & { mailbox: string; mailboxAddress: string; responseMinutes: number };

/** Puts each alert together with its mailbox. */
export const alertRows = (
  alerts: EmailAlert[],
  mailboxes: { id: string; name: string; address: string }[],
  responseMinutes: number,
): AlertRow[] =>
  alerts.map((alert) => {
    const mailbox = mailboxes.find(({ id }) => id === alert.mailboxId);
    return { ...alert, mailbox: mailbox?.name ?? "Mailbox", mailboxAddress: mailbox?.address ?? "", responseMinutes };
  });

/** The columns of a printed list of alerts, and one alert as a row of them. */
export const PRINT_HEADINGS = ["Received", "Age", "From", "Subject", "Matter", "Mailbox"];

export const printRow = (alert: AlertRow): string[] => [
  formatDateTime(alert.receivedAt),
  ageText(alert.ageMinutes),
  alert.fromName ? `${alert.fromName} <${alert.fromEmail}>` : alert.fromEmail,
  alert.subject,
  alert.matter ? [alert.matter.reference, alert.matter.description].filter(Boolean).join(" · ") : "",
  alert.mailbox,
];

/** The date over the time, both in the firm's timezone. */
export function ReceivedCell({ iso }: { iso: string }) {
  return (
    <time dateTime={iso} className="block whitespace-nowrap tabular-nums">
      <span className="block font-medium">{formatDateTime(iso, undefined, { dateStyle: "medium" })}</span>
      <span className="text-muted-foreground block text-xs">
        {formatDateTime(iso, undefined, { hour: "numeric", minute: "2-digit", timeZoneName: "short" })}
      </span>
    </time>
  );
}

export function AgeBadge({ minutes }: { minutes: number }) {
  return <StatusBadge tone="warning">{ageText(minutes)}</StatusBadge>;
}

export function FromCell({ name, email }: { name: string; email: string }) {
  return (
    <div className="min-w-44">
      {name && <div className="font-medium wrap-break-word">{name}</div>}
      <div className={name ? "text-muted-foreground text-xs wrap-anywhere" : "font-medium wrap-anywhere"}>{email}</div>
    </div>
  );
}

/** The matter, when the conversation is linked to one, over the subject. Both are plain text. */
export function SubjectCell({ subject, matter }: Pick<EmailAlert, "subject" | "matter">) {
  return (
    <div className="max-w-md min-w-48">
      {matter && (
        <Link
          href={`/dashboard/matters/${encodeURIComponent(matter.clioId)}`}
          className="block font-medium underline-offset-4 hover:underline"
        >
          {[matter.reference, matter.description].filter(Boolean).join(" · ")}
        </Link>
      )}
      <div className={matter ? "text-muted-foreground wrap-break-word" : "font-medium wrap-break-word"}>
        {subject || "Untitled email"}
      </div>
    </div>
  );
}

export function MailboxCell({ name, address }: { name: string; address: string }) {
  return (
    <div className="min-w-40">
      <StatusBadge tone="info">{name}</StatusBadge>
      <div className="text-muted-foreground mt-1 text-xs wrap-anywhere">{address}</div>
    </div>
  );
}

/** The one status these lists have. The sentence says which of its two cases it is. */
export function StatusCell({ followUp, minutes }: { followUp: boolean; minutes: number }) {
  return (
    <div className="max-w-64 min-w-40">
      <StatusBadge tone="warning">Unread + Unanswered</StatusBadge>
      <p className="text-muted-foreground mt-1 text-xs">
        {followUp
          ? `A newer email in this conversation is unread and unanswered after ${minutes} minutes.`
          : `Unread, and nobody of the firm has answered it after ${minutes} minutes.`}
      </p>
    </div>
  );
}

/** A link that opens Gmail in a new tab, in the account of the mailbox. Where the browser is not signed in to it, Google asks. */
export function GmailLink({ href, children }: { href: string; children: React.ReactNode }) {
  return (
    <a
      href={href}
      target="_blank"
      rel="noopener noreferrer"
      className="text-primary inline-flex items-center gap-1 text-sm font-medium whitespace-nowrap underline-offset-4 hover:underline"
    >
      {children}
      <ExternalLink className="size-3.5" aria-hidden="true" />
    </a>
  );
}

export function OpenCell({ alert }: { alert: Pick<EmailAlert, "id" | "subject" | "gmailUrl" | "gmailSearchUrl"> }) {
  return (
    <div className="flex flex-col items-start gap-1.5">
      <PreviewButton id={alert.id} subject={alert.subject} />
      <GmailLink href={alert.gmailUrl}>Open in Gmail</GmailLink>
      {alert.gmailSearchUrl && (
        <a
          href={alert.gmailSearchUrl}
          target="_blank"
          rel="noopener noreferrer"
          className="text-muted-foreground text-xs underline underline-offset-4"
        >
          Find it by search
        </a>
      )}
    </div>
  );
}
