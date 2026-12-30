"use client";

import { useState } from "react";

import { zodResolver } from "@hookform/resolvers/zod";
import { UserPlus } from "lucide-react";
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
import { NativeSelect, NativeSelectOption } from "@/components/ui/native-select";

import { FormField } from "../../settings/_components/form-field";
import { useSave } from "../../settings/_components/use-save";
import { addUser } from "./actions";
import { ROLE_LABELS } from "./roles";
import { type NewUserValues, newUserSchema } from "./schema";

const EMPTY: NewUserValues = { name: "", email: "", role: "staff" };

export function AddUser() {
  const [open, setOpen] = useState(false);
  const form = useForm<NewUserValues>({ resolver: zodResolver(newUserSchema), defaultValues: EMPTY });
  const { pending, save } = useSave(form);

  const onOpenChange = (next: boolean) => {
    setOpen(next);
    if (!next) form.reset(EMPTY);
  };

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogTrigger asChild>
        <Button>
          <UserPlus data-icon="inline-start" />
          Add user
        </Button>
      </DialogTrigger>
      <DialogContent>
        <form
          noValidate
          className="flex flex-col gap-4"
          onSubmit={form.handleSubmit((values) =>
            save(
              () => addUser(values),
              `Added ${values.name}`,
              () => onOpenChange(false),
            ),
          )}
        >
          <DialogHeader>
            <DialogTitle>Add user</DialogTitle>
            <DialogDescription>
              The person signs in with the Google account of this address, or with a password that you set for them in
              the list afterwards. No email is sent to them.
            </DialogDescription>
          </DialogHeader>
          <FormField
            control={form.control}
            name="name"
            label="Name"
            render={(field, props) => <Input {...field} {...props} autoComplete="off" />}
          />
          <FormField
            control={form.control}
            name="email"
            label="Email address"
            render={(field, props) => <Input {...field} {...props} type="email" autoComplete="off" />}
          />
          <FormField
            control={form.control}
            name="role"
            label="Role"
            render={(field, props) => (
              <NativeSelect {...field} {...props} className="w-full">
                {Object.entries(ROLE_LABELS).map(([value, label]) => (
                  <NativeSelectOption key={value} value={value}>
                    {label}
                  </NativeSelectOption>
                ))}
              </NativeSelect>
            )}
          />
          <DialogFooter>
            <Button type="submit" disabled={pending}>
              Add user
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}
