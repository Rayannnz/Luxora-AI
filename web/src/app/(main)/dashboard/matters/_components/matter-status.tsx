import { StatusBadge, type Tone } from "../../_components/status-badges";

const TONES: Record<string, Tone> = { open: "success", pending: "warning", closed: "neutral" };

/** Clio's own text. One that we do not know is shown as it is. */
export function MatterStatus({ status }: { status: string }) {
  return <StatusBadge tone={TONES[status.toLowerCase()] ?? "neutral"}>{status || "No status"}</StatusBadge>;
}
