"use client";

import type { FieldPath, FieldValues, UseFormReturn } from "react-hook-form";

import type { ActionResult } from "@/lib/api";

import { useAction } from "../../_components/use-action";

/** Saves a settings form. When the API refuses it, each message goes to the field the API names. */
export function useSave<TValues extends FieldValues>(form: UseFormReturn<TValues>) {
  const { pending, run } = useAction();

  const save = (action: () => Promise<ActionResult>, success: string, onSaved?: () => void) =>
    run(action, success, {
      onResult: (result) => {
        if (result.ok) {
          onSaved?.();
          return;
        }
        for (const [name, message] of Object.entries(result.fields)) {
          form.setError(name as FieldPath<TValues>, { type: "server", message });
        }
      },
    });

  return { pending, save };
}
