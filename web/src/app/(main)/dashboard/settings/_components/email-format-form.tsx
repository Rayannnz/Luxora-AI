"use client";

import { zodResolver } from "@hookform/resolvers/zod";
import { useForm } from "react-hook-form";

import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardFooter, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Textarea } from "@/components/ui/textarea";

import { GmailLabelBadge } from "../../_components/status-badges";
import { saveEmailFormat } from "./actions";
import { FormField } from "./form-field";
import { type EmailFormatValues, emailFormatSchema } from "./schema";
import { useSave } from "./use-save";

export function EmailFormatForm({ saved }: { saved: EmailFormatValues }) {
  const form = useForm<EmailFormatValues>({ resolver: zodResolver(emailFormatSchema), values: saved });
  const { pending, save } = useSave(form);

  return (
    <form
      noValidate
      onSubmit={form.handleSubmit((values) => save(() => saveEmailFormat(values), "Saved the email format"))}
    >
      <Card>
        <CardHeader>
          <CardTitle className="leading-none">Email format</CardTitle>
          <CardDescription>
            How every email the system writes ends, and which Clio tasks count as follow-up tasks. These belong to this
            firm.
          </CardDescription>
        </CardHeader>
        <CardContent className="flex flex-col gap-5">
          <FormField
            control={form.control}
            name="signOffLine"
            label="Sign-off line"
            description={'Printed on the line after "Regards,". No personal name follows it.'}
            render={(field, props) => <Input {...field} {...props} className="lg:max-w-md" />}
          />
          <FormField
            control={form.control}
            name="footer"
            label="Footer and confidentiality notice"
            description="Added unchanged to the end of every email the system writes."
            render={(field, props) => <Textarea {...field} {...props} rows={4} />}
          />
          <FormField
            control={form.control}
            name="followUpTaskRule"
            label="Follow-up task name contains"
            description="A Clio task is a follow-up task when its name contains this text, in any capitalisation."
            render={(field, props) => <Input {...field} {...props} className="lg:max-w-md" />}
          />
          <div className="flex flex-col gap-1.5 text-sm">
            <div className="font-medium">Gmail labels</div>
            <div className="flex flex-wrap gap-2">
              <GmailLabelBadge label="Task Draft (Clio)" />
              <GmailLabelBadge label="Email Replies" />
            </div>
            <p className="text-muted-foreground">The two label names are the same for every firm.</p>
          </div>
        </CardContent>
        <CardFooter>
          <Button type="submit" disabled={pending}>
            Save email format
          </Button>
        </CardFooter>
      </Card>
    </form>
  );
}
