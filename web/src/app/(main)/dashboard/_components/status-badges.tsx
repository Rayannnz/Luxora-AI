import type { ReactNode } from "react";

import { cn } from "cn";
import type { z } from "zod";

import { Badge } from "@/components/ui/badge";

import type { dueStatusSchema, gmailLabelSchema } from "./shared-schemas";

export type GmailLabel = z.infer<typeof gmailLabelSchema>;

export type DueStatus = z.infer<typeof dueStatusSchema>;

export type Tone = "neutral" | "info" | "warning" | "success" | "danger" | "orange" | "teal";

// The one place for status colours: a tint with its border, and a text colour that reads on the tint and on
// white (4.5 to 1 or better). "info" is the brand's blue.
const TONE_SURFACE: Record<Tone, string> = {
  neutral: "border-muted-foreground/20 bg-muted",
  info: "border-primary/25 bg-primary/10",
  warning: "border-amber-500/25 bg-amber-500/10",
  success: "border-green-500/25 bg-green-500/10",
  danger: "border-destructive/25 bg-destructive/10",
  orange: "border-orange-500/25 bg-orange-500/10",
  teal: "border-teal-500/25 bg-teal-500/10",
};

/** The text colour of a tone, for a line that says what the tone means. */
export const TONE_TEXT: Record<Tone, string> = {
  neutral: "text-muted-foreground",
  info: "text-blue-700 dark:text-blue-300",
  warning: "text-amber-700 dark:text-amber-300",
  success: "text-green-700 dark:text-green-300",
  danger: "text-red-700 dark:text-red-300",
  orange: "text-orange-700 dark:text-orange-300",
  teal: "text-teal-700 dark:text-teal-300",
};

/** The tinted surface of a tone with its text colour: a badge, or the chip around an icon. */
export const toneClasses = (tone: Tone) => `${TONE_SURFACE[tone]} ${TONE_TEXT[tone]}`;

export function StatusBadge({ tone, children }: { tone: Tone; children: ReactNode }) {
  return (
    <Badge variant="outline" className={cn("rounded-sm border font-medium", toneClasses(tone))}>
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
