"use client";

import { useId, useRef, useState } from "react";

import { zodResolver } from "@hookform/resolvers/zod";
import { Paperclip, X } from "lucide-react";
import { Controller, useForm } from "react-hook-form";

import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Checkbox } from "@/components/ui/checkbox";
import {
  Dialog,
  DialogClose,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Field, FieldError, FieldLabel, FieldLegend, FieldSet } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { NativeSelect, NativeSelectOption } from "@/components/ui/native-select";
import { Spinner } from "@/components/ui/spinner";
import { Textarea } from "@/components/ui/textarea";

import { StatusBadge } from "../../_components/status-badges";
import { useAction } from "../../_components/use-action";
import { AutoRefresh } from "../../daily-report/_components/auto-refresh";
import { FormField } from "../../settings/_components/form-field";
import { useSave } from "../../settings/_components/use-save";
import { askForContext, startNewThread } from "./actions";
import type { MatterContext, NewThread } from "./data";
import {
  addFiles,
  fileKey,
  fileSize,
  type NewThreadDialogValues,
  neverTogether,
  newThreadDialogSchema,
  type Person,
  peopleOf,
} from "./new-thread-form";

/** A job writes the context and creates the draft. The page asks again this often while it waits for one. */
const WAITING_MS = 4_000;

const OPENING =
  "Dear all,\n\nTo keep everything about this matter in one place, please use this conversation from now on.";

interface Conversation {
  id: string;
  subject: string;
  mailboxId: string;
  mailbox: string;
  /** Its emails could not be read: there is nothing to write a context from. */
  unreadable: boolean;
  /** The people outside the firm in it. */
  people: Person[];
}

interface Props {
  matterId: string;
  /** The matter as the page names it: the proposed subject of the new conversation. */
  matter: string;
  conversations: Conversation[];
  context: MatterContext;
  newThread: NewThread;
}

const label = (conversation: Conversation) => `${conversation.subject || "No subject"} (${conversation.mailbox})`;

/** What the firm's AI wrote. Its words are shown as plain text, and they are part of no email. */
function Context({ context }: { context: MatterContext }) {
  if (context.state === "none") return null;
  if (context.state === "writing") {
    return (
      <output className="text-muted-foreground flex items-center gap-2 text-sm">
        <Spinner aria-hidden="true" />
        The AI is reading the conversations. This can take a few minutes.
        <AutoRefresh ms={WAITING_MS} />
      </output>
    );
  }
  if (context.state === "failed") return <p className="text-sm">{context.note}</p>;
  return (
    <section aria-label="Context" className="bg-muted/40 flex flex-col gap-3 rounded-lg border p-4 text-sm">
      <div className="flex flex-wrap items-center gap-2">
        <StatusBadge tone="info">Written by AI</StatusBadge>
        <span className="text-muted-foreground">
          {context.model ? `${context.model}. ` : ""}Check it against the emails below. It stays in Lexora and is part
          of no email.
        </span>
      </div>
      <p className="whitespace-pre-wrap">{context.text}</p>
      {context.openPoints.length > 0 ? (
        <div>
          <div className="font-medium">Still open</div>
          <ul className="list-disc pl-5">
            {/* The model may write the same point twice. */}
            {[...new Set(context.openPoints)].map((point) => (
              <li key={point}>{point}</li>
            ))}
          </ul>
        </div>
      ) : null}
      {context.note ? <p className="text-muted-foreground">{context.note}</p> : null}
    </section>
  );
}

/** Where the one new conversation stands. */
function Request({ newThread }: { newThread: NewThread }) {
  const people = [...newThread.to, ...newThread.cc].join(", ");
  // The API names neither the mailbox nor the people to someone who may not see every conversation it replaces.
  if (newThread.state !== "none" && newThread.mailbox === "") {
    return (
      <p className="text-sm">
        One new conversation was asked for in place of conversations that include some in a mailbox you cannot see.
      </p>
    );
  }
  if (newThread.state === "drafting") {
    return (
      <output className="text-muted-foreground flex items-center gap-2 text-sm">
        <Spinner aria-hidden="true" />
        The draft is being created in {newThread.mailbox}. Outside business hours it is created when the firm opens.
        <AutoRefresh ms={WAITING_MS} />
      </output>
    );
  }
  if (newThread.state === "drafted") {
    return (
      <p className="text-sm">
        <span className="font-medium">A draft waits in {newThread.mailbox}:</span> “{newThread.subject}”, to {people}.
        Nothing was sent. Read it in Gmail and send it from there. Deleting the draft in Gmail ends this request.
        <AutoRefresh />
      </p>
    );
  }
  if (newThread.state === "sent") {
    return (
      <p className="text-sm">
        The new conversation “{newThread.subject}” was sent from Gmail by a person. It is one of this matter's
        conversations now.
      </p>
    );
  }
  return newThread.problem ? <p className="text-sm">{newThread.problem}</p> : null;
}

/** The files to attach: chosen from the person's computer, each with its name and size, and each removable. */
function Files({ files, onChange }: { files: File[]; onChange: (files: File[]) => void }) {
  const picker = useRef<HTMLInputElement>(null);
  return (
    <>
      <input
        ref={picker}
        type="file"
        multiple
        hidden
        onChange={(event) => {
          onChange(addFiles(files, [...(event.target.files ?? [])]));
          // Otherwise a file that was removed could not be chosen again.
          event.target.value = "";
        }}
      />
      {files.length > 0 ? (
        <ul aria-label="Files to attach" className="flex flex-col gap-1">
          {files.map((file) => (
            <li key={fileKey(file)} className="flex items-center gap-2 text-sm">
              <span className="min-w-0 break-all">{file.name}</span>
              <span className="text-muted-foreground shrink-0">{fileSize(file.size)}</span>
              <Button
                type="button"
                variant="ghost"
                size="icon-xs"
                className="ml-auto"
                aria-label={`Remove ${file.name}`}
                onClick={() => onChange(files.filter((other) => other !== file))}
              >
                <X aria-hidden="true" />
              </Button>
            </li>
          ))}
        </ul>
      ) : null}
      <Button type="button" variant="outline" className="self-start" onClick={() => picker.current?.click()}>
        <Paperclip data-icon="inline-start" aria-hidden="true" />
        Attach files
      </Button>
    </>
  );
}

interface FormProps {
  matterId: string;
  matter: string;
  /** The conversations that were ticked. */
  chosen: Conversation[];
  onDone: () => void;
}

/** The confirmation: everything the new email will be, before anything is written to Gmail. */
function NewThreadForm({ matterId, matter, chosen, onDone }: FormProps) {
  const id = useId();
  const people = peopleOf(chosen);
  // A person may write only from a mailbox in which one of the conversations lies.
  const mailboxes = [...new Map(chosen.map((one) => [one.mailboxId, one.mailbox])).entries()];
  const form = useForm<NewThreadDialogValues>({
    resolver: zodResolver(newThreadDialogSchema),
    defaultValues: {
      to: people.map((person) => person.email),
      mailboxId: mailboxes[0]?.[0] ?? "",
      subject: matter.replace(" · ", " "),
      text: OPENING,
      files: [],
    },
  });
  const { pending, save } = useSave(form);

  return (
    <form
      noValidate
      className="flex flex-col gap-4"
      onSubmit={form.handleSubmit(({ files, ...values }) => {
        const attached = new FormData();
        for (const file of files) attached.append("files", file);
        save(
          () =>
            startNewThread(
              matterId,
              chosen.map((one) => one.id),
              values,
              attached,
            ),
          "The draft is being created in Gmail",
          onDone,
        );
      })}
    >
      <DialogHeader>
        <DialogTitle>One new conversation</DialogTitle>
        <DialogDescription>
          One new email to the people you choose, in place of the conversations you ticked. Those stay in Gmail as they
          are.
        </DialogDescription>
      </DialogHeader>

      <div className="text-sm">
        <div className="font-medium">In place of</div>
        <ul className="text-muted-foreground list-disc pl-5">
          {chosen.map((one) => (
            <li key={one.id}>{label(one)}</li>
          ))}
        </ul>
      </div>

      <Controller
        control={form.control}
        name="to"
        render={({ field, fieldState }) => (
          <FieldSet className="gap-2" data-invalid={fieldState.invalid}>
            <FieldLegend variant="label">Write to</FieldLegend>
            {people.map((person) => (
              <Field key={person.email} orientation="horizontal" className="w-auto">
                <Checkbox
                  id={`${id}-${person.email}`}
                  checked={field.value.includes(person.email)}
                  onCheckedChange={(checked) =>
                    field.onChange(
                      checked ? [...field.value, person.email] : field.value.filter((one) => one !== person.email),
                    )
                  }
                />
                <FieldLabel htmlFor={`${id}-${person.email}`} className="flex-wrap font-normal">
                  <span className="break-all">{person.name ? `${person.name} (${person.email})` : person.email}</span>
                  <span className="text-muted-foreground">{person.role || "Not a contact of this matter"}</span>
                </FieldLabel>
              </Field>
            ))}
            {people.length === 0 ? (
              <p className="text-muted-foreground text-sm">Nobody outside the firm is in these conversations.</p>
            ) : null}
            {fieldState.invalid && <FieldError errors={[fieldState.error]} />}
            {neverTogether(chosen, field.value) ? (
              <p role="alert" className="text-sm text-amber-700 dark:text-amber-300">
                These people were never in one conversation together. One email shows each of them who the others are,
                and their addresses.
              </p>
            ) : null}
          </FieldSet>
        )}
      />

      {mailboxes.length > 1 ? (
        <FormField
          control={form.control}
          name="mailboxId"
          label="Write from"
          render={(field, props) => (
            <NativeSelect {...field} {...props}>
              {mailboxes.map(([mailboxId, name]) => (
                <NativeSelectOption key={mailboxId} value={mailboxId}>
                  {name}
                </NativeSelectOption>
              ))}
            </NativeSelect>
          )}
        />
      ) : (
        <p className="text-sm">
          <span className="font-medium">Write from</span> {mailboxes[0]?.[1]}
        </p>
      )}

      <FormField
        control={form.control}
        name="subject"
        label="Subject"
        render={(field, props) => <Input {...field} {...props} autoComplete="off" />}
      />
      <FormField
        control={form.control}
        name="text"
        label="Text"
        description="The firm's closing line and footer are added below your text."
        render={(field, props) => <Textarea {...field} {...props} rows={6} />}
      />

      <Controller
        control={form.control}
        name="files"
        render={({ field, fieldState }) => (
          <FieldSet className="gap-2" data-invalid={fieldState.invalid}>
            <FieldLegend variant="label">Files</FieldLegend>
            <Files
              files={field.value}
              onChange={(files) => {
                field.onChange(files);
                // Too many or too large: said now, not after the upload.
                void form.trigger("files");
              }}
            />
            <p className="text-muted-foreground text-sm">
              Up to 10 files, 20 MB in all. They are attached to the draft in Gmail, and Lexora keeps no copy once it
              exists.
            </p>
            {fieldState.invalid && <FieldError errors={[fieldState.error]} />}
          </FieldSet>
        )}
      />

      <p className="text-sm font-medium">This creates a draft in Gmail. Nothing is sent.</p>
      <DialogFooter>
        <DialogClose asChild>
          <Button type="button" variant="outline">
            Cancel
          </Button>
        </DialogClose>
        <Button type="submit" disabled={pending}>
          Create the draft
        </Button>
      </DialogFooter>
    </form>
  );
}

/**
 * The context of a matter's conversations, and one new conversation in their place (PRD FR-17). The context is
 * for the firm's own staff. The new conversation is a draft in Gmail that a person sends: nothing is sent here.
 */
export function MatterWork({ matterId, matter, conversations, context, newThread }: Props) {
  const id = useId();
  const { pending, run } = useAction();
  const [ticked, setTicked] = useState<string[]>(conversations.map((one) => one.id));
  const [open, setOpen] = useState(false);

  const chosen = conversations.filter((one) => ticked.includes(one.id));
  const readable = chosen.filter((one) => !one.unreadable);
  const waits = newThread.state === "drafting" || newThread.state === "drafted";

  return (
    <Card>
      <CardHeader>
        <CardTitle className="leading-none">Context and one new conversation</CardTitle>
        <CardDescription>
          Tick the conversations to work with. The firm's AI can write what they say, for your eyes only. One new
          conversation in their place is created as a draft in Gmail: nothing is sent from here.
        </CardDescription>
      </CardHeader>
      <CardContent className="flex flex-col gap-4">
        <FieldSet className="gap-2">
          <FieldLegend variant="label">Conversations</FieldLegend>
          {conversations.map((one) => (
            <Field key={one.id} orientation="horizontal" className="w-auto">
              <Checkbox
                id={`${id}-${one.id}`}
                checked={ticked.includes(one.id)}
                onCheckedChange={(checked) =>
                  setTicked(checked ? [...ticked, one.id] : ticked.filter((other) => other !== one.id))
                }
              />
              <FieldLabel htmlFor={`${id}-${one.id}`} className="font-normal">
                {label(one)}
              </FieldLabel>
            </Field>
          ))}
        </FieldSet>

        <div className="flex flex-wrap gap-2">
          <Button
            variant="outline"
            disabled={pending || readable.length === 0 || context.state === "writing"}
            onClick={() =>
              run(
                () =>
                  askForContext(
                    matterId,
                    readable.map((one) => one.id),
                  ),
                "The AI is reading the conversations",
              )
            }
          >
            {context.state === "ready" || context.state === "failed" ? "Write the context again" : "Write the context"}
          </Button>
          <Button disabled={chosen.length === 0 || waits} onClick={() => setOpen(true)}>
            Start one new conversation…
          </Button>
        </div>

        <Context context={context} />
        <Request newThread={newThread} />
      </CardContent>

      <Dialog open={open} onOpenChange={setOpen}>
        <DialogContent className="max-h-[90vh] overflow-y-auto sm:max-w-xl">
          {/* Mounted when it opens, so that it starts from the conversations that are ticked now. */}
          {open ? (
            <NewThreadForm matterId={matterId} matter={matter} chosen={chosen} onDone={() => setOpen(false)} />
          ) : null}
        </DialogContent>
      </Dialog>
    </Card>
  );
}
