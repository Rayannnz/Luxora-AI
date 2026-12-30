import type { Metadata } from "next";

import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";

import { AiEvaluation } from "./_components/ai-evaluation";
import { AiProviderForm } from "./_components/ai-provider-form";
import { BusinessHoursForm } from "./_components/business-hours-form";
import { ClioForm } from "./_components/clio-form";
import { getSettings } from "./_components/data";
import { EmailFormatForm } from "./_components/email-format-form";
import { Instructions } from "./_components/instructions";
import { ResetData } from "./_components/reset-data";

export const metadata: Metadata = { title: "Settings" };

export default async function Page() {
  const settings = await getSettings();

  return (
    <div className="flex flex-col gap-4">
      <div className="space-y-1">
        <h1 className="text-3xl font-semibold tracking-tight">Settings</h1>
        <p className="text-muted-foreground text-sm">
          These settings belong to this firm. Changes are recorded in the audit log. Automatic sending is switched on
          for each mailbox by itself, on the Connections screen.
        </p>
      </div>
      <Tabs defaultValue="ai" className="gap-4">
        <TabsList className="max-w-full flex-wrap justify-start group-data-horizontal/tabs:h-auto">
          <TabsTrigger value="ai">AI provider</TabsTrigger>
          <TabsTrigger value="hours">Business hours</TabsTrigger>
          <TabsTrigger value="email">Email format</TabsTrigger>
          <TabsTrigger value="clio">Clio and Gmail</TabsTrigger>
          <TabsTrigger value="instructions">Instructions</TabsTrigger>
          <TabsTrigger value="data">Data</TabsTrigger>
        </TabsList>
        <TabsContent value="ai" className="flex flex-col gap-4">
          <AiProviderForm saved={settings.ai} />
          <AiEvaluation runs={settings.aiEvaluations} />
        </TabsContent>
        <TabsContent value="hours">
          <BusinessHoursForm saved={settings.businessHours} />
        </TabsContent>
        <TabsContent value="email">
          <EmailFormatForm saved={settings.emailFormat} />
        </TabsContent>
        <TabsContent value="clio">
          <ClioForm saved={settings.clio} />
        </TabsContent>
        <TabsContent value="instructions">
          <Instructions versions={settings.instructions} />
        </TabsContent>
        <TabsContent value="data">
          <ResetData />
        </TabsContent>
      </Tabs>
    </div>
  );
}
