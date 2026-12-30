import { redirect } from "next/navigation";

import { CircleAlert } from "lucide-react";
import type { Metadata } from "next";

import { getMe } from "@/app/(main)/dashboard/_components/me";
import { Alert, AlertDescription } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import { safePath } from "@/lib/session";
import { problemText } from "@/lib/sign-in-problems";

import { AUTH_BUTTON, AuthHeading, AuthShell } from "../_components/auth-shell";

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
    <AuthShell>
      <AuthHeading title={<>Is {me.firmName} your firm?</>}>
        {me.addedBy || "The person who runs this installation"} added {me.email} to {me.firmName}. Continue only if you
        work there: its administrators control the Clio and AI accounts that are used with your mailbox.
      </AuthHeading>
      <div className="flex flex-col gap-5">
        {message && (
          <Alert variant="destructive">
            <CircleAlert aria-hidden="true" />
            <AlertDescription>{message}</AlertDescription>
          </Alert>
        )}
        <form method="post" action="/auth/accept">
          <input type="hidden" name="to" value={safePath(to)} />
          <Button type="submit" className={AUTH_BUTTON}>
            Continue
          </Button>
        </form>
        <form method="post" action="/auth/sign-out">
          <Button type="submit" variant="outline" className={AUTH_BUTTON}>
            This is not my firm
          </Button>
        </form>
      </div>
    </AuthShell>
  );
}
