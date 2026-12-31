import type { Tone } from "../../_components/status-badges";
import type { BankStatus } from "./schema";

export const STATUS_TONES: Record<BankStatus, Tone> = {
  Scheduled: "info",
  Active: "success",
  Adjourned: "warning",
  Hold: "orange",
  Closed: "neutral",
  Dead: "danger",
};
