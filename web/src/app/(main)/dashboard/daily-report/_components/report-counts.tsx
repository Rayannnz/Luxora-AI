import { cn } from "cn";
import {
  ClipboardList,
  ListChecks,
  type LucideIcon,
  MailCheck,
  PencilLine,
  PhoneCall,
  TriangleAlert,
} from "lucide-react";

import { Card, CardAction, CardContent, CardDescription, CardHeader } from "@/components/ui/card";

import { type Tone, toneClasses } from "../../_components/status-badges";
import type { DailyReport } from "./data";

interface CountCard {
  label: string;
  value: number;
  note: string;
  icon: LucideIcon;
  /** What the count means today. It colours the icon. */
  tone: Tone;
  /** The note says that a person or a repair is needed, so it stands out. */
  flagged?: boolean;
}

/** A count of nothing has nothing to say, so it is grey. */
const quietAtZero = (value: number, tone: Tone): Tone => (value === 0 ? "neutral" : tone);

/** `ofOneMailbox`: the report is narrowed, to the chosen mailbox or to the ones this person may see. */
export function ReportCounts({ report, ofOneMailbox = false }: { report: DailyReport; ofOneMailbox?: boolean }) {
  const { counts } = report;
  const needAttention = report.responses.filter((response) => response.needsStaffAction).length;
  const sent = report.reminders.filter((reminder) => reminder.sent).length;
  const proposed = report.callTasks.filter((task) => task.state === "proposed").length;
  const created = report.callTasks.filter((task) => task.state === "created").length;
  const alreadyOpen = report.callTasks.filter((task) => task.state === "already_open").length;

  // One that waits for approval is the staff's to decide. One that was only open already says nothing new.
  let callTone: Tone = "neutral";
  if (proposed > 0) callTone = "warning";
  else if (created > 0) callTone = "success";
  // No exception is good news, so this card is green at zero where the others are grey.
  let exceptionTone: Tone = "success";
  if (report.errors.length > 0) exceptionTone = "danger";
  else if (report.exceptions.length > 0) exceptionTone = "warning";

  const cards: CountCard[] = [
    {
      label: "Tasks retrieved",
      value: counts.tasksRetrieved,
      // Tasks are read for the whole firm. A task is a mailbox's only once it is a follow-up.
      note: ofOneMailbox
        ? "due today or overdue in Clio at the last check, in the whole firm"
        : "due today or overdue in Clio at the last check",
      icon: ClipboardList,
      tone: quietAtZero(counts.tasksRetrieved, "info"),
    },
    {
      label: "Follow-up tasks kept",
      value: counts.followUpsKept,
      note: `${counts.followUpsSkipped} skipped · ${counts.followUpsNotProcessed} not processed`,
      icon: ListChecks,
      tone: quietAtZero(counts.followUpsKept, counts.followUpsNotProcessed > 0 ? "warning" : "info"),
      flagged: counts.followUpsNotProcessed > 0,
    },
    {
      label: "Responses received",
      value: report.responses.length,
      note: `${needAttention} need staff attention`,
      icon: MailCheck,
      tone: quietAtZero(report.responses.length, needAttention > 0 ? "warning" : "success"),
      flagged: needAttention > 0,
    },
    {
      label: "Reminders",
      value: report.reminders.length,
      note: `${sent} sent · ${report.reminders.length - sent} drafted · ${report.staffEngaged.length} held back: staff engaged today`,
      icon: PencilLine,
      tone: quietAtZero(report.reminders.length, "info"),
    },
    {
      label: "Call tasks",
      value: report.callTasks.length,
      note: `${proposed} proposed · ${created} created · ${alreadyOpen} already open`,
      icon: PhoneCall,
      tone: callTone,
      flagged: proposed > 0,
    },
    {
      label: "Exceptions",
      value: report.exceptions.length,
      note: `${report.errors.length} from a failed integration`,
      icon: TriangleAlert,
      tone: exceptionTone,
      flagged: report.errors.length > 0,
    },
  ];

  return (
    <div className="grid grid-cols-1 gap-4 md:grid-cols-2 xl:grid-cols-3">
      {cards.map((card) => (
        <Card key={card.label} className="bg-brand-surface text-brand-surface-foreground ring-brand-surface">
          <CardHeader>
            <CardDescription className="text-brand-surface-foreground font-medium">{card.label}</CardDescription>
            <CardAction>
              <span
                className={cn(
                  "flex size-8 items-center justify-center rounded-lg border",
                  toneClasses(card.tone),
                  "bg-card",
                )}
              >
                <card.icon className="size-4" aria-hidden="true" />
              </span>
            </CardAction>
          </CardHeader>
          <CardContent className="space-y-2">
            <div className="text-3xl leading-none font-semibold tracking-tight tabular-nums">{card.value}</div>
            {/* On the blue the note is white. A note that asks for a person is bold, with a dot before it. */}
            <p className={cn("flex items-center gap-1.5 text-sm", card.flagged && "font-semibold")}>
              {card.flagged && <span className="size-1.5 shrink-0 rounded-full bg-current" aria-hidden="true" />}
              {card.note}
            </p>
          </CardContent>
        </Card>
      ))}
    </div>
  );
}
