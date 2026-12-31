import { TriangleAlert } from "lucide-react";

import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert";
import { formatDateTime } from "@/lib/utils";

import type { EmailAlerts, WatchedMailbox } from "./data";

/** "1 hour", "90 minutes": the firm's response time in words. */
export const responseTimeText = (minutes: number) => {
  if (minutes % 60 !== 0) return `${minutes} minutes`;
  return minutes === 60 ? "1 hour" : `${minutes / 60} hours`;
};

/** When Gmail was last asked: the mailbox that was checked longest ago speaks for all. */
export function lastChecked(mailboxes: WatchedMailbox[]): string | null {
  const times = mailboxes
    .filter((mailbox) => mailbox.connected && mailbox.lastCheckedAt)
    .map((mailbox) => mailbox.lastCheckedAt);
  return times.length > 0 ? (times.toSorted()[0] ?? null) : null;
}

/** What the lists hold, and how fresh they are. */
export function WatchLine({ answer }: { answer: EmailAlerts }) {
  const checked = lastChecked(answer.mailboxes);
  return (
    <p className="text-muted-foreground text-sm">
      Only email that is unread and unanswered for {responseTimeText(answer.responseMinutes)}, from the last{" "}
      {answer.windowHours} hours. An email leaves when it is read or answered. Gmail is checked about once a minute
      {checked
        ? `; last checked ${formatDateTime(checked, undefined, { timeStyle: "medium" })}, New York time.`
        : "; no check has finished yet."}
    </p>
  );
}

/** A mailbox that is not checked has emails nobody lists. That must be said, not left to look like "nothing waits". */
export function MailboxProblems({ mailboxes }: { mailboxes: WatchedMailbox[] }) {
  const down = mailboxes.filter((mailbox) => !mailbox.connected);
  if (mailboxes.length === 0) {
    return (
      <Alert>
        <TriangleAlert aria-hidden="true" />
        <AlertTitle>No mailbox is connected</AlertTitle>
        <AlertDescription>
          Email is listed here once a Gmail mailbox is connected. An administrator can connect one on the Connections
          page.
        </AlertDescription>
      </Alert>
    );
  }
  return down.map((mailbox) => (
    <Alert key={mailbox.id} variant="destructive">
      <TriangleAlert aria-hidden="true" />
      <AlertTitle>{mailbox.name} is not being checked</AlertTitle>
      <AlertDescription>
        Its emails are not listed until an administrator reconnects it on the Connections page.
      </AlertDescription>
    </Alert>
  ));
}
