"use client";

import { useState } from "react";

import { zodResolver } from "@hookform/resolvers/zod";
import { BellRing } from "lucide-react";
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
import { Field, FieldDescription, FieldLabel } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { formatDate } from "@/lib/utils";

import { ConfirmButton } from "../../_components/confirm-button";
import { useAction } from "../../_components/use-action";
import { OrNone } from "../../matters/_components/clio-list";
import { FormField } from "../../settings/_components/form-field";
import { useSave } from "../../settings/_components/use-save";
import { removeReminder, setReminder } from "./actions";
import type { Task } from "./data";
import { inDays, MOST_DAYS, type ReminderValues, reminderSchema } from "./reminder";

/** The day of the reminder: from the calendar, or as a number of days, which only fills in the date. */
function ReminderDialog({ task, today }: { task: Task; today: string }) {
  const start: ReminderValues = { on: task.reminder?.on ?? "" };
  const [open, setOpen] = useState(false);
  const [days, setDays] = useState("");
  const form = useForm<ReminderValues>({ resolver: zodResolver(reminderSchema), defaultValues: start });
  const { pending, save } = useSave(form);

  const onOpenChange = (next: boolean) => {
    setOpen(next);
    setDays("");
    form.reset(start);
  };

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogTrigger asChild>
        <Button
          variant="outline"
          size="sm"
          aria-label={`${task.reminder ? "Change reminder" : "Set reminder"} for ${task.name}`}
        >
          <BellRing data-icon="inline-start" />
          {task.reminder ? "Change" : "Set reminder"}
        </Button>
      </DialogTrigger>
      <DialogContent>
        <form
          noValidate
          className="flex flex-col gap-4"
          onSubmit={form.handleSubmit((values) =>
            save(
              () => setReminder(task.id, values),
              `Reminder set for ${formatDate(values.on)}`,
              () => onOpenChange(false),
            ),
          )}
        >
          <DialogHeader>
            <DialogTitle>{task.reminder ? "Change the reminder" : "Set a reminder"}</DialogTitle>
            <DialogDescription>
              {task.name}. Until this day Lexora writes no everyday reminder and proposes no call for this task. On the
              day, or on the next working day, it writes the reminder, unless the person has replied or staff wrote that
              day. A reminder draft that is already in Gmail stays there.
            </DialogDescription>
          </DialogHeader>
          <FormField
            control={form.control}
            name="on"
            label="Remind on"
            render={(field, props) => (
              <Input
                {...field}
                {...props}
                type="date"
                min={today}
                max={inDays(today, String(MOST_DAYS))}
                onChange={(event) => {
                  setDays("");
                  field.onChange(event);
                }}
              />
            )}
          />
          <Field className="gap-1.5">
            <FieldLabel htmlFor="reminder-days">Or in how many days</FieldLabel>
            <Input
              id="reminder-days"
              type="number"
              inputMode="numeric"
              min={0}
              max={MOST_DAYS}
              value={days}
              onChange={(event) => {
                setDays(event.target.value);
                form.setValue("on", inDays(today, event.target.value), { shouldDirty: true });
                form.clearErrors("on");
              }}
            />
            <FieldDescription>
              Counted from today, {formatDate(today)}. It is one reminder, not a repeat.
            </FieldDescription>
          </Field>
          <DialogFooter>
            <Button type="submit" disabled={pending}>
              Save reminder
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}

function RemoveButton({ task }: { task: Task }) {
  const { pending, run } = useAction();

  return (
    <ConfirmButton
      variant="outline"
      size="sm"
      disabled={pending}
      title="Remove this reminder?"
      description={`${task.name}. The everyday reminders of this task go on from the next check. Nothing changes in Clio.`}
      confirmLabel="Remove"
      onConfirm={() => run(() => removeReminder(task.id), "Reminder removed")}
    >
      Remove
    </ConfirmButton>
  );
}

/** A task's custom reminder, with what the person can do about it. The API says for which tasks one can be set. */
export function TaskReminder({ task, today }: { task: Task; today: string }) {
  if (!task.reminder && !task.canSetReminder) return <OrNone value="" />;

  return (
    <div className="flex flex-col items-start gap-1.5">
      {task.reminder ? (
        <div className="flex flex-col gap-0.5">
          <span className="font-medium">{formatDate(task.reminder.on)}</span>
          <span className="text-muted-foreground">Set by {task.reminder.setBy}</span>
        </div>
      ) : null}
      <div className="flex flex-wrap gap-2">
        {task.canSetReminder ? <ReminderDialog task={task} today={today} /> : null}
        {task.reminder ? <RemoveButton task={task} /> : null}
      </div>
    </div>
  );
}
