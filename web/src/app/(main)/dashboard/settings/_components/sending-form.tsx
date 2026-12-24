"use client";

import { useState } from "react";

import { useForm } from "react-hook-form";

import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Switch } from "@/components/ui/switch";

import { saveSending } from "./actions";
import { FormField } from "./form-field";
import type { SendingValues } from "./schema";
import { useSave } from "./use-save";

const SWITCHES = [
  {
    name: "reminders",
    label: "Send reminders",
    description:
      "A follow-up reminder is sent right after it is written, to the recipients of the firm's last message in the conversation. Off, it waits in Gmail as a draft for staff to send.",
    question: [
      "Reminders will leave the firm's mailbox without a person reading them first.",
      "Only reminders written from now on are sent. A draft that is already waiting in Gmail stays a draft.",
      "A reminder is left as a draft when the conversation names neither the matter nor the client, or when the AI was not sure about it.",
    ],
  },
  {
    name: "answers",
    label: "Send answers",
    description:
      "An answer to an incoming email is sent when it passed every check. One with any doubt stays a draft with an item in the review queue, and approving that item sends it unless the conversation has moved on. Off, every answer waits in Gmail as a draft for staff to send.",
    question: [
      "Answers that pass every check will leave the firm's mailbox without a person reading them first.",
      "An answer is held for a person whenever there is a doubt. It is also held when the email looks automatic, is more than two days old, has attachments, was not addressed to the firm, or mentions payments or bank details, and when the answer holds an amount or a long number.",
      "It is held too when the matter was found by the sender's address alone or is a bank closing, and after three answers to one address in a day.",
      "Approving a held answer in the review queue sends it, unless the conversation has moved on since the person opened it.",
    ],
  },
] as const;

type Name = (typeof SWITCHES)[number]["name"];

const HOLIDAYS =
  "The firm's business hours do not know public holidays. An email can go out on a holiday that is a working day in Settings.";

/** The two switches of automatic sending (PRD FR-09). Each is saved at once, and asks first when it is switched on. */
export function SendingForm({ saved }: { saved: SendingValues }) {
  const form = useForm<SendingValues>({ values: saved });
  const { pending, save } = useSave(form);
  const [asking, setAsking] = useState<Name | null>(null);

  const change = (name: Name, label: string, on: boolean) =>
    save(() => saveSending(name, on), `${label}: switched ${on ? "on" : "off"}`);

  return (
    <Card>
      <CardHeader>
        <CardTitle className="leading-none">Automatic sending</CardTitle>
        <CardDescription>
          What the system may send from the firm's mailbox without a person. It sends only inside business hours, never
          answers automatic mail such as out-of-office messages or mailing lists by itself, and sends at most one answer
          a day by itself in one conversation. Every email it sends is recorded in the audit log.
        </CardDescription>
      </CardHeader>
      <CardContent className="flex flex-col gap-5">
        {SWITCHES.map(({ name, label, description, question }) => (
          <div key={name}>
            <FormField
              control={form.control}
              name={name}
              label={label}
              description={description}
              render={(field, props) => (
                <Switch
                  {...props}
                  ref={field.ref}
                  checked={field.value}
                  // Not `disabled`, which would take the keyboard's focus away while the change is saved.
                  aria-disabled={pending}
                  onCheckedChange={(on) => {
                    if (pending) return;
                    if (on) setAsking(name);
                    else change(name, label, false);
                  }}
                />
              )}
            />
            <AlertDialog open={asking === name} onOpenChange={(open) => setAsking(open ? name : null)}>
              {/* The question has no button of its own to go back to, so it is told to go back to the switch. */}
              <AlertDialogContent
                className="data-[size=default]:sm:max-w-lg"
                onCloseAutoFocus={() => form.setFocus(name)}
              >
                <AlertDialogHeader>
                  <AlertDialogTitle>{label} automatically?</AlertDialogTitle>
                  <AlertDialogDescription asChild>
                    <div className="space-y-2">
                      {[...question, HOLIDAYS, "The change is recorded in the audit log."].map((text) => (
                        <p key={text}>{text}</p>
                      ))}
                    </div>
                  </AlertDialogDescription>
                </AlertDialogHeader>
                <AlertDialogFooter>
                  <AlertDialogCancel>Cancel</AlertDialogCancel>
                  <AlertDialogAction onClick={() => change(name, label, true)}>Switch on</AlertDialogAction>
                </AlertDialogFooter>
              </AlertDialogContent>
            </AlertDialog>
          </div>
        ))}
      </CardContent>
    </Card>
  );
}
