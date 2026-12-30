import { cache } from "react";

import { z } from "zod";

import { apiGet } from "@/lib/api";

import { userRoleSchema } from "./shared-schemas";

export const meSchema = z.object({
  id: z.string(),
  name: z.string(),
  email: z.string(),
  role: userRoleSchema,
  firmName: z.string(),
  /** Until the person accepts the firm, the API refuses everything else, and `apiGet` leads to `auth/confirm`. */
  mustConfirmFirm: z.boolean(),
  /** The administrator who added them. Empty when nobody of the firm did, or once the firm is accepted. */
  addedBy: z.string(),
  /** False for a staff member whom an administrator limited to chosen mailboxes. */
  allMailboxes: z.boolean(),
  /** Whether they can sign in with a password, and so change it. An administrator gives the first one. */
  hasPassword: z.boolean(),
});

/** The signed-in user. */
export type Me = z.infer<typeof meSchema>;

/** Asked for once per request, however many components need it. */
export const getMe = cache(() => apiGet("/v1/me", meSchema));
