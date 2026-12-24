import { CircleAlert } from "lucide-react";
import type { Metadata } from "next";

import { AppLogo } from "@/components/app-logo";
import { Alert, AlertDescription } from "@/components/ui/alert";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { APP_CONFIG } from "@/config/app-config";
import { safePath } from "@/lib/session";
import { problemText } from "@/lib/sign-in-problems";

import { GoogleButton } from "../_components/social-auth/google-button";

export const metadata: Metadata = { title: "Sign in" };

export default async function Page({ searchParams }: PageProps<"/auth/sign-in">) {
  const { to, problem } = await searchParams;
  const message = problemText(problem);

  return (
    <main className="bg-background flex min-h-dvh flex-col items-center justify-center gap-6 p-4">
      <div className="flex items-center gap-2">
        <AppLogo className="size-5" />
        <span className="text-base font-semibold">{APP_CONFIG.name}</span>
      </div>
      <Card className="w-full max-w-sm">
        <CardHeader>
          <CardTitle>
            <h1>Sign in</h1>
          </CardTitle>
          <CardDescription>Use the Google account your firm's administrator added.</CardDescription>
        </CardHeader>
        <CardContent className="flex flex-col gap-4">
          {message && (
            <Alert variant="destructive">
              <CircleAlert aria-hidden="true" />
              <AlertDescription>{message}</AlertDescription>
            </Alert>
          )}
          <form method="post" action="/auth/start">
            <input type="hidden" name="to" value={safePath(to)} />
            <GoogleButton type="submit" className="w-full" />
          </form>
        </CardContent>
      </Card>
    </main>
  );
}
