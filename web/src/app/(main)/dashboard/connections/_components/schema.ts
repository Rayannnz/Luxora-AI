// Validation for the form that names a mailbox. The API checks everything again.
import { z } from "zod";

export const mailboxSchema = z.object({
  name: z.string().trim().min(1, "Enter a name for the mailbox.").max(100, "Keep it under 100 characters."),
});

export type MailboxValues = z.infer<typeof mailboxSchema>;
