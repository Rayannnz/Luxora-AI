// Validation for the form that names a mailbox. The API checks everything again.
import { z } from "zod";

export const mailboxSchema = z.object({
  name: z.string().trim().min(1, "Enter a name for the mailbox.").max(100, "Keep it under 100 characters."),
});

export type MailboxValues = z.infer<typeof mailboxSchema>;

/** The Clio matter fields typed into the form, one on each line. */
export const matterFields = (text: string): string[] =>
  text
    .split("\n")
    .map((name) => name.trim())
    .filter((name) => name !== "");

/** The form that says which matters a mailbox handles. */
export const mattersSchema = z.object({
  fields: z
    .string()
    .refine((text) => matterFields(text).length <= 20, "Keep it to 20 fields.")
    .refine(
      (text) => matterFields(text).every((name) => name.length <= 200),
      "Keep each field name under 200 characters.",
    )
    .refine((text) => {
      const names = matterFields(text).map((name) => name.toLowerCase());
      return new Set(names).size === names.length;
    }, "A field is in the list twice."),
});

export type MattersValues = z.infer<typeof mattersSchema>;

/**
 * What the system may send from one mailbox without a person (PRD FR-09), as its dialog shows it. A change is
 * saved one switch at a time (`saveSending`).
 */
export const sendingSchema = z.object({
  reminders: z.boolean("Choose on or off."),
  answers: z.boolean("Choose on or off."),
});

export type SendingValues = z.infer<typeof sendingSchema>;
