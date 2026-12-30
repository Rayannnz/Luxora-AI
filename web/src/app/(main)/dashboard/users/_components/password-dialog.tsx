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
import { setPassword } from "./actions";
import { type PasswordValues, passwordSchema } from "./schema";

const EMPTY: PasswordValues = { password: "" };

interface Person {
  id: string;
  name: string;
  hasPassword: boolean;
  isCurrentUser: boolean;
}

/**
 * An administrator gives a person a password: their first, or a new one for a forgotten one. Nothing is sent to
 * the person, so the administrator tells them.
 */
export function PasswordDialog({ user }: { user: Person }) {
  const [open, setOpen] = useState(false);
  const form = useForm<PasswordValues>({ resolver: zodResolver(passwordSchema), defaultValues: EMPTY });
  const { pending, save } = useSave(form);

  const onOpenChange = (next: boolean) => {
    setOpen(next);
    if (!next) form.reset(EMPTY);
  };

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogTrigger asChild>
        <Button variant="outline" size="sm" aria-label={`Password of ${user.name}`}>
          {user.hasPassword ? "New password" : "Set password"}
        </Button>
      </DialogTrigger>
      <DialogContent>
        <form
          noValidate
          className="flex flex-col gap-4"
          onSubmit={form.handleSubmit((values) =>
            save(
              () => setPassword(user.id, values),
              `Password set for ${user.name}`,
              () => onOpenChange(false),
            ),
          )}
        >
          <DialogHeader>
            <DialogTitle>Password of {user.name}</DialogTitle>
            <DialogDescription>
              {user.name} signs in with their email address and this password. No email is sent, so tell them yourself.{" "}
              {user.isCurrentUser
                ? "You stay signed in."
                : "They are signed out everywhere, and can change the password after signing in."}
            </DialogDescription>
          </DialogHeader>
          <FormField
            control={form.control}
            name="password"
            label={user.hasPassword ? "New password" : "Password"}
            description="From 10 to 72 characters."
            render={(field, props) => <Input {...field} {...props} type="password" autoComplete="new-password" />}
          />
          <DialogFooter>
            <Button type="submit" disabled={pending}>
              Save password
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}
