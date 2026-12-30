"use client";

import { useId, useState } from "react";

import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
  DialogTrigger,
} from "@/components/ui/dialog";
import { Field, FieldLabel, FieldLegend, FieldSet } from "@/components/ui/field";
import { Label } from "@/components/ui/label";
import { RadioGroup, RadioGroupItem } from "@/components/ui/radio-group";

import { useAction } from "../../_components/use-action";
import { setMailboxes } from "./actions";

export interface MailboxChoice {
  id: string;
  name: string;
}

interface Person {
  id: string;
  name: string;
  allMailboxes: boolean;
  mailboxes: string[];
}

/**
 * Chooses which mailboxes a staff member sees the work of. The API holds the rest back from them, so this is
 * more than a view: they can neither open nor decide a review item of another mailbox.
 */
export function MailboxesDialog({ user, mailboxes }: { user: Person; mailboxes: MailboxChoice[] }) {
  const id = useId();
  const [open, setOpen] = useState(false);
  const [all, setAll] = useState(user.allMailboxes);
  const [chosen, setChosen] = useState(user.mailboxes);
  const { pending, run } = useAction();

  const onOpenChange = (next: boolean) => {
    setOpen(next);
    if (next) {
      setAll(user.allMailboxes);
      setChosen(user.mailboxes);
    }
  };

  const save = () =>
    run(
      () => setMailboxes(user.id, all, chosen),
      all ? `${user.name} sees every mailbox` : `${user.name} sees only the chosen mailboxes`,
      { onResult: (result) => result.ok && setOpen(false) },
    );

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogTrigger asChild>
        <Button variant="outline" size="sm" aria-label={`Mailboxes of ${user.name}`}>
          Change
        </Button>
      </DialogTrigger>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>Mailboxes of {user.name}</DialogTitle>
          <DialogDescription>
            {user.name} sees the daily report and the review queue of these mailboxes. The work of another mailbox is
            not shown to them, and they cannot open or decide its review items. Administrators always see every mailbox.
          </DialogDescription>
        </DialogHeader>
        <RadioGroup
          value={all ? "all" : "some"}
          onValueChange={(value) => setAll(value === "all")}
          aria-label={`Mailboxes of ${user.name}`}
        >
          <div className="flex items-start gap-3">
            <RadioGroupItem value="all" id={`${id}-all`} className="mt-0.5" />
            <Label htmlFor={`${id}-all`} className="flex-col items-start gap-1 leading-snug font-normal">
              <span className="font-medium">Every mailbox</span>
              <span className="text-muted-foreground">Also the ones the firm adds later.</span>
            </Label>
          </div>
          <div className="flex items-start gap-3">
            <RadioGroupItem value="some" id={`${id}-some`} className="mt-0.5" />
            <Label htmlFor={`${id}-some`} className="flex-col items-start gap-1 leading-snug font-normal">
              <span className="font-medium">Only these mailboxes</span>
              <span className="text-muted-foreground">
                A mailbox the firm adds later is not theirs until it is chosen here.
              </span>
            </Label>
          </div>
        </RadioGroup>
        {!all && (
          <FieldSet className="gap-2 pl-7">
            <FieldLegend variant="label">Mailboxes</FieldLegend>
            {mailboxes.map((mailbox) => (
              <Field key={mailbox.id} orientation="horizontal" className="w-auto">
                <Checkbox
                  id={`${id}-${mailbox.id}`}
                  checked={chosen.includes(mailbox.id)}
                  onCheckedChange={(checked) =>
                    setChosen(checked ? [...chosen, mailbox.id] : chosen.filter((one) => one !== mailbox.id))
                  }
                />
                <FieldLabel htmlFor={`${id}-${mailbox.id}`} className="font-normal">
                  {mailbox.name}
                </FieldLabel>
              </Field>
            ))}
            {chosen.length === 0 && (
              <p className="text-muted-foreground text-sm">With none chosen, {user.name} sees no mailbox's work.</p>
            )}
          </FieldSet>
        )}
        <DialogFooter>
          <Button type="button" disabled={pending} onClick={save}>
            Save mailboxes
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
