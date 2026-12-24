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
import { Select, SelectContent, SelectGroup, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";

import { checkAiModel, saveAiProvider } from "./actions";
import { FormField } from "./form-field";
import { ModelPicker } from "./model-picker";
import {
  AI_ENDPOINTS,
  AI_PROVIDERS,
  type AiProvider,
  type AiProviderValues,
  aiProviderSchema,
  endpointFor,
  isSameAiTarget,
  withSavedKeyRule,
} from "./schema";
import { useSave } from "./use-save";

// Where the firm's data goes is the main thing an administrator decides here, so each choice says it.
export const PROVIDERS: Record<AiProvider, { name: string; dataGoes: string }> = {
  local: { name: "Local model (Ollama)", dataGoes: "Email and matter content stays on the firm's own machines." },
  bedrock: { name: "AWS Bedrock", dataGoes: "Email and matter content is sent to AWS." },
  openai: { name: "OpenAI API", dataGoes: "Email and matter content is sent to OpenAI." },
  openrouter: {
    name: "OpenRouter",
    dataGoes: "Email and matter content is sent to OpenRouter and to the provider it chooses for the model.",
  },
};

const ENDPOINT_HELP: Record<AiProvider, string> = {
  local: "Where the local model is served. The list has the usual addresses of Ollama.",
  bedrock: "The address of your AWS region. Pick the region from the list, or change it in the address.",
  openai: "OpenAI's standard address. Change it only if your account is served somewhere else.",
  openrouter: "OpenRouter's standard address. Change it only if yours differs.",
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
    // A firm that has saved no address yet starts with its provider's standard one in the field.
    values: { ...saved, endpoint: endpointFor(saved.provider, saved) },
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
                    // Each provider is served at another address, so the address follows the provider.
                    form.setValue("endpoint", endpointFor(value as AiProvider, saved), {
                      shouldDirty: true,
                      shouldValidate: true,
                    });
                  }}
                  aria-label="AI provider"
                  className="grid gap-3 sm:grid-cols-2 xl:grid-cols-4"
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
              description={ENDPOINT_HELP[provider]}
              render={(field, props) => (
                <div className="flex flex-wrap gap-2">
                  <Input
                    {...field}
                    {...props}
                    type="url"
                    placeholder={AI_ENDPOINTS[provider][0].address}
                    autoComplete="off"
                    className="min-w-48 flex-1"
                  />
                  {/* Shows the place of the address in the field when it is one of the list, and its own name otherwise. */}
                  <Select
                    value={AI_ENDPOINTS[provider].some(({ address }) => address === field.value) ? field.value : ""}
                    onValueChange={(address) =>
                      form.setValue("endpoint", address, { shouldDirty: true, shouldValidate: true })
                    }
                  >
                    <SelectTrigger aria-label="Standard addresses" className="max-w-full">
                      <SelectValue placeholder="Standard addresses" />
                    </SelectTrigger>
                    <SelectContent>
                      <SelectGroup>
                        {AI_ENDPOINTS[provider].map(({ address, where }) => (
                          <SelectItem key={address} value={address}>
                            {where}
                          </SelectItem>
                        ))}
                      </SelectGroup>
                    </SelectContent>
                  </Select>
                </div>
              )}
            />
            <FormField
              control={form.control}
              name="model"
              label="Model name"
              description="Exactly as the provider names it. Choose it from the provider's list, or type it."
              render={(field, props) => (
                <div className="flex gap-2">
                  <Input {...field} {...props} autoComplete="off" />
                  <ModelPicker
                    provider={PROVIDERS[provider].name}
                    chosen={field.value}
                    getTarget={() => form.getValues()}
                    onChoose={(model) => form.setValue("model", model.id, { shouldDirty: true, shouldValidate: true })}
                  />
                </div>
              )}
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
        <CardFooter className="flex-wrap gap-2">
          <Button type="submit" disabled={saving}>
            Save AI settings
          </Button>
          {/* One small question to the model, with what is in the form now. Nothing is saved, and no firm data is sent. */}
          <Button
            type="button"
            variant="outline"
            disabled={saving}
            onClick={form.handleSubmit((values) =>
              send(() => checkAiModel(values), "The model answered. The key and model work."),
            )}
          >
            Check model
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
