import type { Metadata } from "next";

import { activeMailbox } from "../_components/mailbox";
import { MailboxLine } from "../_components/mailbox-line";
import { ConversationsTable } from "./_components/conversations-table";
import { getConversations } from "./_components/data";

export const metadata: Metadata = { title: "Conversations" };

export default async function Page() {
  const conversations = await getConversations(await activeMailbox());

  return (
    <div className="flex flex-1 flex-col gap-4">
      <div className="space-y-1">
        <h1 className="text-3xl font-semibold tracking-tight">Conversations</h1>
        <MailboxLine />
        <p className="text-muted-foreground text-sm">
          Matters with more than one email conversation. The ones that most look like one conversation that was split
          come first: the same person, written to by different staff or from different mailboxes. Open a matter to see
          its conversations and to say what they are. An email that could not be tied to a matter is in Review.
        </p>
      </div>
      <ConversationsTable conversations={conversations} />
    </div>
  );
}
