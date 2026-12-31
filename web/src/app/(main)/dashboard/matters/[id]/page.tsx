import type { ReactNode } from "react";

import Link from "next/link";
import { notFound } from "next/navigation";

import { ArrowLeft } from "lucide-react";
import type { Metadata } from "next";

import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { formatDate } from "@/lib/utils";

import { TasksTable } from "../../tasks/_components/tasks-table";
import { ClioProblem, OpenInClio, OrNone } from "../_components/clio-list";
import { getMatter, type MatterDetail, orProblem } from "../_components/data";
import { MatterStatus } from "../_components/matter-status";

export const metadata: Metadata = { title: "Matter" };

function BackLink() {
  return (
    <Link
      href="/dashboard/matters"
      className="text-muted-foreground hover:text-foreground inline-flex items-center gap-1 text-sm"
    >
      <ArrowLeft className="size-4" aria-hidden="true" />
      Back to the matters
    </Link>
  );
}

/** Names with their values. */
function Values({ values }: { values: { name: string; value: string }[] }) {
  return (
    <dl className="grid grid-cols-1 gap-x-6 gap-y-3 text-sm sm:grid-cols-2">
      {values.map(({ name, value }, index) => (
        // Clio allows two custom fields of one name.
        // biome-ignore lint/suspicious/noArrayIndexKey: the list never changes on the page
        <div key={`${index} ${name}`} className="min-w-0">
          <dt className="text-muted-foreground break-words">{name}</dt>
          <dd className="font-medium whitespace-pre-line">
            <OrNone value={value} />
          </dd>
        </div>
      ))}
    </dl>
  );
}

function Section({ title, children }: { title: string; children: ReactNode }) {
  return (
    <Card>
      <CardHeader>
        <CardTitle>{title}</CardTitle>
      </CardHeader>
      <CardContent>{children}</CardContent>
    </Card>
  );
}

function Contacts({ contacts }: { contacts: MatterDetail["contacts"] }) {
  if (contacts.length === 0) return <p className="text-muted-foreground text-sm">Clio names no contact.</p>;
  return (
    <ul className="flex flex-col gap-3 text-sm">
      {contacts.map((contact, index) => (
        // One contact can be on a matter twice, with two roles.
        // biome-ignore lint/suspicious/noArrayIndexKey: the list never changes on the page
        <li key={index} className="flex flex-col gap-0.5">
          <span className="flex flex-wrap gap-x-2">
            <span className="font-medium break-words">{contact.name || "No name"}</span>
            <span className="text-muted-foreground">
              {[contact.isClient ? "Client" : "", contact.role].filter(Boolean).join(", ") || "No role in Clio"}
            </span>
          </span>
          <span className="text-muted-foreground break-all">
            {[contact.email, contact.phone].filter(Boolean).join(" · ")}
          </span>
        </li>
      ))}
    </ul>
  );
}

const date = (value: string | null) => (value ? formatDate(value) : "");

export default async function Page({ params }: { params: Promise<{ id: string }> }) {
  const { id } = await params;
  const answer = await orProblem(getMatter(id));

  if ("problem" in answer) {
    return (
      <div className="flex flex-col gap-4">
        <BackLink />
        <h1 className="text-3xl font-semibold tracking-tight">Matter</h1>
        <ClioProblem problem={answer.problem} retry={`/dashboard/matters/${encodeURIComponent(id)}`} />
      </div>
    );
  }
  const matter = answer.data;
  if (!matter) notFound();

  return (
    <div className="flex flex-col gap-4 md:gap-6">
      <div className="space-y-2">
        <BackLink />
        <div className="flex flex-wrap items-center gap-3">
          <h1 className="text-3xl font-semibold tracking-tight break-words">
            {[matter.number, matter.name].filter(Boolean).join(" · ") || "Matter"}
          </h1>
          <MatterStatus status={matter.status} />
          <OpenInClio href={matter.clioUrl} about={`matter ${matter.number}`} />
        </div>
        <p className="text-muted-foreground text-sm">Read from Clio now. Nothing is changed in Clio from here.</p>
      </div>

      <div className="grid grid-cols-1 gap-4 xl:grid-cols-2">
        <Section title="Details">
          <Values
            values={[
              { name: "Client", value: matter.client },
              { name: "Responsible attorney", value: matter.responsibleAttorney },
              { name: "Practice area", value: matter.practiceArea },
              { name: "Opened", value: date(matter.openedOn) },
              { name: "Pending since", value: date(matter.pendingOn) },
              { name: "Closed", value: date(matter.closedOn) },
            ]}
          />
        </Section>
        <Section title="Contacts">
          <Contacts contacts={matter.contacts} />
        </Section>
      </div>

      <Section title="Custom fields">
        {matter.customFields.length > 0 ? (
          <Values values={matter.customFields} />
        ) : (
          <p className="text-muted-foreground text-sm">This matter has no custom fields in Clio.</p>
        )}
      </Section>

      <section aria-labelledby="matter-tasks" className="flex flex-col gap-3">
        <h2 id="matter-tasks" className="text-lg font-semibold">
          Tasks
        </h2>
        <TasksTable
          tasks={matter.tasks}
          today={matter.today}
          emptyMessage="This matter has no tasks in Clio."
          ofMatter
        />
        {matter.moreTasks ? (
          <p className="text-muted-foreground text-sm">
            Only the first {matter.tasks.length} tasks are listed. Open the matter in Clio to see them all.
          </p>
        ) : null}
      </section>
    </div>
  );
}
