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
  /** True for the one mailbox that reminders are written in for every matter that no other mailbox handles. */
  isDefault: z.boolean(),
  /** The Clio matter fields this mailbox handles: a matter with Yes in one of them is followed up from here. */
  handlesFields: z.array(z.string()),
  /** What the system may send from this mailbox without a person (PRD FR-09). Both are off until switched on. */
  sendReminders: z.boolean(),
  sendAnswers: z.boolean(),
  /** Whether the API lets this mailbox be deleted with its data: one that is not connected, and the default only while no other is connected. */
  canRemove: z.boolean(),
  /** Whether the API would let a mailbox that is still connected be deleted once it is disconnected. */
  canRemoveOnceDisconnected: z.boolean(),
});

export type Connection = z.infer<typeof connectionSchema>;
export type ConnectionStatus = Connection["status"];

export const connectionsSchema = z.object({
  connections: z.array(connectionSchema),
  /** Whether the two labels the system applies exist in each mailbox that reminders are written in. */
  labels: z.array(z.object({ label: gmailLabelSchema, found: z.boolean(), mailbox: z.string() })),
});

export type ConnectionsData = z.infer<typeof connectionsSchema>;

export async function getConnections(): Promise<ConnectionsData> {
  return apiGet("/v1/connections", connectionsSchema);
}
