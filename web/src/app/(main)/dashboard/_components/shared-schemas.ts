// Values that more than one API answer uses.
import { z } from "zod";

/** The two Gmail labels every firm uses (PRD FR-08). */
export const gmailLabelSchema = z.enum(["Task Draft (Clio)", "Email Replies"]);

/** Task classification, decided by the backend and never by the web app (PRD FR-03). */
export const dueStatusSchema = z.enum(["due_today", "overdue", "upcoming", "completed", "inactive", "needs_review"]);

export const userRoleSchema = z.enum(["administrator", "staff"]);

/** A new password, as the API accepts it: bcrypt reads no more than 72 characters. */
export const newPasswordSchema = z
  .string()
  .min(10, "Use at least 10 characters.")
  .max(72, "Use at most 72 characters.");

/** A person's own new password, with the current one to prove that it is them. */
export const ownPasswordSchema = z.object({
  current: z.string().min(1, "Enter your current password."),
  password: newPasswordSchema,
});

export type OwnPasswordValues = z.infer<typeof ownPasswordSchema>;

/** An RFC 3339 time. Checked here because printing an invalid one would fail the whole screen. */
export const timestampSchema = z.iso.datetime({ offset: true });
