// Validation for the form that adds a user. The API checks everything again.
import { z } from "zod";

import { newPasswordSchema, userRoleSchema } from "../../_components/shared-schemas";

export const newUserSchema = z.object({
  name: z.string().trim().min(1, "Enter the person's name.").max(100, "Keep it under 100 characters."),
  email: z.string().trim().pipe(z.email("Enter an email address, such as name@example.com.")),
  role: userRoleSchema,
});

export type NewUserValues = z.infer<typeof newUserSchema>;

/** The password an administrator gives a person. */
export const passwordSchema = z.object({ password: newPasswordSchema });

export type PasswordValues = z.infer<typeof passwordSchema>;
