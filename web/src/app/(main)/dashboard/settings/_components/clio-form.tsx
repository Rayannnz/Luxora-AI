"use client";

import { useState } from "react";

import { zodResolver } from "@hookform/resolvers/zod";
import { X } from "lucide-react";
import { Controller, useForm } from "react-hook-form";

import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardFooter, CardHeader, CardTitle } from "@/components/ui/card";
import { Field, FieldDescription, FieldError, FieldLabel } from "@/components/ui/field";
import { Input } from "@/components/ui/input";

import { saveClioSettings } from "./actions";
import { FormField } from "./form-field";
import { CLIO_FIELDS, type ClioValues, clioSchema } from "./schema";
import { useSave } from "./use-save";

const FIELDS: Record<(typeof CLIO_FIELDS)[number], { label: string; use: string }> = {
  lawFirmName: { label: "Law firm name", use: "The office of the other side's attorney, as a reminder addresses it." },
  lawFirmEmail: {
    label: "Law firm email",
    use: "Finds the attorney's conversation, and matches an incoming email to its matter.",
  },
  lawFirmTelephone: { label: "Law firm telephone", use: "Put in the call task when reminders get no answer." },
  titleCompany: { label: "Title company", use: "Who a task about the title company is for." },
  lenderAttorney: { label: "Lender attorney", use: "Who a task about the lender's attorney is for." },
  specialInstructions: {
    label: "Special instructions",
    use: "If today's date is written in it, staff are handling the matter today and no reminder is drafted. Never sent to the AI.",
  },
  dead: {
    label: "Dead matter",
    use: "A matter with Yes here gets no reminders. Left empty, dead matters are not left out.",
  },
  bankClosing: {
    label: "Bank closing",
    use: "A matter with Yes here gets no reminders, unless a mailbox is set to handle this field on the Connections page. Left empty, bank closings are not left out.",
  },
};

export function ClioForm({ saved }: { saved: ClioValues }) {
  const form = useForm<ClioValues>({ resolver: zodResolver(clioSchema), values: saved });
  const { pending, save } = useSave(form);
  const [newRole, setNewRole] = useState("");

  const addRole = () => {
    const role = newRole.trim();
    const roles = form.getValues("attorneyRoles");
    if (role && !roles.some((item) => item.toLowerCase() === role.toLowerCase())) {
      form.setValue("attorneyRoles", [...roles, role], { shouldDirty: true, shouldValidate: true });
    }
    setNewRole("");
  };

  return (
    <form
      noValidate
      onSubmit={(event) => {
        // A role that was typed but not added yet is meant to be saved too.
        addRole();
        return form.handleSubmit((values) => save(() => saveClioSettings(values), "Saved the Clio settings"))(event);
      }}
    >
      <Card>
        <CardHeader>
          <CardTitle className="leading-none">Clio and Gmail</CardTitle>
          <CardDescription>
            What the system looks for in this firm's Clio, and how often it reads Gmail. Type each name exactly as Clio
            shows it. Capital letters do not matter. Leave a field empty if the firm does not use it.
          </CardDescription>
        </CardHeader>
        <CardContent className="flex flex-col gap-5">
          <div className="grid gap-5 lg:grid-cols-2">
            {CLIO_FIELDS.map((name) => (
              <FormField
                key={name}
                control={form.control}
                name={name}
                label={`${FIELDS[name].label} field`}
                description={FIELDS[name].use}
                render={(field, props) => <Input {...field} {...props} autoComplete="off" />}
              />
            ))}
          </div>

          <Controller
            control={form.control}
            name="attorneyRoles"
            render={({ field, fieldState }) => (
              <Field className="gap-1.5" data-invalid={fieldState.invalid}>
                <FieldLabel htmlFor="settings-new-role">Roles of the other side's attorney</FieldLabel>
                {field.value.length > 0 && (
                  <ul className="flex flex-wrap gap-2">
                    {field.value.map((role) => (
                      <li key={role} className="flex items-center gap-1 rounded-md border pl-2.5 text-sm">
                        <span className="break-all">{role}</span>
                        <Button
                          type="button"
                          variant="ghost"
                          size="icon-sm"
                          aria-label={`Remove ${role}`}
                          onClick={() => field.onChange(field.value.filter((item) => item !== role))}
                        >
                          <X />
                        </Button>
                      </li>
                    ))}
                  </ul>
                )}
                <div className="flex gap-2 lg:max-w-md">
                  <Input
                    id="settings-new-role"
                    ref={field.ref}
                    aria-invalid={fieldState.invalid}
                    autoComplete="off"
                    placeholder="Seller Attorney"
                    value={newRole}
                    onChange={(event) => setNewRole(event.target.value)}
                    onKeyDown={(event) => {
                      // Enter adds the role instead of saving the whole form.
                      if (event.key === "Enter") {
                        event.preventDefault();
                        addRole();
                      }
                    }}
                  />
                  <Button type="button" variant="outline" disabled={!newRole.trim()} onClick={addRole}>
                    Add role
                  </Button>
                </div>
                <FieldDescription>
                  A related contact with one of these roles on a matter is the other side's attorney.
                </FieldDescription>
                {fieldState.invalid && <FieldError errors={[fieldState.error]} />}
              </Field>
            )}
          />

          <FormField
            control={form.control}
            name="gmailPollSeconds"
            label="Check Gmail every (seconds)"
            description="60 is the smallest value, because the system looks once a minute for mailboxes that are due. The largest is 3600."
            render={(field, props) => (
              <Input
                {...field}
                {...props}
                type="number"
                inputMode="numeric"
                min={60}
                max={3600}
                className="lg:max-w-md"
                // An emptied number box reads as NaN, which React will not accept as a value.
                value={Number.isNaN(field.value) ? "" : field.value}
                onChange={(event) => field.onChange(event.target.valueAsNumber)}
              />
            )}
          />
        </CardContent>
        <CardFooter>
          <Button type="submit" disabled={pending}>
            Save Clio settings
          </Button>
        </CardFooter>
      </Card>
    </form>
  );
}
