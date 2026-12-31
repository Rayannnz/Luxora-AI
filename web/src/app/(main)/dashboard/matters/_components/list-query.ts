// The address of a list that Clio pages: what it filters by, how it is sorted and which page it shows. The page is
// rendered on the server from it, so a filter is a link.

export type SearchParams = Record<string, string | string[] | undefined>;

/** The API's limits (backend/internal/api/clioviews.go). A hand-written address outside them shows the first page. */
export const MAX_SEARCH = 100;
const MAX_PAGE = 200;

/** One value of the address, or the fallback when the address has none that the list knows. */
export function oneOf<const T extends string>(value: string | string[] | undefined, known: readonly T[], fallback: T) {
  return known.find((name) => name === value) ?? fallback;
}

export function searchOf(params: SearchParams): string {
  return typeof params.q === "string" ? [...params.q.trim()].slice(0, MAX_SEARCH).join("") : "";
}

export function pageOf(params: SearchParams): number {
  const page = typeof params.page === "string" && /^\d{1,3}$/.test(params.page) ? Number(params.page) : 1;
  return page >= 1 && page <= MAX_PAGE ? page : 1;
}

/** "?status=open&page=2", without what is empty and without page 1; "" when nothing is left. */
export function listQuery(values: Record<string, string | number>): string {
  const query = new URLSearchParams();
  for (const [name, value] of Object.entries(values)) {
    if (value !== "" && !(name === "page" && value === 1)) query.set(name, String(value));
  }
  return query.size > 0 ? `?${query}` : "";
}
