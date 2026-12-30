import { CalendarClock, TriangleAlert } from "lucide-react";
import type { Metadata } from "next";

import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert";
import { Empty, EmptyDescription, EmptyHeader, EmptyMedia, EmptyTitle } from "@/components/ui/empty";
import { formatDate, formatDateTime } from "@/lib/utils";

import { activeMailbox, getMailboxes } from "../_components/mailbox";
import { MailboxLine, mailboxNames } from "../_components/mailbox-line";
import { getMe } from "../_components/me";
import { AutoRefresh } from "./_components/auto-refresh";
import { getDailyReport } from "./_components/data";
import { ReportCounts } from "./_components/report-counts";
import { ReportSections } from "./_components/report-sections";

export const metadata: Metadata = { title: "Daily report" };

const TIME_ONLY: Intl.DateTimeFormatOptions = { timeStyle: "short" };

export default async function Page() {
  const mailbox = await activeMailbox();
  const [report, mailboxes, me] = await Promise.all([getDailyReport(mailbox), getMailboxes(), getMe()]);

  if (!report) {
    return (
      <div className="flex flex-col gap-4 md:gap-6">
        <h1 className="text-3xl font-semibold tracking-tight">Daily report</h1>
        <MailboxLine />
        <AutoRefresh />
        <Empty className="min-h-96 border">
          <EmptyHeader>
            <EmptyMedia variant="icon">
              <CalendarClock aria-hidden="true" />
            </EmptyMedia>
            <EmptyTitle>No follow-up check has finished yet</EmptyTitle>
            <EmptyDescription>
              The report appears here after the first check of the firm&apos;s follow-up tasks. It is then kept up to
              date through the day.
            </EmptyDescription>
          </EmptyHeader>
        </Empty>
      </div>
    );
  }

  return (
    <div className="flex flex-col gap-4 md:gap-6">
      <div className="space-y-1">
        <h1 className="text-3xl font-semibold tracking-tight">Daily report</h1>
        <MailboxLine />
        <p className="text-muted-foreground text-sm">
          Follow-ups for {formatDate(report.date)}, kept up to date through the day: Clio is checked every 15 minutes,
          and a follow-up is looked at again when an email arrives in its conversation. First check{" "}
          {formatDateTime(report.startedAt, undefined, TIME_ONLY)}, last update{" "}
          {formatDateTime(report.checkedAt, undefined, TIME_ONLY)}, New York time.
        </p>
        {report.checking > 0 && (
          <p className="text-muted-foreground text-sm" aria-live="polite">
            {report.checking === 1 ? "1 follow-up is" : `${report.checking} follow-ups are`} being looked at right now.
            Their lines can still change.
          </p>
        )}
      </div>
      <AutoRefresh />

      {/* A failed integration is an error to act on. It must never read as "no reminders needed" (PRD FR-12). */}
      {report.errors.map((error) => (
        <Alert key={`${error.source} ${error.mailboxId} ${error.message}`} variant="destructive">
          <TriangleAlert aria-hidden="true" />
          <AlertTitle>{error.source} error</AlertTitle>
          <AlertDescription>{error.message}</AlertDescription>
        </Alert>
      ))}

      <ReportCounts report={report} ofOneMailbox={mailbox !== null || !me.allMailboxes} />
      <ReportSections report={report} mailboxNames={mailboxNames(mailbox, mailboxes)} />
    </div>
  );
}
