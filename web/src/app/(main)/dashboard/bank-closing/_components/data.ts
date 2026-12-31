import { z } from "zod";

import { apiGet } from "@/lib/api";

import { BANK_STATUSES } from "./schema";

const bankFileSchema = z.object({
  id: z.string(),
  status: z.enum(BANK_STATUSES),
  clioNumber: z.string(),
  receivedOn: z.iso.date().nullable(),
  propertyAddress: z.string(),
  client: z.string(),
  lender: z.string(),
  referredBy: z.string(),
  fileCategory: z.string(),
  issues: z.string(),
  /** A date or a short note, as somebody typed it. So is `lenderCtc`. */
  titleCtc: z.string(),
  lenderCtc: z.string(),
  closedOn: z.iso.date().nullable(),
  remarks: z.string(),
  /** Goes back with a change, so that the API can tell when somebody else saved in between. */
  version: z.number(),
  /** The month of `closedOn` as YYYY-MM, worked out by the API. */
  monthYear: z
    .string()
    .regex(/^\d{4}-(0[1-9]|1[0-2])$/)
    .nullable(),
});

export type BankFile = z.infer<typeof bankFileSchema>;

export const bankFilesSchema = z.array(bankFileSchema);

export async function getBankFiles(): Promise<BankFile[]> {
  return apiGet("/v1/bank-files", bankFilesSchema);
}
