"use client";

import { Card, CardContent, CardDescription, CardFooter, CardHeader, CardTitle } from "@/components/ui/card";

import { ConfirmButton } from "../../_components/confirm-button";
import { useAction } from "../../_components/use-action";
import { resetData } from "./actions";

const CLEARED = [
  "The daily reports, the follow-ups and their reminder history",
  "The review items and their approvals",
  "The emails that were noted, and the conversations of matters with the AI's context",
  "What the email dashboard and the email replies keep about each conversation",
  "Lexora's copy of Clio's tasks, matters, contacts and fields",
  "The record of what Lexora drafted, sent or labelled, and its AI call records",
  "The audit log. One new line says who reset the data, and when",
];

const KEPT = [
  "Users, and who is signed in",
  "Settings, instructions and the AI evaluation",
  "Connections and their labels",
  "The priority contacts, VIP clients and lead sources",
  "The bank closing files",
];

/** Empties the firm's work. What goes and what stays is the API's (`POST /v1/settings/reset-data`); this card only says it. */
export function ResetData() {
  const { pending, run } = useAction();

  return (
    <Card>
      <CardHeader>
        <CardTitle className="leading-none">Reset data</CardTitle>
        <CardDescription>
          Starts this firm over with an empty dashboard. Nothing is changed in Gmail or Clio, and it cannot be undone.
        </CardDescription>
      </CardHeader>
      <CardContent className="grid gap-5 text-sm sm:grid-cols-2">
        <div>
          <div className="font-medium">Deleted</div>
          <ul className="text-muted-foreground list-disc pl-5">
            {CLEARED.map((line) => (
              <li key={line}>{line}</li>
            ))}
          </ul>
        </div>
        <div>
          <div className="font-medium">Kept</div>
          <ul className="text-muted-foreground list-disc pl-5">
            {KEPT.map((line) => (
              <li key={line}>{line}</li>
            ))}
          </ul>
        </div>
        <p className="sm:col-span-2">
          Automatic sending is switched off for every mailbox. After a reset Lexora no longer knows which reminders it
          already wrote, so it writes them again, and as drafts they cannot reach anyone a second time. While Clio stays
          connected, its tasks are read again at the next check.
        </p>
      </CardContent>
      <CardFooter>
        <ConfirmButton
          variant="destructive"
          disabled={pending}
          title="Reset this firm's data?"
          description="Every report, review item, follow-up, noted email and conversation is deleted, with Lexora's copy of Clio and the audit log. Users, settings, connections, the contact lists and the bank closing files stay, and automatic sending is switched off. Nothing is changed in Gmail or Clio. This cannot be undone."
          confirmLabel="Reset data"
          onConfirm={() => run(resetData, "The data was reset")}
        >
          Reset data
        </ConfirmButton>
      </CardFooter>
    </Card>
  );
}
