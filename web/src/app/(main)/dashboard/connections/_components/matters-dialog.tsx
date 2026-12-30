"use client";

import { useState } from "react";

import { zodResolver } from "@hookform/resolvers/zod";
import { useForm } from "react-hook-form";

import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
  DialogTrigger,
} from "@/components/ui/dialog";
import { Textarea } from "@/components/ui/textarea";

import { FormField } from "../../settings/_components/form-field";
import { useSave } from "../../settings/_components/use-save";
import { saveMatters } from "./actions";
import { type MattersValues, matterFields, mattersSchema } from "./schema";

/** Sets which matters a mailbox handles: those with Yes in one of the Clio matter fields named here. */
export function MattersDialog({ mailbox }: { mailbox: { id: string; name: string; handlesFields: string[] } }) {
  const [open, setOpen] = useState(false);
  const saved = mailbox.handlesFields.join("\n");
  const form = useForm<MattersValues>({ resolver: zodResolver(mattersSchema), defaultValues: { fields: saved } });
  const { pending, save } = useSave(form);

  const onOpenChange = (next: boolean) => {
    setOpen(next);
    if (next) form.reset({ fields: saved });
  };

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogTrigger asChild>
        <Button variant="outline" aria-label={`Matters handled by ${mailbox.name}`}>
          Matters
        </Button>
      </DialogTrigger>
      <DialogContent>
        <form
          noValidate
          className="flex flex-col gap-4"
          onSubmit={form.handleSubmit((values) =>
            save(
              () => saveMatters(mailbox.id, matterFields(values.fields)),
              `Saved the matters of ${mailbox.name}`,
              () => setOpen(false),
            ),
          )}
        >
          <DialogHeader>
            <DialogTitle>Matters handled by {mailbox.name}</DialogTitle>
            <DialogDescription>
              A matter with Yes in one of these Clio matter fields is followed up from this mailbox: the system looks
              for its conversation here and writes its reminders here. A bank closing gets reminders once a mailbox
              handles the firm's bank-closing field. Every other matter stays with the default mailbox.
            </DialogDescription>
          </DialogHeader>
          <FormField
            control={form.control}
            name="fields"
            label="Clio matter fields"
            description="One field on each line, exactly as Clio shows it. Capital letters do not matter. Leave it empty to handle none."
            render={(field, props) => (
              <Textarea {...field} {...props} rows={4} autoComplete="off" placeholder="BANK CLOSING" />
            )}
          />
          <DialogFooter>
            <Button type="submit" disabled={pending}>
              Save matters
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}
