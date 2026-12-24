import type { ReactNode } from "react";

import { cn } from "cn";
import type { z } from "zod";

import { Badge } from "@/components/ui/badge";

import type { dueStatusSchema, gmailLabelSchema } from "./shared-schemas";

export type GmailLabel = z.infer<typeof gmailLabelSchema>;

export type DueStatus = z.infer<typeof dueStatusSchema>;

export type Tone = "neutral" | "info" | "warning" | "success" | "danger";

// The same status colours the template uses for its own tables and cards.
const TONE_CLASSES: Record<Tone, string> = {
  neutral: "border-muted-foreground/20 bg-muted text-muted-foreground",
  info: "border-sky-500/20 bg-sky-500/10 text-sky-700 dark:text-sky-300",
  warning: "border-amber-500/20 bg-amber-500/10 text-amber-700 dark:text-amber-300",
  success: "border-green-500/20 bg-green-500/10 text-green-700 dark:text-green-300",
  danger: "border-destructive/20 bg-destructive/10 text-destructive",
};

export function StatusBadge({ tone, children }: { tone: Tone; children: ReactNode }) {
  return (
    <Badge variant="outline" className={cn("rounded-sm border font-medium", TONE_CLASSES[tone])}>
      {children}
    </Badge>
  );
}

const DUE_STATUS: Record<DueStatus, { label: string; tone: Tone }> = {
  due_today: { label: "Due today", tone: "warning" },
  overdue: { label: "Overdue", tone: "danger" },
  upcoming: { label: "Upcoming", tone: "info" },
  completed: { label: "Completed", tone: "success" },
  inactive: { label: "Inactive", tone: "neutral" },
  needs_review: { label: "Needs review", tone: "warning" },
};

export function DueStatusBadge({ status }: { status: DueStatus }) {
  const { label, tone } = DUE_STATUS[status];
  return <StatusBadge tone={tone}>{label}</StatusBadge>;
}

export function GmailLabelBadge({ label }: { label: GmailLabel }) {
  return <StatusBadge tone={label === "Task Draft (Clio)" ? "info" : "neutral"}>{label}</StatusBadge>;
}
