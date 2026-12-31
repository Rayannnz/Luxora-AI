// Validation for the form of one contact. The API checks everything again.
import { z } from "zod";

export const contactSchema = z.object({
  name: z.string().trim().min(1, "Enter the person's name.").max(100, "Keep it under 100 characters."),
  email: z.string().trim().pipe(z.email("Enter an email address, such as name@example.com.")),
});

export type ContactValues = z.infer<typeof contactSchema>;
