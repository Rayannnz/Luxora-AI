"use client";

import { useState } from "react";

import { zodResolver } from "@hookform/resolvers/zod";
import { Controller, type ControllerRenderProps, useForm, useWatch } from "react-hook-form";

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
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardFooter, CardHeader, CardTitle } from "@/components/ui/card";
import { Field, FieldContent, FieldDescription, FieldError, FieldLabel, FieldTitle } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { RadioGroup, RadioGroupItem } from "@/components/ui/radio-group";

import { saveAiProvider } from "./actions";
import { FormField } from "./form-field";
import {
  AI_PROVIDERS,
  type AiProvider,
  type AiProviderValues,
  aiProviderSchema,
  isSameAiTarget,
  withSavedKeyRule,
} from "./schema";
import { useSave } from "./use-save";

// Where the firm's data goes is the main thing an administrator decides here, so each choice says it.
export const PROVIDERS: Record<AiProvider, { name: string; dataGoes: string }> = {
  local: { name: "Local model (Ollama)", dataGoes: "Email and matter content stays on the firm's own machines." },
  bedrock: { name: "AWS Bedrock", dataGoes: "Email and matter content is sent to AWS." },
  openai: { name: "OpenAI API", dataGoes: "Email and matter content is sent to OpenAI." },
};

const checkForm = zodResolver(aiProviderSchema);

type NumberField = "timeoutSeconds" | "contextTokens" | "concurrentJobs";

function numberInput(
  field: ControllerRenderProps<AiProviderValues, NumberField>,
  props: { id: string; "aria-invalid": boolean },
) {
  return (
    <Input
      {...props}
      type="number"
      inputMode="numeric"
      name={field.name}
      ref={field.ref}
      onBlur={field.onBlur}
      // An emptied number box reads as NaN, which React will not accept as a value.
      value={Number.isNaN(field.value) ? "" : field.value}
      onChange={(event) => field.onChange(event.target.valueAsNumber)}
    />
  );
}

export function AiProviderForm({ saved }: { saved: AiProviderValues }) {
  const form = useForm<AiProviderValues>({
    resolver: (values, context, options) => checkForm(withSavedKeyRule(values, saved), context, options),
    values: saved,
  });
  const { pending: saving, save: send } = useSave(form);
  const provider = useWatch({ control: form.control, name: "provider" });
  const endpoint = useWatch({ control: form.control, name: "endpoint" });
  const isSameTarget = isSameAiTarget({ provider, endpoint }, saved);
  // Set while the administrator is asked to confirm a change of where the firm's data goes.
  const [pending, setPending] = useState<AiProviderValues | null>(null);

  const save = (values: AiProviderValues) => {
    setPending(null);
    // The key is write-only: once it is saved, the box is emptied.
    send(
      () => saveAiProvider(values),
      `Saved AI settings: ${PROVIDERS[values.provider].name}`,
      () => form.setValue("apiKey", ""),
    );
  };

  let keyDescription = "Stored encrypted. It is never shown again after it is saved.";
  if (provider === "local") {
    keyDescription = "A local model needs no key.";
  } else if (saved.hasSavedKey && !isSameTarget) {
    keyDescription =
      "Type the key again: the saved key is only used with the provider and address it was saved for, so it cannot be sent anywhere else.";
  }

  const onSubmit = (values: AiProviderValues) => {
    if (isSameAiTarget(values, saved)) {
      save(values);
    } else {
      setPending(values);
    }
  };

  return (
    <form noValidate onSubmit={form.handleSubmit(onSubmit)}>
      <Card>
        <CardHeader>
          <CardTitle className="leading-none">AI provider</CardTitle>
          <CardDescription>
            Where the AI that writes drafts runs. There is no automatic fallback from a local model to a cloud provider.
          </CardDescription>
        </CardHeader>
        <CardContent className="flex flex-col gap-5">
          <Controller
            control={form.control}
            name="provider"
            render={({ field, fieldState }) => (
              <>
                <RadioGroup
                  value={field.value}
                  onValueChange={(value) => {
                    field.onChange(value);
                  }}
                  aria-label="AI provider"
                  className="grid gap-3 lg:grid-cols-3"
                >
                  {AI_PROVIDERS.map((id) => (
                    <FieldLabel key={id} htmlFor={`provider-${id}`}>
                      <Field orientation="horizontal">
                        <FieldContent>
                          <FieldTitle>{PROVIDERS[id].name}</FieldTitle>
                          <FieldDescription>{PROVIDERS[id].dataGoes}</FieldDescription>
                        </FieldContent>
                        <RadioGroupItem value={id} id={`provider-${id}`} />
                      </Field>
                    </FieldLabel>
                  ))}
                </RadioGroup>
                {fieldState.invalid && <FieldError errors={[fieldState.error]} />}
              </>
            )}
          />

          <div className="grid gap-5 lg:grid-cols-2">
            <FormField
              control={form.control}
              name="endpoint"
              label="Endpoint address"
              description={
                provider === "local"
                  ? "Where the local model is served, for example http://ollama:11434/v1."
                  : "Leave empty to use the provider's standard address."
              }
              render={(field, props) => (
                <Input {...field} {...props} type="url" placeholder="https://" autoComplete="off" />
              )}
            />
            <FormField
              control={form.control}
              name="model"
              label="Model name"
              description="Exactly as the provider names it."
              render={(field, props) => <Input {...field} {...props} autoComplete="off" />}
            />
          </div>

          <FormField
            control={form.control}
            name="apiKey"
            label="Key"
            description={keyDescription}
            render={(field, props) => (
              <Input
                {...field}
                {...props}
                type="password"
                autoComplete="off"
                disabled={provider === "local"}
                placeholder={saved.hasSavedKey && isSameTarget ? "Leave empty to keep the saved key" : undefined}
                className="lg:max-w-md"
              />
            )}
          />

          <div className="grid gap-5 sm:grid-cols-3">
            <FormField
              control={form.control}
              name="timeoutSeconds"
              label="Timeout (seconds)"
              description="How long to wait for one answer."
              render={numberInput}
            />
            <FormField
              control={form.control}
              name="contextTokens"
              label="Context size (tokens)"
              description="How much text the model can read at once."
              render={numberInput}
            />
            <FormField
              control={form.control}
              name="concurrentJobs"
              label="AI jobs at once"
              description="Keep this low on a local machine."
              render={numberInput}
            />
          </div>
        </CardContent>
        <CardFooter>
          <Button type="submit" disabled={saving}>
            Save AI settings
          </Button>
        </CardFooter>
      </Card>

      <AlertDialog
        open={pending !== null}
        onOpenChange={(open) => {
          if (!open) setPending(null);
        }}
      >
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>
              {pending?.provider === saved.provider
                ? "Change the endpoint address?"
                : `Change the AI provider to ${pending && PROVIDERS[pending.provider].name}?`}
            </AlertDialogTitle>
            <AlertDialogDescription>
              Email and matter content will be sent to{" "}
              <span className="break-all">
                {pending?.endpoint || `the standard address of ${pending && PROVIDERS[pending.provider].name}`}
              </span>
              . The change is recorded in the audit log. Run the evaluation again afterwards.
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>Cancel</AlertDialogCancel>
            <AlertDialogAction onClick={() => pending && save(pending)}>
              {pending?.provider === saved.provider ? "Change address" : "Change provider"}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </form>
  );
}
