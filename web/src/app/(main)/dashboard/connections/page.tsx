import { CircleAlert } from "lucide-react";
import type { Metadata } from "next";

import { Alert, AlertDescription } from "@/components/ui/alert";
import { problemText } from "@/lib/sign-in-problems";

import { Connections } from "./_components/connections";
import { getConnections } from "./_components/data";

export const metadata: Metadata = { title: "Connections" };

export default async function Page({ searchParams }: PageProps<"/dashboard/connections">) {
  const data = await getConnections();
  const problem = problemText((await searchParams).problem);

  return (
    <div className="flex flex-col gap-4 md:gap-6">
      <div className="space-y-1">
        <h1 className="text-3xl font-semibold tracking-tight">Connections</h1>
        <p className="text-muted-foreground text-sm">
          Access is approved on Google's and Clio's own pages. Lexora AI never sees a password, and you can withdraw
          access at any time.
        </p>
      </div>
      {problem && (
        <Alert variant="destructive">
          <CircleAlert aria-hidden="true" />
          <AlertDescription>{problem}</AlertDescription>
        </Alert>
      )}
      <Connections data={data} />
    </div>
  );
}
