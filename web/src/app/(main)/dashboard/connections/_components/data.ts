import { z } from "zod";

import { apiGet } from "@/lib/api";

import { gmailLabelSchema, timestampSchema } from "../../_components/shared-schemas";

const connectionSchema = z.object({
  id: z.string(),
  provider: z.enum(["Gmail", "Clio"]),
  name: z.string(),
  account: z.string().nullable(),
  status: z.enum(["connected", "needs_reconnecting", "not_connected"]),
  note: z.string().nullable(),
  permissions: z.array(z.string()),
  /** When the system last read from this account without an error. */
  lastCheckedAt: timestampSchema.nullable(),
  checkedEvery: z.string(),
  /** True for the one mailbox that reminders are sent from. */
  sendsReminders: z.boolean(),
  /** Whether the API lets this mailbox be removed: only one that was never connected and sends no reminders. */
  canRemove: z.boolean(),
});

export type Connection = z.infer<typeof connectionSchema>;
export type ConnectionStatus = Connection["status"];

export const connectionsSchema = z.object({
  connections: z.array(connectionSchema),
  /** Whether the two labels the system applies exist in the mailbox that reminders are sent from. */
  labels: z.array(z.object({ label: gmailLabelSchema, found: z.boolean(), mailbox: z.string() })),
});

export type ConnectionsData = z.infer<typeof connectionsSchema>;

export async function getConnections(): Promise<ConnectionsData> {
  return apiGet("/v1/connections", connectionsSchema);
}
