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

import type { DailyReport } from "./data";

interface CountCard {
  label: string;
  value: number;
  note: string;
  icon: LucideIcon;
}

export function ReportCounts({ report }: { report: DailyReport }) {
  const { counts } = report;
  const needAttention = report.responses.filter((response) => response.needsStaffAction).length;
  const sent = report.reminders.filter((reminder) => reminder.sent).length;
  const proposed = report.callTasks.filter((task) => task.state === "proposed").length;
  const created = report.callTasks.filter((task) => task.state === "created").length;
  const alreadyOpen = report.callTasks.filter((task) => task.state === "already_open").length;

  const cards: CountCard[] = [
    {
      label: "Tasks retrieved",
      value: counts.tasksRetrieved,
      note: "due today or overdue in Clio at the last check",
      icon: ClipboardList,
    },
    {
      label: "Follow-up tasks kept",
      value: counts.followUpsKept,
      note: `${counts.followUpsSkipped} skipped · ${counts.followUpsNotProcessed} not processed`,
      icon: ListChecks,
    },
    {
      label: "Responses received",
      value: report.responses.length,
      note: `${needAttention} need staff attention`,
      icon: MailCheck,
    },
    {
      label: "Reminders",
      value: report.reminders.length,
      note: `${sent} sent · ${report.reminders.length - sent} drafts in Gmail · ${report.staffEngaged.length} held back: staff engaged today`,
      icon: PencilLine,
    },
    {
      label: "Call tasks",
      value: report.callTasks.length,
      note: `${proposed} proposed · ${created} created · ${alreadyOpen} already open`,
      icon: PhoneCall,
    },
    {
      label: "Exceptions",
      value: report.exceptions.length,
      note: `${report.errors.length} from a failed integration`,
      icon: TriangleAlert,
    },
  ];

  return (
    <div className="grid grid-cols-1 gap-4 md:grid-cols-2 xl:grid-cols-3">
      {cards.map((card) => (
        <Card key={card.label}>
          <CardHeader>
            <CardDescription>{card.label}</CardDescription>
            <CardAction>
              <card.icon className="text-muted-foreground size-4" aria-hidden="true" />
            </CardAction>
          </CardHeader>
          <CardContent className="space-y-2">
            <div className="text-3xl leading-none tracking-tight tabular-nums">{card.value}</div>
            <p className="text-muted-foreground text-sm">{card.note}</p>
          </CardContent>
        </Card>
      ))}
    </div>
  );
}
