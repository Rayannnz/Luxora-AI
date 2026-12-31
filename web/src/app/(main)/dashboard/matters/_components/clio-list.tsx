import type { ReactNode } from "react";

import Form from "next/form";
import Link from "next/link";

import { cn } from "cn";
import { ArrowDown, ArrowUp, ArrowUpDown, ExternalLink, Unplug } from "lucide-react";

import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { Empty, EmptyDescription, EmptyHeader, EmptyMedia, EmptyTitle } from "@/components/ui/empty";
import { Input } from "@/components/ui/input";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";

import { listQuery, MAX_SEARCH } from "./list-query";

// The parts of a list that Clio filters, sorts and pages: the look of `DataTable`, with links in the place of its
// buttons, because every change is a new question to Clio.

/** The filter of a list: one link for each choice, the current one marked. */
export function FilterLinks({
  label,
  links,
}: {
  label: string;
  links: { label: string; href: string; current: boolean }[];
}) {
  return (
    <nav aria-label={label} className="bg-muted flex w-fit max-w-full flex-wrap gap-1 rounded-lg p-1">
      {links.map((link) => (
        <Link
          key={link.label}
          href={link.href}
          prefetch={false}
          aria-current={link.current ? "page" : undefined}
          className={cn(
            "focus-visible:ring-ring rounded-md px-3 py-1 text-sm font-medium outline-none focus-visible:ring-2",
            link.current
              ? "bg-primary/10 text-blue-700 dark:text-blue-300"
              : "text-muted-foreground hover:text-foreground",
          )}
        >
          {link.label}
        </Link>
      ))}
    </nav>
  );
}

/** Searches in Clio. `keep` is what the address holds beside the search; the page is not: a new search starts at 1. */
export function SearchForm({
  action,
  label,
  search,
  keep,
}: {
  action: string;
  label: string;
  search: string;
  keep: Record<string, string>;
}) {
  return (
    <Form action={action} prefetch={false} role="search" className="flex w-full gap-2 sm:w-auto">
      {Object.entries(keep).map(([name, value]) =>
        value ? <input key={name} type="hidden" name={name} value={value} /> : null,
      )}
      <Input
        key={search}
        type="search"
        name="q"
        aria-label={label}
        placeholder={label}
        defaultValue={search}
        maxLength={MAX_SEARCH}
        className="w-full sm:w-72"
      />
      <Button type="submit" variant="outline">
        Search
      </Button>
    </Form>
  );
}

export interface Column<T> {
  header: string;
  cell: (row: T) => ReactNode;
  /** Its name in the address, when Clio can sort by it. */
  sort?: string;
}

interface ListTableProps<T> {
  columns: Column<T>[];
  rows: T[];
  getRowId: (row: T) => string;
  emptyMessage: string;
  /** The current sort, and the address of another one. */
  sort?: string;
  sortHref?: (sort: string) => string;
  children?: ReactNode;
}

function SortLink({ column, sort, href }: { column: { header: string; sort: string }; sort?: string; href: string }) {
  let Icon = ArrowUpDown;
  if (sort === column.sort) Icon = ArrowUp;
  if (sort === `-${column.sort}`) Icon = ArrowDown;
  return (
    <Button asChild variant="ghost" size="sm" className="text-muted-foreground -ml-2.5">
      <Link href={href} prefetch={false}>
        {column.header}
        <Icon data-icon="inline-end" aria-hidden="true" />
      </Link>
    </Button>
  );
}

export function ListTable<T>({ columns, rows, getRowId, emptyMessage, sort, sortHref, children }: ListTableProps<T>) {
  const ariaSort = (name?: string) => {
    if (!name || !sort) return undefined;
    if (sort === name) return "ascending";
    return sort === `-${name}` ? "descending" : undefined;
  };
  return (
    <Card className="flex-1 gap-0 overflow-hidden py-0">
      <div className="flex flex-1 flex-col *:data-[slot=table-container]:flex-1">
        <Table className="**:data-[slot=table-cell]:px-4 **:data-[slot=table-head]:px-4">
          <TableHeader>
            <TableRow className="bg-muted/60 hover:bg-muted/60">
              {columns.map((column) => (
                <TableHead
                  key={column.header}
                  className="text-muted-foreground h-11 font-medium"
                  aria-sort={ariaSort(column.sort)}
                >
                  {column.sort && sortHref ? (
                    <SortLink
                      column={{ header: column.header, sort: column.sort }}
                      sort={sort}
                      href={sortHref(sort === column.sort ? `-${column.sort}` : column.sort)}
                    />
                  ) : (
                    column.header
                  )}
                </TableHead>
              ))}
            </TableRow>
          </TableHeader>
          <TableBody>
            {rows.length > 0 ? (
              rows.map((row) => (
                <TableRow key={getRowId(row)}>
                  {columns.map((column) => (
                    <TableCell key={column.header} className="py-3 align-middle whitespace-normal">
                      {column.cell(row)}
                    </TableCell>
                  ))}
                </TableRow>
              ))
            ) : (
              <TableRow>
                <TableCell colSpan={columns.length} className="text-muted-foreground h-24 text-center">
                  {emptyMessage}
                </TableCell>
              </TableRow>
            )}
          </TableBody>
        </Table>
      </div>
      {children}
    </Card>
  );
}

function PageLink({ label, href }: { label: string; href: string | null }) {
  if (!href) {
    return (
      <Button variant="outline" size="sm" disabled>
        {label}
      </Button>
    );
  }
  return (
    <Button asChild variant="outline" size="sm">
      <Link href={href} prefetch={false}>
        {label}
      </Link>
    </Button>
  );
}

/** Next and previous. Clio does not say how many pages there are. */
export function Pager({
  path,
  query,
  page,
  hasMore,
}: {
  path: string;
  query: Record<string, string>;
  page: number;
  hasMore: boolean;
}) {
  const href = (to: number) => `${path}${listQuery({ ...query, page: to })}`;
  return (
    <nav aria-label="Pages" className="bg-muted/40 flex items-center justify-end gap-2 border-t px-4 py-3">
      <span className="mr-2 text-sm font-medium">Page {page}</span>
      <PageLink label="Previous" href={page > 1 ? href(page - 1) : null} />
      <PageLink label="Next" href={hasMore ? href(page + 1) : null} />
    </nav>
  );
}

export function OpenInClio({ href, about }: { href: string | null; about: string }) {
  if (!href) return null;
  return (
    <a
      href={href}
      target="_blank"
      rel="noopener noreferrer"
      className="inline-flex items-center gap-1 text-sm font-medium whitespace-nowrap text-blue-700 hover:underline dark:text-blue-300"
    >
      Open in Clio
      <span className="sr-only"> {about} (opens in a new tab)</span>
      <ExternalLink className="size-3.5" aria-hidden="true" />
    </a>
  );
}

/** Clio could not be read. `problem` is the API's sentence: it says what the person can do. */
export function ClioProblem({ problem, retry }: { problem: string; retry: string }) {
  return (
    <Card>
      <Empty role="alert" className="min-h-64">
        <EmptyHeader>
          <EmptyMedia variant="icon">
            <Unplug aria-hidden="true" />
          </EmptyMedia>
          <EmptyTitle role="heading" aria-level={2}>
            Nothing could be read from Clio
          </EmptyTitle>
          <EmptyDescription>{problem}</EmptyDescription>
        </EmptyHeader>
        <Button asChild variant="outline">
          <Link href={retry} prefetch={false}>
            Try again
          </Link>
        </Button>
      </Empty>
    </Card>
  );
}

/** A value of Clio's, or a dash that is read out as what it means. */
export function OrNone({ value }: { value: string }) {
  if (value) return <span className="break-words">{value}</span>;
  return (
    <span className="text-muted-foreground">
      <span aria-hidden="true">—</span>
      <span className="sr-only">None</span>
    </span>
  );
}
