"use client";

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
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";

import { FormField } from "../../settings/_components/form-field";
import { useSave } from "../../settings/_components/use-save";
import { type OwnPasswordValues, ownPasswordSchema } from "../shared-schemas";
import { changePassword } from "./password-actions";

const EMPTY: OwnPasswordValues = { current: "", password: "" };

/** A person replaces their own password. The user menu opens it; a menu would take a form inside it along. */
export function ChangePassword({ open, onOpenChange }: { open: boolean; onOpenChange: (open: boolean) => void }) {
  const form = useForm<OwnPasswordValues>({ resolver: zodResolver(ownPasswordSchema), defaultValues: EMPTY });
  const { pending, save } = useSave(form);

  const change = (next: boolean) => {
    onOpenChange(next);
    if (!next) form.reset(EMPTY);
  };

  return (
    <Dialog open={open} onOpenChange={change}>
      <DialogContent>
        <form
          noValidate
          className="flex flex-col gap-4"
          onSubmit={form.handleSubmit((values) =>
            save(
              () => changePassword(values),
              "Password changed",
              () => change(false),
            ),
          )}
        >
          <DialogHeader>
            <DialogTitle>Change password</DialogTitle>
            <DialogDescription>
              You stay signed in here. Every other browser where you are signed in is signed out.
            </DialogDescription>
          </DialogHeader>
          <FormField
            control={form.control}
            name="current"
            label="Current password"
            render={(field, props) => <Input {...field} {...props} type="password" autoComplete="current-password" />}
          />
          <FormField
            control={form.control}
            name="password"
            label="New password"
            description="From 10 to 72 characters."
            render={(field, props) => <Input {...field} {...props} type="password" autoComplete="new-password" />}
          />
          <DialogFooter>
            <Button type="submit" disabled={pending}>
              Change password
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}
