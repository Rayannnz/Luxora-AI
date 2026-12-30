// The words for what the API says about a matter's conversations. Client Components need them, and
// `data.ts` is server-only.

export const CONFIDENCES = ["high", "medium", "low"] as const;
export const STATUSES = [
  "open",
  "reviewed",
  "keep_separate",
  "consolidation_requested",
  "consolidation_completed",
] as const;

/** The context the firm's AI writes about a matter's conversations. */
export const CONTEXT_STATES = ["none", "writing", "ready", "failed"] as const;
/** The one new conversation: its draft is being created, waits in Gmail, or was sent by a person. */
export const NEW_THREAD_STATES = ["none", "drafting", "drafted", "sent"] as const;

type Tone = "neutral" | "info" | "success" | "warning" | "danger";

/** How much a matter's conversations look like one that was split. */
export const CONFIDENCE_WORDS: Record<(typeof CONFIDENCES)[number], { label: string; tone: Tone }> = {
  high: { label: "High", tone: "warning" },
  medium: { label: "Medium", tone: "info" },
  low: { label: "Low", tone: "neutral" },
};

export const STATUS_WORDS: Record<(typeof STATUSES)[number], { label: string; tone: Tone }> = {
  open: { label: "Open", tone: "warning" },
  reviewed: { label: "Reviewed", tone: "success" },
  keep_separate: { label: "Kept separate", tone: "neutral" },
  consolidation_requested: { label: "Consolidation requested", tone: "info" },
  consolidation_completed: { label: "Consolidation completed", tone: "success" },
};

/** The conversations in other mailboxes, of which only the number is told. */
export const hiddenText = (hidden: number): string =>
  hidden === 1 ? "1 more in another mailbox" : `${hidden} more in other mailboxes`;
