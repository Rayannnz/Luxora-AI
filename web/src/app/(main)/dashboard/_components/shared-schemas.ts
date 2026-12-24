// Values that more than one API answer uses.
import { z } from "zod";

/** The two Gmail labels every firm uses (PRD FR-08). */
export const gmailLabelSchema = z.enum(["Task Draft (Clio)", "Email Replies"]);

/** Task classification, decided by the backend and never by the web app (PRD FR-03). */
export const dueStatusSchema = z.enum(["due_today", "overdue", "upcoming", "completed", "inactive", "needs_review"]);

export const userRoleSchema = z.enum(["administrator", "staff"]);

/** An RFC 3339 time. Checked here because printing an invalid one would fail the whole screen. */
export const timestampSchema = z.iso.datetime({ offset: true });
