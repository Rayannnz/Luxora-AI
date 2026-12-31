"use client";

import { useState, useTransition } from "react";

import { TriangleAlert } from "lucide-react";

import { Alert, AlertDescription } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Spinner } from "@/components/ui/spinner";
import { formatDateTime } from "@/lib/utils";

import { type PreviewResult, previewEmail } from "./actions";

/** Shows one email, read from Gmail at the click. Nothing of it is kept, and Gmail still counts it as unread. */
export function PreviewButton({
  id,
  subject,
  variant,
}: {
  id: string;
  subject: string;
  variant?: React.ComponentProps<typeof Button>["variant"];
}) {
  const [open, setOpen] = useState(false);
  const [result, setResult] = useState<PreviewResult | null>(null);
  const [pending, startTransition] = useTransition();

  const onOpenChange = (next: boolean) => {
    setOpen(next);
    if (!next) return;
    setResult(null);
    startTransition(async () => {
      const read = await previewEmail(id).catch(
        (): PreviewResult => ({
          ok: false,
          message: "The server could not be reached. Reload the page and try again.",
        }),
      );
      setResult(read);
    });
  };

  const email = result?.ok ? result.email : null;

  return (
    <>
      <Button
        size="sm"
        variant={variant}
        onClick={() => onOpenChange(true)}
        aria-label={`Preview email: ${subject || "no subject"}`}
      >
        Preview email
      </Button>
      <Dialog open={open} onOpenChange={onOpenChange}>
        <DialogContent className="sm:max-w-2xl">
          <DialogHeader>
            <DialogTitle className="wrap-break-word">{email?.subject || subject || "Untitled email"}</DialogTitle>
            <DialogDescription>
              {email
                ? "Read from the mailbox just now. This preview does not mark the email as read in Gmail."
                : "The email is read from the mailbox when you open this preview."}
            </DialogDescription>
          </DialogHeader>
          {(pending || !result) && (
            <p className="text-muted-foreground flex items-center gap-2 text-sm" aria-live="polite">
              <Spinner /> Loading the email from the mailbox…
            </p>
          )}
          {result && !result.ok && (
            <Alert variant="destructive">
              <TriangleAlert aria-hidden="true" />
              <AlertDescription>{result.message}</AlertDescription>
            </Alert>
          )}
          {email && (
            <div className="flex min-w-0 flex-col gap-3">
              <dl className="text-muted-foreground grid grid-cols-[auto_1fr] gap-x-3 gap-y-1 text-sm">
                <dt>From</dt>
                <dd className="text-foreground break-all">
                  {email.fromName ? `${email.fromName} <${email.from}>` : email.from}
                </dd>
                <dt>To</dt>
                <dd className="break-all">{email.to || "—"}</dd>
                {email.cc && (
                  <>
                    <dt>Copy to</dt>
                    <dd className="break-all">{email.cc}</dd>
                  </>
                )}
                <dt>Sent</dt>
                <dd>
                  <time dateTime={email.sentAt}>{formatDateTime(email.sentAt)}</time>
                </dd>
              </dl>
              {(!email.verified || email.uncertain) && (
                <Alert>
                  <TriangleAlert aria-hidden="true" />
                  <AlertDescription>
                    {email.verified
                      ? "Part of this email could not be read as text. Open it in Gmail to see all of it."
                      : "Gmail could not confirm who sent this email. Check it in Gmail before you rely on it."}
                  </AlertDescription>
                </Alert>
              )}
              {/* Email text is untrusted: React prints it as text, and it is never rendered as HTML. */}
              <p className="bg-muted/40 max-h-96 overflow-y-auto rounded-lg border p-3 text-sm whitespace-pre-wrap">
                {email.body || "No readable text was found in this email."}
              </p>
            </div>
          )}
        </DialogContent>
      </Dialog>
    </>
  );
}
