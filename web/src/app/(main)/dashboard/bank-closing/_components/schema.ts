// Validation for a bank closing file. The API has the same rules (backend/internal/api/bankfiles.go) and checks again.
import { z } from "zod";

/** The only statuses there are, in the order the screen lists them. */
export const BANK_STATUSES = ["Scheduled", "Active", "Adjourned", "Hold", "Closed", "Dead"] as const;

export type BankStatus = (typeof BANK_STATUSES)[number];

const text = (limit: number) => z.string().trim().max(limit, `Keep it to ${limit} characters.`);

/** A date of a date field, or empty. A year such as 0026 is a slip of the keyboard. */
const date = z.union([z.literal(""), z.iso.date().refine((value) => value >= "1900")], {
  error: "Enter a date, such as 2026-12-07.",
});

/** An existing file. Old files lack most fields, so only the address is needed. */
export const bankFileFormSchema = z.object({
  status: z.enum(BANK_STATUSES, { error: "Choose one of the six statuses." }),
  clioNumber: text(40),
  receivedOn: date,
  propertyAddress: text(300).min(1, "Enter the property address."),
  client: text(250),
  lender: text(250),
  referredBy: text(250),
  fileCategory: text(150),
  issues: text(4000),
  titleCtc: text(250),
  lenderCtc: text(250),
  closedOn: date,
  remarks: text(4000),
});

export type BankFileValues = z.infer<typeof bankFileFormSchema>;

export const newBankFileSchema = bankFileFormSchema.extend({
  receivedOn: date.refine((value) => value !== "", "Enter the date the file was received."),
  client: text(250).min(1, "Enter the client."),
  lender: text(250).min(1, "Enter the lender."),
});
