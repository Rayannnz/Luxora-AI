import { CircleAlert } from "lucide-react";
import type { Metadata } from "next";

import { Alert, AlertDescription } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import { Separator } from "@/components/ui/separator";
import { safePath } from "@/lib/session";
import { problemText } from "@/lib/sign-in-problems";

import { AUTH_BUTTON, AuthHeading, AuthShell } from "../_components/auth-shell";
import { FloatingField } from "../_components/floating-field";
import { PasswordField } from "../_components/password-field";
import { GoogleButton } from "../_components/social-auth/google-button";

export const metadata: Metadata = { title: "Sign in" };

export default async function Page({ searchParams }: PageProps<"/auth/sign-in">) {
  const { to, problem } = await searchParams;
  const message = problemText(problem);

  return (
    <AuthShell>
      <AuthHeading title="Sign in">Please sign in to continue to your account.</AuthHeading>
      <div className="flex flex-col gap-5">
        {message && (
          <Alert variant="destructive">
            <CircleAlert aria-hidden="true" />
            <AlertDescription>{message}</AlertDescription>
          </Alert>
        )}
        <form method="post" action="/auth/password" className="flex flex-col gap-5">
          <input type="hidden" name="to" value={safePath(to)} />
          <FloatingField id="email" name="email" label="Email" type="email" autoComplete="username" required />
          <PasswordField />
          <Button type="submit" className={AUTH_BUTTON}>
            Sign in
          </Button>
        </form>
        <div className="flex items-center gap-2.5">
          <Separator className="flex-1" />
          <span className="text-muted-foreground font-medium">or</span>
          <Separator className="flex-1" />
        </div>
        <form method="post" action="/auth/start">
          <input type="hidden" name="to" value={safePath(to)} />
          <GoogleButton type="submit" />
        </form>
      </div>
    </AuthShell>
  );
}
