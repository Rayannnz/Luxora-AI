import type { Metadata } from "next";

import { ClioProblem, FilterLinks, Pager, SearchForm } from "../matters/_components/clio-list";
import { orProblem } from "../matters/_components/data";
import { listQuery, oneOf, pageOf, type SearchParams, searchOf } from "../matters/_components/list-query";
import { getTasks, TASK_VIEWS, type TaskView } from "./_components/data";
import { TasksTable } from "./_components/tasks-table";

export const metadata: Metadata = { title: "Tasks" };

const PATH = "/dashboard/tasks";

const VIEW_WORDS: Record<TaskView, string> = {
  all: "All",
  pending: "Pending",
  in_progress: "In progress",
  completed: "Completed",
  overdue: "Overdue",
};

const inAddress = (view: TaskView) => (view === "all" ? "" : view);

export default async function Page({ searchParams }: { searchParams: Promise<SearchParams> }) {
  const params = await searchParams;
  const view = oneOf(params.view, TASK_VIEWS, "all");
  const q = searchOf(params);
  const page = pageOf(params);
  const query = { view: inAddress(view), q };

  // ponytail: every view of this page is a request to Clio, out of the about 50 a minute that the firm has and that the
  // worker shares. Read a stored copy when that hurts.
  const answer = await orProblem(getTasks({ view, q, page }));

  return (
    <div className="flex flex-1 flex-col gap-4">
      <div className="space-y-1">
        <h1 className="text-3xl font-semibold tracking-tight">Tasks</h1>
        <p className="text-muted-foreground text-sm">
          The firm&apos;s tasks, read from Clio now. Nothing is changed in Clio from here. &ldquo;Clio status&rdquo; is
          what Clio says; &ldquo;What Lexora did&rdquo; is Lexora&apos;s own record of its follow-up, not a status in
          Clio.
        </p>
      </div>
      <div className="flex flex-wrap items-center justify-between gap-3">
        <FilterLinks
          label="Tasks to show"
          links={TASK_VIEWS.map((value) => ({
            label: VIEW_WORDS[value],
            href: `${PATH}${listQuery({ view: inAddress(value), q })}`,
            current: value === view,
          }))}
        />
        <SearchForm action={PATH} label="Search task name or description" search={q} keep={{ view: query.view }} />
      </div>
      {"problem" in answer ? (
        <ClioProblem problem={answer.problem} retry={`${PATH}${listQuery({ ...query, page })}`} />
      ) : (
        <TasksTable tasks={answer.data.tasks} today={answer.data.today} emptyMessage="Clio has no task like this.">
          <Pager path={PATH} query={query} page={page} hasMore={answer.data.hasMore} />
        </TasksTable>
      )}
    </div>
  );
}
