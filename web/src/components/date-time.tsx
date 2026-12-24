import { formatDateTime } from "@/lib/utils";

/** A timestamp in the firm's timezone. In a narrow column it wraps only between the date and the time. */
export function DateTime({ iso, seconds = false }: { iso: string; seconds?: boolean }) {
  return (
    <time dateTime={iso} className="tabular-nums">
      <span className="whitespace-nowrap">{formatDateTime(iso, undefined, { dateStyle: "medium" })}</span>{" "}
      <span className="whitespace-nowrap">
        {formatDateTime(iso, undefined, { timeStyle: seconds ? "medium" : "short" })}
      </span>
    </time>
  );
}
