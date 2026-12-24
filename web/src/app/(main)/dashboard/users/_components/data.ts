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
});

export type AppUser = z.infer<typeof appUserSchema>;

export const usersSchema = z.array(appUserSchema);

export async function getUsers(): Promise<AppUser[]> {
  return apiGet("/v1/users", usersSchema);
}
