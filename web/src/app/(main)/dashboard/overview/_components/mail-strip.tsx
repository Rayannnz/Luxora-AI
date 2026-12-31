import { Card } from "@/components/ui/card";

import type { EmailAlerts } from "../../_components/email/data";
import { mailFigures } from "./queue";

/**
 * Above the list: how many mailboxes are read, and the mail of the last day in them, whatever became of it. The
 * list below is the part of that mail that still waits. One box with three figures, not three boxes.
 */
export function MailStrip({ answer }: { answer: EmailAlerts }) {
  return (
    <Card className="p-0">
      <dl className="bg-border grid grid-cols-1 gap-px @lg:grid-cols-3">
        {mailFigures(answer).map(({ label, figure, note }) => (
          <div key={label} className="bg-card flex flex-col gap-1.5 px-5 py-4">
            <dt className="text-muted-foreground font-medium">{label}</dt>
            <dd className="text-2xl leading-none font-semibold tracking-tight tabular-nums">{figure}</dd>
            <dd className="text-muted-foreground text-xs">{note}</dd>
          </div>
        ))}
      </dl>
    </Card>
  );
}
