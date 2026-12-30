import Link from "next/link";
import { redirect } from "next/navigation";

import { ArrowLeft, Info } from "lucide-react";
import type { Metadata } from "next";

import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { formatDateTime } from "@/lib/utils";

import { sentByText } from "../../_components/sent-by";
import { StatusBadge } from "../../_components/status-badges";
import { ThreadMessages } from "../../_components/thread-messages";
import { ConversationActions } from "../_components/conversation-actions";
import { getConversation, type MatterThread } from "../_components/data";
import { MatterWork } from "../_components/matter-work";
import { CONFIDENCE_WORDS, hiddenText, STATUS_WORDS } from "../_components/words";

interface Props {
  params: Promise<{ id: string }>;
}

export const metadata: Metadata = { title: "Conversations of a matter" };

/** Who is in a conversation, with what Clio says about each address. A name from the email itself is never shown. */
function People({ conversation }: { conversation: MatterThread }) {
  if (conversation.participants.length === 0) return null;
  return (
    <ul className="flex flex-col gap-1 text-sm">
      {conversation.participants.map((person) => (
        <li key={person.email} className="flex flex-wrap items-baseline gap-x-2">
          <span className="font-medium break-all">{person.name || person.email}</span>
          {person.name ? <span className="text-muted-foreground break-all">{person.email}</span> : null}
          <span className="text-muted-foreground">
            {person.firm ? "The firm" : person.role || "Not a contact of this matter"}
          </span>
        </li>
      ))}
    </ul>
  );
}

function ConversationCard({ conversation }: { conversation: MatterThread }) {
  const where = [conversation.mailbox, ...conversation.alsoIn].join(" and ");
  return (
    <Card>
      <CardHeader>
        <CardTitle className="leading-snug">{conversation.subject || "No subject"}</CardTitle>
        <CardDescription>
          In {where}. {conversation.how}
          {conversation.lastMessageAt
            ? ` ${conversation.messages === 1 ? "1 email" : `${conversation.messages} emails`}, the last on ${formatDateTime(conversation.lastMessageAt)}.`
            : ""}
        </CardDescription>
      </CardHeader>
      <CardContent className="flex flex-col gap-4">
        <People conversation={conversation} />
        {conversation.senders.length > 0 ? (
          <div className="text-sm">
            <div className="text-muted-foreground">Written for the firm by</div>
            <ul>
              {conversation.senders.map((by) => (
                <li key={`${by.how} ${by.address}`}>{sentByText(by)}</li>
              ))}
            </ul>
          </div>
        ) : null}
        {conversation.unavailable ? (
          <p className="text-muted-foreground text-sm">{conversation.unavailable}</p>
        ) : (
          <ThreadMessages messages={conversation.thread} />
        )}
      </CardContent>
    </Card>
  );
}

export default async function Page({ params }: Props) {
  const { id } = await params;
  const matter = await getConversation(id);

  // A matter has a page only while it has two conversations the person may see. Taking one off the matter can end
  // that, and the list is then the place to be.
  if (!matter) redirect("/dashboard/conversations");

  const status = STATUS_WORDS[matter.status];
  const overlap = CONFIDENCE_WORDS[matter.confidence];

  return (
    <div className="flex flex-col gap-4 md:gap-6">
      <div className="space-y-2">
        <Link
          href="/dashboard/conversations"
          className="text-muted-foreground hover:text-foreground inline-flex items-center gap-1 text-sm"
        >
          <ArrowLeft className="size-4" aria-hidden="true" />
          Back to the conversations
        </Link>
        <div className="flex flex-wrap items-center gap-3">
          <h1 className="text-3xl font-semibold tracking-tight">{matter.matter}</h1>
          <StatusBadge tone={status.tone}>{status.label}</StatusBadge>
          <StatusBadge tone={overlap.tone}>Overlap: {overlap.label}</StatusBadge>
        </div>
        <p className="text-muted-foreground text-sm">{matter.client || "Client not named in Clio"}</p>
      </div>

      <Alert>
        <Info aria-hidden="true" />
        <AlertTitle>We detected multiple email conversations associated with this matter.</AlertTitle>
        <AlertDescription>
          {matter.reason}
          {matter.hidden > 0 ? ` ${hiddenText(matter.hidden)}: they are not shown here.` : ""}
          {matter.decidedBy && matter.decidedAt
            ? ` Last decided by ${matter.decidedBy} on ${formatDateTime(matter.decidedAt)}.`
            : ""}
        </AlertDescription>
      </Alert>

      <MatterWork
        matterId={matter.matterId}
        matter={matter.matter}
        context={matter.context}
        newThread={matter.newThread}
        // Without the emails: the page shows those, and this part of it runs in the browser.
        conversations={matter.conversations.map((conversation) => ({
          id: conversation.id,
          subject: conversation.subject,
          mailboxId: conversation.mailboxId,
          mailbox: conversation.mailbox,
          unreadable: conversation.unavailable !== "",
          people: conversation.participants
            .filter((person) => !person.firm)
            .map(({ email, name, role }) => ({ email, name, role })),
        }))}
      />

      <div className="grid grid-cols-1 gap-4 xl:grid-cols-5">
        <div className="flex flex-col gap-4 xl:col-span-3">
          {matter.conversations.map((conversation) => (
            <ConversationCard key={conversation.id} conversation={conversation} />
          ))}
        </div>
        <div className="flex flex-col gap-4 xl:col-span-2">
          <ConversationActions
            matterId={matter.matterId}
            status={matter.status}
            conversations={matter.conversations.map(({ id: conversationId, subject, mailbox }) => ({
              id: conversationId,
              subject,
              mailbox,
            }))}
          />
        </div>
      </div>
    </div>
  );
}
