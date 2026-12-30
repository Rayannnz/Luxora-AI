import { z } from "zod";

import { apiGet } from "@/lib/api";

import { timestampSchema, userRoleSchema } from "../../_components/shared-schemas";

export type UserRole = z.infer<typeof userRoleSchema>;

const appUserSchema = z.object({
  id: z.string(),
  name: z.string(),
  email: z.string(),
  role: userRoleSchema,
  lastSignInAt: timestampSchema.nullable(),
  /**
   * False for a staff member whom an administrator limited to `mailboxes`: they see the daily report and the
   * review queue of those only. An administrator always sees every mailbox.
   */
  allMailboxes: z.boolean(),
  mailboxes: z.array(z.string()),
  /** Whether the person can sign in with a password, beside Google. The password itself is nobody's to read. */
  hasPassword: z.boolean(),
});

export type AppUser = z.infer<typeof appUserSchema>;

export const usersSchema = z.array(appUserSchema);

export async function getUsers(): Promise<AppUser[]> {
  return apiGet("/v1/users", usersSchema);
}
