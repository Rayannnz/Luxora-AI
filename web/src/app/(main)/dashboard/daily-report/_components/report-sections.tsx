import type { ReactNode } from "react";

import Link from "next/link";

import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";

import { GmailLabelBadge, StatusBadge, type Tone } from "../../_components/status-badges";
import type { DailyReport, ExceptionKind } from "./data";

const EXCEPTION_KINDS: Record<ExceptionKind, { label: string; tone: Tone }> = {
  integration_error: { label: "Integration error", tone: "danger" },
  no_thread: { label: "No thread found", tone: "warning" },
  person_unclear: { label: "Person unclear", tone: "warning" },
  missing_clio_data: { label: "Missing Clio data", tone: "warning" },
  excluded_matter: { label: "Excluded matter", tone: "neutral" },
  custom_reminder: { label: "Custom reminder", tone: "info" },
};

const CALL_TASK_STATES: Record<DailyReport["callTasks"][number]["state"], { label: string; tone: Tone }> = {
  proposed: { label: "Proposed", tone: "warning" },
  created: { label: "Created", tone: "success" },
  already_open: { label: "Already open", tone: "neutral" },
};

function Section({
  title,
  description,
  headings,
  isEmpty,
  children,
}: {
  title: string;
  description: string;
  headings: string[];
  isEmpty: boolean;
  children: ReactNode;
}) {
  return (
    // The head of a section is in the brand's blue, with white text. The table under it stays white.
    <Card className="gap-0 pt-0">
      <CardHeader className="bg-brand-surface text-brand-surface-foreground py-(--card-spacing)">
        <CardTitle className="leading-none">{title}</CardTitle>
        <CardDescription className="text-brand-surface-foreground">{description}</CardDescription>
      </CardHeader>
      <CardContent className="px-0">
        <Table className="**:data-[slot='table-cell']:px-4 **:data-[slot='table-cell']:py-3 **:data-[slot='table-head']:px-4">
          <TableHeader>
            <TableRow className="bg-muted/40 hover:bg-muted/40">
              {headings.map((heading) => (
                <TableHead key={heading} className="text-muted-foreground">
                  {heading}
                </TableHead>
              ))}
            </TableRow>
          </TableHeader>
          <TableBody>
            {isEmpty ? (
              <TableRow>
                <TableCell colSpan={headings.length} className="text-muted-foreground text-center">
                  None today.
                </TableCell>
              </TableRow>
            ) : (
              children
            )}
          </TableBody>
        </Table>
      </CardContent>
    </Card>
  );
}

function ReviewLink({ reviewId }: { reviewId?: string }) {
  if (!reviewId) return null;

  return (
    <Link href={`/dashboard/review/${reviewId}`} className="font-medium underline underline-offset-4">
      Open {reviewId}
    </Link>
  );
}

// Long text wraps instead of stretching the table off the screen.
const WRAP = "whitespace-normal";

export function ReportSections({
  report,
  mailboxNames,
}: {
  report: DailyReport;
  /** Given when the report is of every mailbox: each line then says whose it is. */
  mailboxNames?: Record<string, string>;
}) {
  const withMailbox = (headings: string[]) => (mailboxNames ? [...headings, "Mailbox"] : headings);
  const mailboxCell = (id: string) =>
    mailboxNames && <TableCell>{mailboxNames[id] ?? <span className="text-muted-foreground">—</span>}</TableCell>;

  return (
    <div className="flex flex-col gap-4">
      <Section
        title="Responses received"
        description="The other party replied about the outstanding items, so no further reminder is written."
        headings={withMailbox(["Matter", "From", "What they said", "Staff action"])}
        isEmpty={report.responses.length === 0}
      >
        {report.responses.map((response) => (
          <TableRow key={response.id}>
            <TableCell className="font-medium">{response.matter}</TableCell>
            <TableCell>{response.person}</TableCell>
            <TableCell className={WRAP}>{response.summary}</TableCell>
            <TableCell>
              <StatusBadge tone={response.needsStaffAction ? "warning" : "neutral"}>
                {response.needsStaffAction ? "Needs attention" : "None needed"}
              </StatusBadge>
            </TableCell>
            {mailboxCell(response.mailboxId)}
          </TableRow>
        ))}
      </Section>

      <Section
        title="Reminders"
        description="Written in the existing Gmail thread. The system sent the ones marked as sent. The others were left there as drafts, for staff to read and then send or delete."
        headings={withMailbox(["Person", "Matter", "Following up on", "Reminder day", "Delivery", "Gmail label"])}
        isEmpty={report.reminders.length === 0}
      >
        {report.reminders.map((reminder) => (
          <TableRow key={reminder.id}>
            <TableCell className="font-medium">{reminder.person}</TableCell>
            <TableCell>{reminder.matter}</TableCell>
            <TableCell className={WRAP}>{reminder.reason}</TableCell>
            <TableCell className="tabular-nums">
              {reminder.reminderDay} of {reminder.of}
            </TableCell>
            <TableCell>
              <StatusBadge tone={reminder.sent ? "success" : "info"}>
                {reminder.sent ? "Sent" : "Draft in Gmail"}
              </StatusBadge>
            </TableCell>
            <TableCell>
              <GmailLabelBadge label={reminder.label} />
            </TableCell>
            {mailboxCell(reminder.mailboxId)}
          </TableRow>
        ))}
      </Section>

      <Section
        title="Held back: staff engaged today"
        description="Staff already contacted the person today, so no reminder was written."
        headings={withMailbox(["Matter", "Person", "How we know"])}
        isEmpty={report.staffEngaged.length === 0}
      >
        {report.staffEngaged.map((item) => (
          <TableRow key={item.id}>
            <TableCell className="font-medium">{item.matter}</TableCell>
            <TableCell>{item.person}</TableCell>
            <TableCell className={WRAP}>{item.evidence}</TableCell>
            {mailboxCell(item.mailboxId)}
          </TableRow>
        ))}
      </Section>

      <Section
        title="Call tasks"
        description="After the firm's number of reminder days with no reply (three, unless an administrator changed it in Settings), the system proposes a high-priority call task instead of another reminder."
        headings={withMailbox(["Task", "Matter", "Status", "Detail", "Review"])}
        isEmpty={report.callTasks.length === 0}
      >
        {report.callTasks.map((task) => (
          <TableRow key={task.id}>
            <TableCell className={`${WRAP} font-medium`}>{task.title}</TableCell>
            <TableCell>{task.matter}</TableCell>
            <TableCell>
              <StatusBadge tone={CALL_TASK_STATES[task.state].tone}>{CALL_TASK_STATES[task.state].label}</StatusBadge>
            </TableCell>
            <TableCell className={WRAP}>{task.detail}</TableCell>
            <TableCell>
              <ReviewLink reviewId={task.reviewId} />
            </TableCell>
            {mailboxCell(task.mailboxId)}
          </TableRow>
        ))}
      </Section>

      <Section
        title="Exceptions"
        description="Tasks the monitor could not handle, tasks it skipped on purpose, and tasks that wait for a custom reminder."
        headings={withMailbox(["Kind", "Matter", "Task", "Detail", "Review"])}
        isEmpty={report.exceptions.length === 0}
      >
        {report.exceptions.map((exception) => (
          <TableRow key={exception.id}>
            <TableCell>
              <StatusBadge tone={EXCEPTION_KINDS[exception.kind].tone}>
                {EXCEPTION_KINDS[exception.kind].label}
              </StatusBadge>
            </TableCell>
            <TableCell className="font-medium">{exception.matter}</TableCell>
            <TableCell className={WRAP}>{exception.task}</TableCell>
            <TableCell className={WRAP}>{exception.detail}</TableCell>
            <TableCell>
              <ReviewLink reviewId={exception.reviewId} />
            </TableCell>
            {mailboxCell(exception.mailboxId)}
          </TableRow>
        ))}
      </Section>
    </div>
  );
}
