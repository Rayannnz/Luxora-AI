"use client";

import { useState, useTransition } from "react";

import { Button } from "@/components/ui/button";
import {
  Command,
  CommandEmpty,
  CommandGroup,
  CommandInput,
  CommandItem,
  CommandList,
  CommandShortcut,
} from "@/components/ui/command";
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover";

import { type AiModelsResult, listAiModels } from "./actions";
import type { AiModel } from "./data";
import type { AiProviderValues } from "./schema";

const tokens = new Intl.NumberFormat("en", { notation: "compact" });

/** The models in the provider's order, one list per maker. */
function byMaker(models: AiModel[]) {
  const groups = new Map<string, AiModel[]>();
  for (const model of models) groups.set(model.group, [...(groups.get(model.group) ?? []), model]);
  return [...groups];
}

/**
 * Lists the models of the provider in the form, grouped by maker, to choose one from. It asks the provider each time it
 * is opened, with the address and key that are in the form then. The name can still be typed by hand.
 */
export function ModelPicker({
  provider,
  chosen,
  getTarget,
  onChoose,
}: {
  /** The heading for models that have no maker of their own. */
  provider: string;
  chosen: string;
  getTarget: () => Pick<AiProviderValues, "provider" | "endpoint" | "apiKey">;
  onChoose: (model: AiModel) => void;
}) {
  const [open, setOpen] = useState(false);
  const [result, setResult] = useState<AiModelsResult | null>(null);
  const [loading, startLoading] = useTransition();

  const onOpenChange = (next: boolean) => {
    setOpen(next);
    if (!next) return;
    setResult(null);
    startLoading(async () => {
      const { provider, endpoint, apiKey } = getTarget();
      setResult(
        await listAiModels({ provider, endpoint, apiKey }).catch(
          (): AiModelsResult => ({
            ok: false,
            message: "The server could not be reached. Reload the page and try again.",
          }),
        ),
      );
    });
  };

  // Nothing to show until the provider has answered.
  const shown = loading ? null : result;

  return (
    <Popover open={open} onOpenChange={onOpenChange}>
      <PopoverTrigger asChild>
        <Button type="button" variant="outline">
          Choose a model
        </Button>
      </PopoverTrigger>
      <PopoverContent align="end" className="w-96 max-w-[calc(100vw-2rem)] p-0">
        {shown === null && (
          <p role="status" className="text-muted-foreground p-3">
            Asking the provider for its models…
          </p>
        )}
        {shown?.ok === false && (
          <p role="alert" className="text-destructive p-3">
            {shown.message}
          </p>
        )}
        {shown?.ok && (
          <Command>
            <CommandInput placeholder="Search the models" aria-label="Search the models" />
            <CommandList>
              <CommandEmpty>No model matches.</CommandEmpty>
              {byMaker(shown.models).map(([maker, models]) => (
                <CommandGroup key={maker} heading={maker || provider}>
                  {models.map((model) => (
                    <CommandItem
                      key={model.id}
                      value={model.id}
                      keywords={[model.name, model.group]}
                      data-checked={model.id === chosen}
                      onSelect={() => {
                        onChoose(model);
                        setOpen(false);
                      }}
                    >
                      <span className="truncate">{model.name}</span>
                      {model.contextTokens > 0 && (
                        <CommandShortcut className="tracking-normal">
                          {tokens.format(model.contextTokens)} tokens
                        </CommandShortcut>
                      )}
                    </CommandItem>
                  ))}
                </CommandGroup>
              ))}
            </CommandList>
          </Command>
        )}
      </PopoverContent>
    </Popover>
  );
}
