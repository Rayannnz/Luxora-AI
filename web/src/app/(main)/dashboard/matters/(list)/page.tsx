import Link from "next/link";

import type { Metadata } from "next";

import { formatDate } from "@/lib/utils";

import {
  ClioProblem,
  type Column,
  FilterLinks,
  ListTable,
  OpenInClio,
  OrNone,
  Pager,
  SearchForm,
} from "../_components/clio-list";
import {
  getMatters,
  MATTER_SORTS,
  MATTER_STATUSES,
  type Matter,
  orProblem,
  type MatterStatus as Status,
  USUAL_SORT,
} from "../_components/data";
import { listQuery, oneOf, pageOf, type SearchParams, searchOf } from "../_components/list-query";
import { MatterStatus } from "../_components/matter-status";

export const metadata: Metadata = { title: "Matters" };

const PATH = "/dashboard/matters";

const STATUS_WORDS: Record<Status, string> = { "": "All", open: "Open", pending: "Pending", closed: "Closed" };

const columns: Column<Matter>[] = [
  {
    header: "Number",
    sort: "number",
    cell: (matter) => (
      <Link href={`${PATH}/${matter.id}`} prefetch={false} className="font-medium hover:underline">
        {matter.number || "No number"}
      </Link>
    ),
  },
  { header: "Matter", cell: (matter) => <OrNone value={matter.name} /> },
  { header: "Client", sort: "client", cell: (matter) => <OrNone value={matter.client} /> },
  {
    header: "Responsible attorney",
    sort: "attorney",
    cell: (matter) => <OrNone value={matter.responsibleAttorney} />,
  },
  { header: "Status", cell: (matter) => <MatterStatus status={matter.status} /> },
  { header: "Practice area", sort: "practiceArea", cell: (matter) => <OrNone value={matter.practiceArea} /> },
  {
    header: "Opened",
    sort: "opened",
    cell: (matter) => <OrNone value={matter.openedOn ? formatDate(matter.openedOn) : ""} />,
  },
  { header: "Clio", cell: (matter) => <OpenInClio href={matter.clioUrl} about={`matter ${matter.number}`} /> },
];

export default async function Page({ searchParams }: { searchParams: Promise<SearchParams> }) {
  const params = await searchParams;
  const status = oneOf(params.status, MATTER_STATUSES, "");
  const sort = oneOf(params.sort, MATTER_SORTS, USUAL_SORT);
  const q = searchOf(params);
  const page = pageOf(params);
  const query = { status, q, sort: sort === USUAL_SORT ? "" : sort };

  // ponytail: every view of this page is a request to Clio, out of the about 50 a minute that the firm has and that the
  // worker shares. Read a stored copy when that hurts.
  const answer = await orProblem(getMatters({ status, q, sort, page }));

  return (
    <div className="flex flex-1 flex-col gap-4">
      <div className="space-y-1">
        <h1 className="text-3xl font-semibold tracking-tight">Matters</h1>
        <p className="text-muted-foreground text-sm">
          The firm&apos;s matters, read from Clio now. Nothing is changed in Clio from here.
        </p>
      </div>
      <div className="flex flex-wrap items-center justify-between gap-3">
        <FilterLinks
          label="Status"
          links={MATTER_STATUSES.map((value) => ({
            label: STATUS_WORDS[value],
            href: `${PATH}${listQuery({ ...query, status: value })}`,
            current: value === status,
          }))}
        />
        <SearchForm
          action={PATH}
          label="Search number, matter or client"
          search={q}
          keep={{ status, sort: query.sort }}
        />
      </div>
      {"problem" in answer ? (
        <ClioProblem problem={answer.problem} retry={`${PATH}${listQuery({ ...query, page })}`} />
      ) : (
        <ListTable
          columns={columns}
          rows={answer.data.matters}
          getRowId={(matter) => matter.id}
          emptyMessage="Clio has no matter like this."
          sort={sort}
          sortHref={(to) => `${PATH}${listQuery({ ...query, sort: to === USUAL_SORT ? "" : to })}`}
        >
          <Pager path={PATH} query={query} page={page} hasMore={answer.data.hasMore} />
        </ListTable>
      )}
    </div>
  );
}
