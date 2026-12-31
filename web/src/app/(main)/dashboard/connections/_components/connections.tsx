"use client";

import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
  AlertDialogTrigger,
} from "@/components/ui/alert-dialog";
import { Button } from "@/components/ui/button";
import {
  Card,
  CardAction,
  CardContent,
  CardDescription,
  CardFooter,
  CardHeader,
  CardTitle,
} from "@/components/ui/card";
import { formatDateTime } from "@/lib/utils";

import { ConfirmButton } from "../../_components/confirm-button";
import { type GmailLabel, GmailLabelBadge, StatusBadge, type Tone } from "../../_components/status-badges";
import { useAction } from "../../_components/use-action";
import { createGmailLabel, disconnect, makeDefault, removeMailbox } from "./actions";
import type { Connection, ConnectionStatus, ConnectionsData } from "./data";
import { disconnectAndRemove } from "./disconnect-and-remove";
import { MailboxDialog } from "./mailbox-dialog";
import { MattersDialog } from "./matters-dialog";
import { SendingDialog } from "./sending-dialog";

const STATUSES: Record<ConnectionStatus, { label: string; tone: Tone }> = {
  connected: { label: "Connected", tone: "success" },
  needs_reconnecting: { label: "Needs reconnecting", tone: "danger" },
  not_connected: { label: "Not connected", tone: "neutral" },
};

/** Leaves for Google's or Clio's own page, so it is a form and not a Server Action. */
function ConnectButton({ connection, children }: { connection: Connection; children: string }) {
  return (
    <form method="post" action="/connect/start">
      <input type="hidden" name="id" value={connection.id} />
      <Button type="submit" aria-label={`${children} ${connection.name}`}>
        {children}
      </Button>
    </form>
  );
}

/** Which matters a mailbox is followed up from, in one sentence. */
function mattersHandled({ isDefault, handlesFields }: Connection): string {
  const fields = handlesFields.join(", ");
  if (isDefault && fields) return `Every matter that no other mailbox handles, and matters with Yes in: ${fields}.`;
  if (isDefault) return "Every matter that no other mailbox handles.";
  if (fields) return `Matters with Yes in: ${fields}.`;
  return "None. This mailbox only answers the email that arrives in it.";
}

/**
 * Disconnect asks first. For a mailbox that the API would let go once it is disconnected, the question has a
 * second answer, which also deletes the mailbox with its data. Plain "Disconnect" stays the first answer: it is
 * often temporary, and deleting cannot be undone.
 */
function DisconnectButton({
  connection,
  disabled,
  onDisconnect,
  onDisconnectAndDelete,
}: {
  connection: Connection;
  disabled: boolean;
  onDisconnect: () => void;
  onDisconnectAndDelete: () => void;
}) {
  return (
    <AlertDialog>
      <AlertDialogTrigger asChild>
        <Button variant="outline" disabled={disabled}>
          Disconnect
        </Button>
      </AlertDialogTrigger>
      {/* Three answers and a longer text need more room than the template's small question. */}
      <AlertDialogContent
        className={connection.canRemoveOnceDisconnected ? "data-[size=default]:sm:max-w-lg" : undefined}
      >
        <AlertDialogHeader>
          <AlertDialogTitle>Disconnect {connection.name}?</AlertDialogTitle>
          <AlertDialogDescription>
            The system stops reading this account and can no longer create drafts, send email or make changes in it. You
            can connect it again at any time.
          </AlertDialogDescription>
          {connection.canRemoveOnceDisconnected && (
            <AlertDialogDescription>
              &quot;Disconnect and delete data&quot; also deletes the mailbox from Lexora. Deleting the mailbox deletes
              its data: its review items, the emails it noted, its conversations, its follow-ups with their reminder
              history, its lines in the daily reports and the record of what was drafted or sent in it. Nothing is
              changed in Gmail. This cannot be undone.
            </AlertDialogDescription>
          )}
        </AlertDialogHeader>
        <AlertDialogFooter>
          <AlertDialogCancel>Cancel</AlertDialogCancel>
          {connection.canRemoveOnceDisconnected && (
            <AlertDialogAction variant="destructive" onClick={onDisconnectAndDelete}>
              Disconnect and delete data
            </AlertDialogAction>
          )}
          <AlertDialogAction onClick={onDisconnect}>Disconnect</AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  );
}

function ConnectionCard({ connection }: { connection: Connection }) {
  const { pending, run } = useAction();
  const status = STATUSES[connection.status];
  const isLinked = connection.status !== "not_connected";
  const isMailbox = connection.provider === "Gmail";
  const sendsReminders = connection.isDefault || connection.handlesFields.length > 0;

  return (
    <Card>
      <CardHeader>
        <CardTitle className="leading-none">{connection.name}</CardTitle>
        <CardDescription className="break-all">{connection.account ?? "No account connected"}</CardDescription>
        <CardAction>
          <StatusBadge tone={status.tone}>{status.label}</StatusBadge>
        </CardAction>
      </CardHeader>
      <CardContent className="flex flex-1 flex-col gap-3 text-sm">
        {isMailbox && (
          <>
            <div className="flex flex-wrap gap-2">
              {connection.isDefault && <StatusBadge tone="info">Default mailbox</StatusBadge>}
              <StatusBadge tone={sendsReminders ? "info" : "neutral"}>
                {sendsReminders ? "Sends reminders" : "Does not send reminders"}
              </StatusBadge>
            </div>
            <div>
              <div className="text-muted-foreground">Matters followed up from here</div>
              <div className="break-words">{mattersHandled(connection)}</div>
            </div>
            <div>
              <div className="text-muted-foreground">Automatic sending</div>
              <div>
                Reminders {connection.sendReminders ? "on" : "off"} · answers {connection.sendAnswers ? "on" : "off"}
              </div>
            </div>
          </>
        )}
        {connection.note && (
          <p className={connection.status === "needs_reconnecting" ? "text-destructive" : "text-muted-foreground"}>
            {connection.note}
          </p>
        )}
        {isLinked && (
          <>
            <div>
              <div className="text-muted-foreground">Last successful check</div>
              <div className="tabular-nums">
                {connection.lastCheckedAt ? formatDateTime(connection.lastCheckedAt) : "Never"}
              </div>
              <div className="text-muted-foreground text-xs">{connection.checkedEvery}</div>
            </div>
            <div>
              <div className="text-muted-foreground">Access granted</div>
              <ul className="list-inside list-disc">
                {connection.permissions.map((permission) => (
                  <li key={permission}>{permission}</li>
                ))}
              </ul>
            </div>
          </>
        )}
      </CardContent>
      <CardFooter className="flex-wrap gap-2">
        {connection.status === "not_connected" && <ConnectButton connection={connection}>Connect</ConnectButton>}
        {connection.status === "needs_reconnecting" && <ConnectButton connection={connection}>Reconnect</ConnectButton>}
        {isLinked && (
          <DisconnectButton
            connection={connection}
            disabled={pending}
            onDisconnect={() => run(() => disconnect(connection.id), `Disconnected ${connection.name}`)}
            onDisconnectAndDelete={() =>
              run(() => disconnectAndRemove(connection.id), `Disconnected and deleted ${connection.name}`)
            }
          />
        )}
        {isMailbox && connection.status === "connected" && !connection.isDefault && (
          <ConfirmButton
            variant="outline"
            disabled={pending}
            title={`Make ${connection.name} the default mailbox?`}
            description="From now on the system follows up every matter that no other mailbox handles from this mailbox: it looks for the conversation here and writes the reminder here, as a draft or as sent email, whichever is chosen under Sending for this mailbox. It does not find conversations that are only in another mailbox."
            confirmLabel="Make default"
            onConfirm={() => run(() => makeDefault(connection.id), `${connection.name} is now the default mailbox`)}
          >
            Make default
          </ConfirmButton>
        )}
        {isMailbox && <MattersDialog mailbox={connection} />}
        {isMailbox && <SendingDialog mailbox={connection} />}
        {isMailbox && <MailboxDialog mailbox={connection} />}
        {connection.canRemove && (
          <ConfirmButton
            variant="destructive"
            disabled={pending}
            title={`Delete ${connection.name}?`}
            description="Deleting the mailbox deletes its data: Lexora forgets its review items, the emails it noted, its conversations, its follow-ups with their reminder history, its lines in the daily reports and the record of what was drafted or sent in it. Nothing is changed in Gmail. This cannot be undone."
            confirmLabel="Delete mailbox and its data"
            onConfirm={() => run(() => removeMailbox(connection.id), `Deleted ${connection.name}`)}
          >
            Delete
          </ConfirmButton>
        )}
      </CardFooter>
    </Card>
  );
}

function CreateLabelButton({ mailbox, label }: { mailbox: string; label: GmailLabel }) {
  const { pending, run } = useAction();

  return (
    <Button
      size="sm"
      variant="outline"
      disabled={pending}
      onClick={() => run(() => createGmailLabel(mailbox, label), `Created the ${label} label`)}
    >
      Create label
    </Button>
  );
}

export function Connections({ data }: { data: ConnectionsData }) {
  const gmail = data.connections.filter((connection) => connection.provider === "Gmail");
  const clio = data.connections.filter((connection) => connection.provider === "Clio");

  return (
    <div className="flex flex-col gap-6">
      <section className="flex flex-col gap-3">
        <div className="flex flex-wrap items-start justify-between gap-3">
          <div className="space-y-1">
            <h2 className="text-lg font-medium">Gmail</h2>
            <p className="text-muted-foreground text-sm">
              Google's permission to manage drafts also allows sending. The system sends only what an administrator of
              this firm has switched on for a mailbox, under Sending on its card. Everything else waits as a draft that
              staff send from Gmail.
            </p>
          </div>
          <MailboxDialog />
        </div>
        <div className="grid grid-cols-1 gap-4 md:grid-cols-2 xl:grid-cols-3">
          {gmail.map((connection) => (
            <ConnectionCard key={connection.id} connection={connection} />
          ))}
        </div>
      </section>

      <section className="flex flex-col gap-3">
        <h2 className="text-lg font-medium">Gmail labels</h2>
        <Card>
          <CardHeader>
            <CardTitle className="leading-none">Labels for drafts and sent email</CardTitle>
            <CardDescription>
              Every email the system writes to someone outside the firm gets exactly one of these labels. If a label is
              missing, nothing is drafted or sent. A reminder then shows as an error in the daily report and is written
              once the label exists. An answer to an email goes to Review and to Failed jobs, where an administrator can
              replay it.
            </CardDescription>
          </CardHeader>
          <CardContent>
            <ul className="flex flex-col gap-3">
              {data.labels.map((item) => (
                <li
                  key={`${item.mailbox} ${item.label}`}
                  className="flex flex-wrap items-center justify-between gap-3 text-sm"
                >
                  <div className="flex flex-wrap items-center gap-2">
                    <GmailLabelBadge label={item.label} />
                    <span className="text-muted-foreground break-all">in {item.mailbox}</span>
                  </div>
                  <div className="flex items-center gap-2">
                    <StatusBadge tone={item.found ? "success" : "danger"}>
                      {item.found ? "Found" : "Missing"}
                    </StatusBadge>
                    {!item.found && <CreateLabelButton mailbox={item.mailbox} label={item.label} />}
                  </div>
                </li>
              ))}
            </ul>
          </CardContent>
        </Card>
      </section>

      <section className="flex flex-col gap-3">
        <h2 className="text-lg font-medium">Clio</h2>
        <div className="grid grid-cols-1 gap-4 md:grid-cols-2 xl:grid-cols-3">
          {clio.map((connection) => (
            <ConnectionCard key={connection.id} connection={connection} />
          ))}
        </div>
      </section>
    </div>
  );
}
