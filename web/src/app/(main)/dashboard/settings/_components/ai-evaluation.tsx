"use client";

import { useEffect } from "react";

import { useRouter } from "next/navigation";

import { Button } from "@/components/ui/button";
import {
  Card,
  CardAction,
  CardContent,
  CardDescription,
  CardFooter,
  CardHeader,
  CardTitle,
} from "@/components/ui/card";
import { Progress } from "@/components/ui/progress";
import { formatDateTime } from "@/lib/utils";

import { StatusBadge } from "../../_components/status-badges";
import { useAction } from "../../_components/use-action";
import { startEvaluation } from "./actions";
import { PROVIDERS } from "./ai-provider-form";
import type { Evaluation } from "./data";

const REFRESH_MS = 5000;

function ResultBadge({ result }: { result?: Evaluation }) {
  if (!result) return <StatusBadge tone="warning">Not evaluated</StatusBadge>;
  if (!result.current) return <StatusBadge tone="warning">Out of date</StatusBadge>;
  return (
    <StatusBadge tone={result.passed === result.total ? "success" : "danger"}>
      {result.passed} of {result.total} passed
    </StatusBadge>
  );
}

/** Runs the evaluation set and shows its last result. It warns and never blocks: whether to use a provider is the firm's decision. */
export function AiEvaluation({ runs }: { runs: Evaluation[] }) {
  const router = useRouter();
  const { pending, run } = useAction();
  const latest = runs[0];
  const isRunning = latest?.status === "running";
  const result = runs.find((item) => item.status === "finished");

  useEffect(() => {
    if (!isRunning) return;
    const timer = setInterval(() => router.refresh(), REFRESH_MS);
    return () => clearInterval(timer);
  }, [isRunning, router]);

  return (
    <Card>
      <CardHeader>
        <CardTitle className="leading-none">Evaluation</CardTitle>
        <CardDescription>
          Asks the saved provider a fixed set of invented cases and checks each answer. Run it before you rely on a
          provider. The provider is used whether or not it was evaluated.
        </CardDescription>
        <CardAction>
          <ResultBadge result={result} />
        </CardAction>
      </CardHeader>
      <CardContent className="flex flex-col gap-3 text-sm">
        {!result && <p>The evaluation has not been completed on any provider yet.</p>}
        {result && !result.current && <p>Not evaluated since the provider was changed.</p>}
        {result && (
          <dl className="grid gap-3 sm:grid-cols-3">
            <div>
              <dt className="text-muted-foreground">{result.current ? "Last result" : "Earlier result"}</dt>
              <dd>
                {result.passed} of {result.total} cases passed
              </dd>
            </div>
            <div>
              <dt className="text-muted-foreground">Finished</dt>
              <dd className="tabular-nums">{formatDateTime(result.finishedAt ?? result.startedAt)}</dd>
            </div>
            <div>
              <dt className="text-muted-foreground">Provider and model</dt>
              <dd className="break-words">
                {PROVIDERS[result.provider].name}, {result.model}
              </dd>
              <dd className="text-muted-foreground break-all">{result.endpoint || "Standard address"}</dd>
            </div>
          </dl>
        )}
        {latest?.status === "failed" && (
          <p className="text-destructive">
            The run started {formatDateTime(latest.startedAt)} could not be completed. {latest.problem}
          </p>
        )}
        {isRunning && (
          <div className="flex flex-col gap-1.5">
            <p role="status">
              Running: {latest.answered} of {latest.total} cases answered.
            </p>
            <Progress aria-label="Evaluation progress" value={(100 * latest.answered) / latest.total} />
          </div>
        )}
      </CardContent>
      <CardFooter>
        <Button
          type="button"
          variant="outline"
          disabled={pending || isRunning}
          onClick={() => run(startEvaluation, "Started the evaluation")}
        >
          {isRunning ? "Evaluation running" : "Run evaluation"}
        </Button>
      </CardFooter>
    </Card>
  );
}
