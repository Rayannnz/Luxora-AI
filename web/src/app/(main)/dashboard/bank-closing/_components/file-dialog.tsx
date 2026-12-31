"use client";

import { useState } from "react";

import { zodResolver } from "@hookform/resolvers/zod";
import { type FieldPath, useForm, useWatch } from "react-hook-form";

import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Field, FieldDescription, FieldLabel } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { NativeSelect, NativeSelectOption } from "@/components/ui/native-select";
import { Textarea } from "@/components/ui/textarea";

import { useAction } from "../../_components/use-action";
import { FormField } from "../../settings/_components/form-field";
import { addBankFile, saveBankFile } from "./actions";
import { columnValues, formatMonth, valuesOf } from "./bank-files";
import type { BankFile } from "./data";
import { BANK_STATUSES, type BankFileValues, bankFileFormSchema, newBankFileSchema } from "./schema";

const EMPTY: BankFileValues = {
  status: "Active",
  clioNumber: "",
  receivedOn: "",
  propertyAddress: "",
  client: "",
  lender: "",
  referredBy: "",
  fileCategory: "",
  issues: "",
  titleCtc: "",
  lenderCtc: "",
  closedOn: "",
  remarks: "",
};

interface FileDialogProps {
  /** The file as it was when the person opened it. Without one, the dialog creates a file. */
  file?: BankFile;
  /** Every file, for the values that are already in use. */
  files: BankFile[];
  /** The button that opened the dialog, which gets the focus back. */
  opener: HTMLElement;
  onClose: () => void;
}

export function FileDialog({ file, files, opener, onClose }: FileDialogProps) {
  const form = useForm<BankFileValues>({
    resolver: zodResolver(file ? bankFileFormSchema : newBankFileSchema),
    defaultValues: file ? valuesOf(file) : EMPTY,
  });
  const { control } = form;
  const { pending, run } = useAction();
  // Somebody else saved first. Saving again would undo their change unseen, so the dialog stays shut to it.
  const [outdated, setOutdated] = useState(false);
  const closedOn = useWatch({ control, name: "closedOn" });

  const submit = form.handleSubmit((values) =>
    run(
      () => (file ? saveBankFile(file.id, file.version, values) : addBankFile(values)),
      file ? "Changes saved" : "File created",
      {
        onResult: (result) => {
          if (result.ok) {
            onClose();
            return;
          }
          if (result.code === "changed") setOutdated(true);
          for (const [name, message] of Object.entries(result.fields)) {
            form.setError(name as FieldPath<BankFileValues>, { type: "server", message });
          }
        },
      },
    ),
  );

  const needed = (label: string, always = false) => (always || !file ? `${label} *` : label);

  /** A one-line text. With `suggest` it offers the values of other files, and takes a new one. */
  const line = (
    name:
      | "clioNumber"
      | "propertyAddress"
      | "client"
      | "lender"
      | "referredBy"
      | "fileCategory"
      | "titleCtc"
      | "lenderCtc",
    label: string,
    placeholder: string,
    { description, suggest = false }: { description?: string; suggest?: boolean } = {},
  ) => (
    <FormField
      control={control}
      name={name}
      label={label}
      description={description}
      render={(field, props) => (
        <>
          <Input
            {...field}
            {...props}
            placeholder={placeholder}
            autoComplete="off"
            aria-required={label.endsWith("*")}
            list={suggest ? `known-${name}` : undefined}
          />
          {suggest && (
            <datalist id={`known-${name}`}>
              {columnValues(files, name)
                .filter(({ value }) => value !== "")
                .map(({ value }) => (
                  <option key={value} value={value} />
                ))}
            </datalist>
          )}
        </>
      )}
    />
  );

  const day = (name: "receivedOn" | "closedOn", label: string) => (
    <FormField
      control={control}
      name={name}
      label={label}
      render={(field, props) => <Input {...field} {...props} type="date" aria-required={label.endsWith("*")} />}
    />
  );

  const paragraph = (name: "issues" | "remarks", label: string, placeholder: string) => (
    <div className="sm:col-span-2">
      <FormField
        control={control}
        name={name}
        label={label}
        render={(field, props) => <Textarea {...field} {...props} placeholder={placeholder} />}
      />
    </div>
  );

  return (
    <Dialog open onOpenChange={(open) => !open && onClose()}>
      <DialogContent
        className="max-h-[calc(100dvh-2rem)] overflow-y-auto sm:max-w-3xl"
        onCloseAutoFocus={(event) => {
          event.preventDefault();
          opener.focus();
        }}
      >
        <form noValidate className="flex min-w-0 flex-col gap-4" onSubmit={submit}>
          <DialogHeader className="pr-8">
            <DialogTitle>{file ? "Edit bank closing file" : "Create a new bank closing file"}</DialogTitle>
            <DialogDescription className="wrap-anywhere">
              {file
                ? `${file.propertyAddress} · Add notes or update any field, then save your changes.`
                : "Required fields are marked. The file will be saved and available in search immediately."}
            </DialogDescription>
          </DialogHeader>
          <div className="grid items-start gap-4 sm:grid-cols-2">
            <FormField
              control={control}
              name="status"
              label="File status"
              description={file ? undefined : "Defaults to Active."}
              render={(field, props) => (
                <NativeSelect {...field} {...props} className="w-full">
                  {BANK_STATUSES.map((status) => (
                    <NativeSelectOption key={status} value={status}>
                      {status}
                    </NativeSelectOption>
                  ))}
                </NativeSelect>
              )}
            />
            {line("clioNumber", "CLIO number", "C - 12345", {
              description: "Use the format C - followed by the matter number.",
            })}
            {day("receivedOn", needed("Received on"))}
            {line("propertyAddress", needed("Property address", true), "Full property address")}
            {line("client", needed("Client"), "Client name")}
            {line("lender", needed("Lender"), "Select or enter a lender", { suggest: true })}
            {line("referredBy", "Referred by", "Select or enter a referral source", { suggest: true })}
            {line("fileCategory", "File category", "Select or enter a category", { suggest: true })}
            {paragraph("issues", "Issues", "Any issues that need attention")}
            {line("titleCtc", "Title CTC", "YYYY-MM-DD or a note", { description: "Enter a date or a short note." })}
            {line("lenderCtc", "Lender CTC", "YYYY-MM-DD or a note", { description: "Enter a date or a short note." })}
            {day("closedOn", "Closed on")}
            <Field className="gap-1.5">
              <FieldLabel htmlFor="bank-file-month">Month–year</FieldLabel>
              <Input
                id="bank-file-month"
                readOnly
                className="bg-muted"
                value={closedOn ? formatMonth(closedOn.slice(0, 7)) : ""}
                placeholder="Calculated after a closing date is entered"
              />
              <FieldDescription>Calculated automatically from Closed on.</FieldDescription>
            </Field>
            {paragraph("remarks", "Remarks", "Additional notes")}
          </div>
          {outdated && (
            <Alert variant="destructive">
              <AlertTitle>Someone else saved this file first</AlertTitle>
              <AlertDescription>
                Your changes were not saved. The screen behind this window has the newer file. Copy what you still need
                from here, close this window and open the file again.
              </AlertDescription>
            </Alert>
          )}
          <DialogFooter>
            <Button type="button" variant="outline" onClick={onClose}>
              Cancel
            </Button>
            <Button type="submit" disabled={pending || outdated}>
              {file ? "Save changes" : "Create file"}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}
