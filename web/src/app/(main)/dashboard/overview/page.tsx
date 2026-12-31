import { cn } from "cn";
import type { Metadata } from "next";

import { alertRows, PRINT_HEADINGS, printRow } from "../_components/email/alert-cells";
import { MailboxProblems, responseTimeText } from "../_components/email/category-parts";
import { getEmailAlerts } from "../_components/email/data";
import { DesktopAlerts } from "../_components/email/desktop-alerts";
import { EMAIL_REFRESH_MS } from "../_components/email/email-category-page";
import { PrintButton } from "../_components/email/print-button";
import { activeMailbox } from "../_components/mailbox";
import { MailboxLine } from "../_components/mailbox-line";
import { AutoRefresh } from "../daily-report/_components/auto-refresh";
import { MailStrip } from "./_components/mail-strip";
import { MailboxPanel } from "./_components/mailbox-panel";
import { WaitingQueue } from "./_components/waiting-queue";

export const metadata: Metadata = { title: "Dashboard" };

/**
 * The first screen: the email that waits for an answer, each email once and the longest wait first. The four
 * lists narrow it, and a panel says how fresh each mailbox is.
 */
export default async function Page() {
  const answer = await getEmailAlerts(await activeMailbox());
  const rows = alertRows(answer.alerts, answer.mailboxes, answer.responseMinutes);
  const watched = answer.mailboxes.length > 0;

  return (
    <div className="@container flex flex-1 flex-col gap-4 md:gap-6">
      <div className="flex flex-col gap-3 xl:flex-row xl:items-start xl:justify-between">
        <div className="min-w-0 space-y-1">
          <h1 className="text-3xl font-semibold tracking-tight">Dashboard</h1>
          <MailboxLine />
          <p className="text-muted-foreground max-w-prose text-sm text-pretty">
            Email that is unread and unanswered for {responseTimeText(answer.responseMinutes)}, from the last{" "}
            {answer.windowHours} hours. An email leaves when it is read or answered.
          </p>
        </div>
        <div className="flex shrink-0 flex-wrap items-center gap-2">
          <DesktopAlerts
            alerts={rows.map((alert) => ({
              id: alert.id,
              title: `Unread and unanswered in ${alert.mailbox}`,
              body: `${alert.fromName || alert.fromEmail}: ${alert.subject || "Untitled email"}`,
            }))}
          />
          <PrintButton
            title="Email that is unread and unanswered"
            headings={PRINT_HEADINGS}
            rows={rows.map(printRow)}
          />
        </div>
      </div>
      <AutoRefresh ms={EMAIL_REFRESH_MS} />
      <MailboxProblems mailboxes={answer.mailboxes} />
      <MailStrip answer={answer} />
      <div
        className={cn(
          "grid flex-1 gap-4 md:gap-6",
          // Under each other the list takes the room that is left; side by side both reach the bottom.
          watched && "grid-rows-[1fr_auto] @5xl:grid-cols-[minmax(0,1fr)_18rem] @5xl:grid-rows-1",
        )}
      >
        <WaitingQueue rows={rows} counts={answer.counts} />
        {watched && <MailboxPanel mailboxes={answer.mailboxes} />}
      </div>
    </div>
  );
}
