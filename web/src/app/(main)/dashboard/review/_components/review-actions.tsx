"use client";

import { useState } from "react";

import { useRouter } from "next/navigation";

import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardFooter, CardHeader, CardTitle } from "@/components/ui/card";
import { Label } from "@/components/ui/label";
import { RadioGroup, RadioGroupItem } from "@/components/ui/radio-group";
import { Textarea } from "@/components/ui/textarea";

import { ConfirmButton } from "../../_components/confirm-button";
import { GmailLabelBadge } from "../../_components/status-badges";
import { useAction } from "../../_components/use-action";
import { type Decision, decide } from "./actions";
import type { ReviewItem } from "./data";

interface ActionProps {
  item: ReviewItem;
  /** Sends the decision. When the API accepts it, confirms with the message and goes back to the queue. */
  onDecide: (decision: Decision, message: string) => void;
  /** True while a decision is being sent. */
  pending: boolean;
}

function ClioChange({ item, onDecide, pending }: ActionProps) {
  return (
    <Card>
      <CardHeader>
        <CardTitle className="leading-none">Proposed Clio change</CardTitle>
        <CardDescription>
          {item.proposedChange?.summary}. On approval the system reads the task again and checks business hours before
          it changes anything in Clio.
        </CardDescription>
      </CardHeader>
      <CardContent className="flex flex-col gap-3">
        <dl className="grid grid-cols-[auto_1fr] gap-x-4 gap-y-2 text-sm">
          {item.proposedChange?.fields.map((field) => (
            <div key={field.name} className="contents">
              <dt className="text-muted-foreground">{field.name}</dt>
              <dd className="min-w-0">{field.value}</dd>
            </div>
          ))}
        </dl>
        <p className="text-muted-foreground text-sm">{item.proposedChange?.note}</p>
      </CardContent>
      <CardFooter className="gap-2">
        <Button disabled={pending} onClick={() => onDecide({ action: "approve" }, `Approved ${item.id}`)}>
          Approve
        </Button>
        <Button
          variant="outline"
          disabled={pending}
          onClick={() => onDecide({ action: "reject" }, `Rejected ${item.id}`)}
        >
          Reject
        </Button>
      </CardFooter>
    </Card>
  );
}

function DraftCheck({ item, onDecide, pending }: ActionProps) {
  const [draft, setDraft] = useState(item.draft ?? "");
  const isEmpty = !draft.trim();
  // The text goes to the API only when it was edited; otherwise the draft stays as it is.
  const approve = (message: string) =>
    onDecide({ action: "approve", draft: draft === item.draft ? undefined : draft }, message);

  return (
    <Card>
      <CardHeader>
        <CardTitle className="leading-none">Draft reply</CardTitle>
        <CardDescription>
          Edit the text if needed. On approval the system writes your changes to the draft in Gmail
          {item.approvalSends
            ? " and sends it, unless the conversation has moved on since you opened this item. This firm has switched on the sending of answers."
            : ". Nothing is sent: staff send the draft from Gmail."}
        </CardDescription>
      </CardHeader>
      <CardContent className="flex flex-col gap-3">
        <div className="flex flex-col gap-2">
          <Label htmlFor="draft">Draft text</Label>
          <Textarea id="draft" rows={12} value={draft} onChange={(event) => setDraft(event.target.value)} />
        </div>
        {item.label && (
          <div className="flex items-center gap-2 text-sm">
            <span className="text-muted-foreground">Gmail label on the conversation</span>
            <GmailLabelBadge label={item.label} />
          </div>
        )}
      </CardContent>
      <CardFooter className="gap-2">
        {item.approvalSends ? (
          <ConfirmButton
            disabled={pending || isEmpty}
            title="Send this answer?"
            description={`The email goes to ${item.person ?? "the sender of the email it answers"} now, or when business hours begin if the firm is closed. A sent email cannot be taken back. If a new message has arrived in the conversation since you opened this item, nothing is sent and the item comes back to the queue.`}
            confirmLabel="Approve and send"
            onConfirm={() => approve(`Approved the draft for ${item.id}, to be sent`)}
          >
            Approve and send
          </ConfirmButton>
        ) : (
          <Button disabled={pending || isEmpty} onClick={() => approve(`Approved the draft for ${item.id}`)}>
            Approve draft
          </Button>
        )}
        <Button
          variant="outline"
          disabled={pending}
          onClick={() => onDecide({ action: "reject" }, `Rejected the draft for ${item.id}`)}
        >
          Reject draft
        </Button>
      </CardFooter>
    </Card>
  );
}

function UnclearMatch({ item, onDecide, pending }: ActionProps) {
  const [candidateId, setCandidateId] = useState(item.candidates[0]?.id ?? "");
  const chosen = item.candidates.find((candidate) => candidate.id === candidateId);

  return (
    <Card>
      <CardHeader>
        <CardTitle className="leading-none">Choose the matter</CardTitle>
        <CardDescription>
          Pick the matter this email belongs to. An answer is written only after the email is matched. It waits in Gmail
          as a draft, or is sent if this firm has switched on the sending of answers and it passes every check.
        </CardDescription>
      </CardHeader>
      <CardContent>
        <RadioGroup value={candidateId} onValueChange={setCandidateId} aria-label="Possible matters">
          {item.candidates.map((candidate) => (
            <div key={candidate.id} className="flex items-start gap-3 rounded-lg border p-3">
              <RadioGroupItem value={candidate.id} id={candidate.id} className="mt-0.5" />
              <Label htmlFor={candidate.id} className="flex-col items-start gap-1 leading-snug font-normal">
                <span className="font-medium">{candidate.matter}</span>
                <span className="text-muted-foreground">{candidate.task}</span>
                <span className="text-muted-foreground">
                  {Math.round(candidate.confidence * 100)}% match. {candidate.evidence}
                </span>
              </Label>
            </div>
          ))}
        </RadioGroup>
      </CardContent>
      <CardFooter className="gap-2">
        <Button
          disabled={pending || !chosen}
          onClick={() => onDecide({ action: "match", candidateId }, `Matched ${item.id} to ${chosen?.matter}`)}
        >
          Match to this matter
        </Button>
        <Button
          variant="outline"
          disabled={pending}
          onClick={() => onDecide({ action: "no_match" }, `Marked ${item.id} as matching no matter`)}
        >
          None of these
        </Button>
      </CardFooter>
    </Card>
  );
}

function Manual({ item, onDecide, pending }: ActionProps) {
  return (
    <Card>
      <CardHeader>
        <CardTitle className="leading-none">Handle by hand</CardTitle>
        <CardDescription>
          The system took no action on this task. Deal with it in Gmail or Clio, then mark it as reviewed.
        </CardDescription>
      </CardHeader>
      <CardFooter>
        <Button disabled={pending} onClick={() => onDecide({ action: "reviewed" }, `Marked ${item.id} as reviewed`)}>
          Mark as reviewed
        </Button>
      </CardFooter>
    </Card>
  );
}

/** The decision a person can take, which depends on why the item is in the queue. */
export function ReviewActions({ item }: { item: ReviewItem }) {
  const router = useRouter();

  const { pending, run } = useAction();

  const onDecide = (decision: Decision, message: string) =>
    // The last message of the thread and what approving does, as this screen shows them, not as they may be by now.
    run(() => decide(item.id, decision, item.thread.at(-1)?.id, item.approvalSends), message, {
      onResult: (result) => {
        // An item that someone else already decided has nothing left to do here either.
        if (result.ok || result.code === "already_decided") router.push("/dashboard/review");
      },
    });

  switch (item.kind) {
    case "clio_change":
      return <ClioChange item={item} onDecide={onDecide} pending={pending} />;
    case "draft_check":
      return <DraftCheck item={item} onDecide={onDecide} pending={pending} />;
    case "unclear_match":
      return <UnclearMatch item={item} onDecide={onDecide} pending={pending} />;
    case "manual":
      return <Manual item={item} onDecide={onDecide} pending={pending} />;
  }
}
