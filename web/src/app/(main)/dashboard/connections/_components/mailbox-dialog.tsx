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
import { Input } from "@/components/ui/input";

import { FormField } from "../../settings/_components/form-field";
import { useSave } from "../../settings/_components/use-save";
import { addMailbox, renameMailbox } from "./actions";
import { type MailboxValues, mailboxSchema } from "./schema";

/** Adds a mailbox, or renames the one it is given. */
export function MailboxDialog({ mailbox }: { mailbox?: { id: string; name: string } }) {
  const [open, setOpen] = useState(false);
  const form = useForm<MailboxValues>({
    resolver: zodResolver(mailboxSchema),
    defaultValues: { name: mailbox?.name ?? "" },
  });
  const { pending, save } = useSave(form);
  const title = mailbox ? "Rename mailbox" : "Add mailbox";

  const onOpenChange = (next: boolean) => {
    setOpen(next);
    if (next) form.reset({ name: mailbox?.name ?? "" });
  };

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogTrigger asChild>
        <Button variant="outline" aria-label={mailbox && `Rename ${mailbox.name}`}>
          {mailbox ? "Rename" : title}
        </Button>
      </DialogTrigger>
      <DialogContent>
        <form
          noValidate
          className="flex flex-col gap-4"
          onSubmit={form.handleSubmit((values) =>
            save(
              () => (mailbox ? renameMailbox(mailbox.id, values) : addMailbox(values)),
              mailbox ? `Renamed ${mailbox.name} to ${values.name}` : `Added ${values.name}`,
              () => setOpen(false),
            ),
          )}
        >
          <DialogHeader>
            <DialogTitle>{title}</DialogTitle>
            <DialogDescription>
              {mailbox
                ? "Changes the name shown here. The Gmail account stays the same."
                : "The mailbox starts not connected. Connect it from its card afterwards."}
            </DialogDescription>
          </DialogHeader>
          <FormField
            control={form.control}
            name="name"
            label="Name"
            description="For example, Closings mailbox."
            render={(field, props) => <Input {...field} {...props} autoComplete="off" />}
          />
          <DialogFooter>
            <Button type="submit" disabled={pending}>
              {title}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}
