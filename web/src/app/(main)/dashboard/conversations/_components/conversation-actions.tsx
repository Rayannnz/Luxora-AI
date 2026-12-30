"use client";

import { useId, useState } from "react";

import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Checkbox } from "@/components/ui/checkbox";
import { Field, FieldLabel, FieldLegend, FieldSet } from "@/components/ui/field";

import { ConfirmButton } from "../../_components/confirm-button";
import { useAction } from "../../_components/use-action";
import { decideConversations, takeOffMatter } from "./actions";
import type { STATUSES } from "./words";

interface Props {
  matterId: string;
  status: (typeof STATUSES)[number];
  conversations: { id: string; subject: string; mailbox: string }[];
}

/** What a person can say about a matter's conversations. Nothing here writes to Gmail. */
export function ConversationActions({ matterId, status, conversations }: Props) {
  const id = useId();
  const { pending, run } = useAction();
  const [chosen, setChosen] = useState<string[]>([]);

  return (
    <Card>
      <CardHeader>
        <CardTitle className="leading-none">What are these conversations?</CardTitle>
        <CardDescription>
          Your answer is kept with the matter and recorded in the audit log. Nothing changes in Gmail: the conversations
          stay as they are.
        </CardDescription>
      </CardHeader>
      <CardContent className="flex flex-col gap-5">
        <div className="flex flex-wrap gap-2">
          <Button
            disabled={pending}
            onClick={() => run(() => decideConversations(matterId, "reviewed"), "Marked as reviewed")}
          >
            Mark as reviewed
          </Button>
          <Button
            variant="outline"
            disabled={pending}
            onClick={() => run(() => decideConversations(matterId, "keep_separate"), "Kept separate")}
          >
            Keep separate
          </Button>
          {status !== "open" ? (
            <Button
              variant="outline"
              disabled={pending}
              onClick={() => run(() => decideConversations(matterId, "reopen"), "Opened again")}
            >
              Open again
            </Button>
          ) : null}
        </div>
        <p className="text-muted-foreground text-sm">
          A matter that was reviewed or kept separate is open again when another conversation joins it.
        </p>

        <FieldSet className="gap-2">
          <FieldLegend variant="label">Not this matter's</FieldLegend>
          <p className="text-muted-foreground text-sm">
            Tick a conversation that does not belong to this matter. It leaves the matter for good.
          </p>
          {conversations.map((conversation) => (
            <Field key={conversation.id} orientation="horizontal" className="w-auto">
              <Checkbox
                id={`${id}-${conversation.id}`}
                checked={chosen.includes(conversation.id)}
                onCheckedChange={(checked) =>
                  setChosen(checked ? [...chosen, conversation.id] : chosen.filter((one) => one !== conversation.id))
                }
              />
              <FieldLabel htmlFor={`${id}-${conversation.id}`} className="font-normal">
                {conversation.subject || "No subject"} ({conversation.mailbox})
              </FieldLabel>
            </Field>
          ))}
          <div>
            <ConfirmButton
              variant="outline"
              disabled={pending || chosen.length === 0}
              title={chosen.length === 1 ? "Take this conversation off the matter?" : "Take these off the matter?"}
              description="It will no longer be listed under this matter, and the system will not link it to this matter again. The emails themselves stay in Gmail."
              confirmLabel="Take off the matter"
              onConfirm={() =>
                run(() => takeOffMatter(matterId, chosen), "Taken off the matter", { onStart: () => setChosen([]) })
              }
            >
              Take off the matter
            </ConfirmButton>
          </div>
        </FieldSet>
      </CardContent>
    </Card>
  );
}
