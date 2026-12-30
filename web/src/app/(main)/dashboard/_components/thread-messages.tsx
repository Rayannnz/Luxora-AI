import { ChevronRight } from "lucide-react";

import { formatDateTime } from "@/lib/utils";

import { splitQuoted } from "../review/_components/thread-text";
import { sentByText } from "./sent-by";
import { StatusBadge } from "./status-badges";
import type { ThreadMessage } from "./thread-message";

/** The emails of one conversation, oldest first, as plain text. Only the latest is open. */
export function ThreadMessages({ messages }: { messages: ThreadMessage[] }) {
  return (
    <ol className="flex flex-col gap-3">
      {messages.map((message, i) => {
        const { text, quoted } = splitQuoted(message.body);
        return (
          <li key={message.id} className="rounded-lg border">
            {/* A long conversation hid the one message to read. Only the latest is open. */}
            <details open={i === messages.length - 1} className="group">
              <summary className="flex cursor-pointer list-none flex-wrap items-center justify-between gap-2 rounded-lg p-3 [&::-webkit-details-marker]:hidden">
                <div className="flex min-w-0 items-center gap-2 text-sm">
                  <ChevronRight
                    className="text-muted-foreground size-4 shrink-0 transition-transform group-open:rotate-90"
                    aria-hidden="true"
                  />
                  <span className="min-w-0">
                    <span className="font-medium break-all">{message.from}</span>
                    <span className="text-muted-foreground break-all">
                      {" "}
                      to {message.to}
                      {message.cc ? `, copy to ${message.cc}` : ""}
                    </span>
                    {/* Only the firm's own sent mail has a proven sender. Never a guess from a name. */}
                    {message.sentBy ? (
                      <span className="text-muted-foreground block text-xs break-all">
                        {sentByText(message.sentBy)} · mailbox {message.mailbox}
                      </span>
                    ) : null}
                  </span>
                </div>
                <div className="flex items-center gap-2">
                  <StatusBadge tone={message.fromFirm ? "neutral" : "info"}>
                    {message.fromFirm ? "Firm" : "Other party"}
                  </StatusBadge>
                  <time dateTime={message.sentAt} className="text-muted-foreground text-xs tabular-nums">
                    {formatDateTime(message.sentAt)}
                  </time>
                </div>
              </summary>
              <div className="px-3 pb-3">
                {/* Email text is untrusted: React prints it as text, and it is never rendered as HTML. */}
                <p className="text-sm whitespace-pre-wrap">{text}</p>
                {quoted ? (
                  <details className="mt-3">
                    <summary className="text-muted-foreground cursor-pointer text-xs">
                      Earlier messages repeated in this email
                    </summary>
                    <p className="text-muted-foreground mt-2 text-sm whitespace-pre-wrap">{quoted}</p>
                  </details>
                ) : null}
              </div>
            </details>
          </li>
        );
      })}
    </ol>
  );
}
