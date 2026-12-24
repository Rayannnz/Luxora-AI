import { z } from "zod";

import { apiGet } from "@/lib/api";

import { timestampSchema } from "../../_components/shared-schemas";

const auditEventSchema = z.object({
  id: z.string(),
  createdAt: timestampSchema,
  actorType: z.enum(["user", "system"]),
  actor: z.string(),
  event: z.string(),
  resource: z.string(),
  details: z.string(),
});

/** One row of the audit trail (PRD section 10, `audit_events`). Details arrive already redacted. */
export type AuditEvent = z.infer<typeof auditEventSchema>;

export const auditEventsSchema = z.array(auditEventSchema);

export async function getAuditEvents(): Promise<AuditEvent[]> {
  return apiGet("/v1/audit-events", auditEventsSchema);
}
