// The form of a task's custom reminder. The API checks the day again, by the firm's date.
import { z } from "zod";

export const reminderSchema = z.object({ on: z.iso.date("Choose a date.") });

export type ReminderValues = z.infer<typeof reminderSchema>;

/** A reminder can be set for today and up to this many days ahead. */
export const MOST_DAYS = 365;

/**
 * The date that is so many days after the firm's today, which the API gives: the browser's own date can be another one.
 * "" when the text is no whole number of days that a reminder can be set for.
 */
export function inDays(today: string, days: string): string {
  if (!/^\d{1,3}$/.test(days.trim()) || Number(days) > MOST_DAYS) return "";
  const date = new Date(today); // a date alone is read as UTC, and is counted and printed in UTC
  date.setUTCDate(date.getUTCDate() + Number(days));
  return date.toISOString().slice(0, 10);
}
