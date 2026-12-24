"use client";

import { useState } from "react";

import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardFooter, CardHeader, CardTitle } from "@/components/ui/card";
import { Field, FieldError, FieldLabel } from "@/components/ui/field";
import { Textarea } from "@/components/ui/textarea";
import { formatDateTime } from "@/lib/utils";

import { ConfirmButton } from "../../_components/confirm-button";
import { StatusBadge } from "../../_components/status-badges";
import { useAction } from "../../_components/use-action";
import { activateInstructions, saveInstructions } from "./actions";
import type { InstructionVersion } from "./data";

export function Instructions({ versions }: { versions: InstructionVersion[] }) {
  const active = versions.find((version) => version.active);
  const [text, setText] = useState(active?.text ?? "");
  const [textError, setTextError] = useState("");
  const { pending, run } = useAction();

  const saveVersion = () => {
    setTextError("");
    run(() => saveInstructions(text), "Saved the instructions as a new version", {
      onResult: (result) => {
        if (!result.ok) setTextError(result.fields.text ?? "");
      },
    });
  };

  return (
    <div className="flex flex-col gap-4">
      <Card>
        <CardHeader>
          <CardTitle className="leading-none">Instruction versions</CardTitle>
          <CardDescription>
            The firm-approved instructions the AI follows. Every recommendation records the version it was written with.
          </CardDescription>
        </CardHeader>
        <CardContent>
          <ul className="flex flex-col gap-3">
            {versions.map((version) => (
              <li key={version.version} className="flex flex-col gap-2 rounded-lg border p-3">
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <div className="flex flex-wrap items-center gap-2 text-sm">
                    <span className="font-medium">{version.version}</span>
                    {version.active && <StatusBadge tone="success">Active</StatusBadge>}
                    <span className="text-muted-foreground">
                      {version.createdBy}, {formatDateTime(version.createdAt)}
                    </span>
                  </div>
                  {!version.active && (
                    <ConfirmButton
                      variant="outline"
                      size="sm"
                      disabled={pending}
                      title={`Make ${version.version} the active instructions?`}
                      description="New drafts are written with this version from now on. The change is recorded in the audit log."
                      confirmLabel="Make active"
                      onConfirm={() =>
                        run(
                          () => activateInstructions(version.version),
                          `Made ${version.version} the active instructions`,
                        )
                      }
                    >
                      Make active
                    </ConfirmButton>
                  )}
                </div>
                <details className="text-sm">
                  <summary className="text-muted-foreground hover:text-foreground w-fit cursor-pointer">
                    Show the text
                  </summary>
                  <p className="mt-2 whitespace-pre-wrap">{version.text}</p>
                </details>
              </li>
            ))}
          </ul>
        </CardContent>
      </Card>

      <Card>
        <CardHeader>
          <CardTitle className="leading-none">New version</CardTitle>
          <CardDescription>
            Starts from the active version. Saving adds a version; it becomes active only when you make it active. Write
            about tone and content only: the program adds the greeting, the closing and the sign-off line itself, and an
            answer that repeats them is not used.
          </CardDescription>
        </CardHeader>
        <CardContent>
          <Field className="gap-2" data-invalid={textError !== ""}>
            <FieldLabel htmlFor="new-instructions">Instructions text</FieldLabel>
            <Textarea
              id="new-instructions"
              rows={12}
              aria-invalid={textError !== ""}
              value={text}
              onChange={(event) => setText(event.target.value)}
            />
            {textError && <FieldError>{textError}</FieldError>}
          </Field>
        </CardContent>
        <CardFooter>
          <Button disabled={pending || !text.trim() || text === active?.text} onClick={saveVersion}>
            Save as new version
          </Button>
        </CardFooter>
      </Card>
    </div>
  );
}
