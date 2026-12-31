import { cn } from "cn";

import { Card } from "@/components/ui/card";

import type { WatchedMailbox } from "../../_components/email/data";
import { TONE_TEXT } from "../../_components/status-badges";
import { checkedNote } from "./queue";

/** Each mailbox the lists are read from: how fresh it is, and how much waits in it. */
export function MailboxPanel({ mailboxes }: { mailboxes: WatchedMailbox[] }) {
  return (
    <Card className="gap-0 p-0">
      <section aria-labelledby="mailboxes-heading">
        <div className="border-b px-5 py-4">
          <h2 id="mailboxes-heading" className="font-medium">
            Mailboxes
          </h2>
          <p className="text-muted-foreground mt-0.5 text-xs">
            Gmail is checked about once a minute. Times are New York time.
          </p>
        </div>
        <ul className="divide-y">
          {mailboxes.map((mailbox) => (
            <li key={mailbox.id} className="flex items-start justify-between gap-4 px-5 py-3.5">
              <div className="min-w-0">
                <div className="font-medium">{mailbox.name}</div>
                <div className="text-muted-foreground text-xs wrap-anywhere">{mailbox.address}</div>
                <div
                  className={cn(
                    "mt-2 flex items-center gap-1.5 text-xs",
                    mailbox.connected ? "text-muted-foreground" : TONE_TEXT.danger,
                  )}
                >
                  <span
                    className={cn("size-1.5 shrink-0 rounded-full bg-current", mailbox.connected && TONE_TEXT.success)}
                    aria-hidden="true"
                  />
                  {checkedNote(mailbox)}
                </div>
              </div>
              {mailbox.connected && (
                <div className="shrink-0 text-right tabular-nums">
                  <div className="font-semibold">{mailbox.count}</div>
                  <div className="text-muted-foreground text-xs">waiting</div>
                </div>
              )}
            </li>
          ))}
        </ul>
      </section>
    </Card>
  );
}
