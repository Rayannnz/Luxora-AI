import type { Metadata } from "next";

import { AuditTable } from "./_components/audit-table";
import { getAuditEvents } from "./_components/data";

export const metadata: Metadata = { title: "Audit log" };

export default async function Page() {
  const events = await getAuditEvents();

  return (
    <div className="flex flex-1 flex-col gap-4">
      <div className="space-y-1">
        <h1 className="text-3xl font-semibold tracking-tight">Audit log</h1>
        <p className="text-muted-foreground text-sm">
          Every decision and action, by people and by the system, newest first. Times are New York time. Sensitive
          content is left out of the details.
        </p>
      </div>
      <AuditTable events={events} />
    </div>
  );
}
