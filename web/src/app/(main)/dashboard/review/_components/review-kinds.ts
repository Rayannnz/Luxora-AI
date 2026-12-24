import type { Tone } from "../../_components/status-badges";
import type { ReviewKind } from "./data";

export const REVIEW_KINDS: Record<ReviewKind, { label: string; tone: Tone }> = {
  clio_change: { label: "Proposed Clio change", tone: "info" },
  draft_check: { label: "Draft needs a check", tone: "warning" },
  unclear_match: { label: "Unclear match", tone: "warning" },
  manual: { label: "Manual review", tone: "neutral" },
};
