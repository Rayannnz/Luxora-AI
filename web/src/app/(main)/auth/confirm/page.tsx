import { redirect } from "next/navigation";

import { CircleAlert } from "lucide-react";
import type { Metadata } from "next";

import { getMe } from "@/app/(main)/dashboard/_components/me";
import { AppLogo } from "@/components/app-logo";
import { Alert, AlertDescription } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { APP_CONFIG } from "@/config/app-config";
import { safePath } from "@/lib/session";
import { problemText } from "@/lib/sign-in-problems";

export const metadata: Metadata = { title: "Confirm your firm" };

/** Asked once, before anything else: any firm's administrator can add any address. */
export default async function Page({
  searchParams,
}: {
  searchParams: Promise<Record<string, string | string[] | undefined>>;
}) {
  const { to, problem } = await searchParams;
  const me = await getMe();
  if (!me.mustConfirmFirm) redirect(safePath(to));
  const message = problemText(problem);

  return (
    <main className="bg-background flex min-h-dvh flex-col items-center justify-center gap-6 p-4">
      <div className="flex items-center gap-2">
        <AppLogo className="size-5" />
        <span className="text-base font-semibold">{APP_CONFIG.name}</span>
      </div>
      <Card className="w-full max-w-sm">
        <CardHeader>
          <CardTitle className="wrap-anywhere">
            <h1>Is {me.firmName} your firm?</h1>
          </CardTitle>
          <CardDescription className="wrap-anywhere">
            {me.addedBy || "The person who runs this installation"} added {me.email} to {me.firmName}. Continue only if
            you work there: its administrators control the Clio and AI accounts that are used with your mailbox.
          </CardDescription>
        </CardHeader>
        <CardContent className="flex flex-col gap-4">
          {message && (
            <Alert variant="destructive">
              <CircleAlert aria-hidden="true" />
              <AlertDescription>{message}</AlertDescription>
            </Alert>
          )}
          <form method="post" action="/auth/accept">
            <input type="hidden" name="to" value={safePath(to)} />
            <Button type="submit" className="w-full">
              Continue
            </Button>
          </form>
          <form method="post" action="/auth/sign-out">
            <Button type="submit" variant="outline" className="w-full">
              This is not my firm
            </Button>
          </form>
        </CardContent>
      </Card>
    </main>
  );
}
