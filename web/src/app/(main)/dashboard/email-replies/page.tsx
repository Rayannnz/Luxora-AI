import type { Metadata } from "next";

import { MailboxProblems } from "../_components/email/category-parts";
import { getEmailReplies } from "../_components/email/data";
import { activeMailbox } from "../_components/mailbox";
import { MailboxLine } from "../_components/mailbox-line";
import { AutoRefresh } from "../daily-report/_components/auto-refresh";
import { RepliesTable } from "./_components/replies-table";

export const metadata: Metadata = { title: "Email Replies" };

/** What the firm did with the email that arrived: what waits, what has a draft, and what was answered. */
export default async function Page() {
  const answer = await getEmailReplies(await activeMailbox());
  const replies = answer.replies.map((reply) => {
    const mailbox = answer.mailboxes.find(({ id }) => id === reply.mailboxId);
    return { ...reply, mailbox: mailbox?.name ?? "Mailbox", mailboxAddress: mailbox?.address ?? "" };
  });

  return (
    <div className="flex flex-1 flex-col gap-4 md:gap-6">
      <div className="space-y-1">
        <h1 className="text-3xl font-semibold tracking-tight">Email Replies</h1>
        <MailboxLine />
        <p className="text-muted-foreground text-sm">
          The latest conversations in which somebody outside the firm wrote, and what the firm did after it. The status
          comes from what is in Gmail: a conversation is completed only when the firm sent the last email, never because
          a draft exists.
        </p>
      </div>
      <AutoRefresh />
      <MailboxProblems mailboxes={answer.mailboxes} />
      <RepliesTable replies={replies} />
    </div>
  );
}
