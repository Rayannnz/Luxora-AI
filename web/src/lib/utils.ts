export const getInitials = (str: string): string => {
  if (typeof str !== "string" || !str.trim()) return "?";

  return (
    str
      .trim()
      .split(/\s+/)
      .filter(Boolean)
      .map((word) => word[0])
      .join("")
      .toUpperCase() || "?"
  );
};

export function formatCurrency(
  amount: number,
  opts?: {
    currency?: string;
    locale?: string;
    minimumFractionDigits?: number;
    maximumFractionDigits?: number;
    noDecimals?: boolean;
  },
) {
  const { currency = "USD", locale = "en-US", minimumFractionDigits, maximumFractionDigits, noDecimals } = opts ?? {};

  const formatOptions: Intl.NumberFormatOptions = {
    style: "currency",
    currency,
    minimumFractionDigits: noDecimals ? 0 : minimumFractionDigits,
    maximumFractionDigits: noDecimals ? 0 : maximumFractionDigits,
  };

  return new Intl.NumberFormat(locale, formatOptions).format(amount);
}

/**
 * Formats an ISO timestamp in the firm's timezone, so the server and the browser print the same text
 * whatever timezone each of them runs in.
 */
export function formatDateTime(
  iso: string,
  timeZone = "America/New_York",
  options: Intl.DateTimeFormatOptions = { dateStyle: "medium", timeStyle: "short" },
) {
  // Newer ICU data puts a narrow no-break space before AM/PM and older data a plain space; use one form.
  return new Intl.DateTimeFormat("en-US", { timeZone, ...options }).format(new Date(iso)).replace(/\u202f/g, " ");
}

/**
 * Formats a date-only value such as "2026-12-24". It has no time and no timezone, so it is read as UTC and
 * printed as UTC; printing it in a local timezone would show the day before.
 */
export function formatDate(isoDate: string) {
  return new Intl.DateTimeFormat("en-US", { timeZone: "UTC", dateStyle: "medium" }).format(new Date(isoDate));
}
