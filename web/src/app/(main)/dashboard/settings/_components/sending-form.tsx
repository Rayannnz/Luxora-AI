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
    question:
      "Reminders will leave the firm's mailbox without a person reading them first. A reminder draft that still waits unchanged in Gmail can be sent too, the next time its follow-up is checked.",
  },
  {
    name: "answers",
    label: "Send answers",
    description:
      "An answer to an incoming email is sent when it passed every check. One with any doubt stays a draft with an item in the review queue, and approving that item sends it. Off, every answer waits in Gmail as a draft for staff to send.",
    question:
      "Answers that pass every check will leave the firm's mailbox without a person reading them first. Approving a draft in the review queue will send it too.",
  },
] as const;

type Name = (typeof SWITCHES)[number]["name"];

/** The two switches of automatic sending (PRD FR-09). Each is saved at once, and asks first when it is switched on. */
export function SendingForm({ saved }: { saved: SendingValues }) {
  const form = useForm<SendingValues>({ values: saved });
  const { pending, save } = useSave(form);
  const [asking, setAsking] = useState<Name | null>(null);

  const change = (name: Name, label: string, on: boolean) =>
    save(() => saveSending({ ...saved, [name]: on }), `${label}: switched ${on ? "on" : "off"}`);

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
              <AlertDialogContent onCloseAutoFocus={() => form.setFocus(name)}>
                <AlertDialogHeader>
                  <AlertDialogTitle>{label} automatically?</AlertDialogTitle>
                  <AlertDialogDescription>{question} The change is recorded in the audit log.</AlertDialogDescription>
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
