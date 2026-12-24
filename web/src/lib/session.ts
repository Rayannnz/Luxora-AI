// The cookies and addresses of sign-in. For server code only: no Client Component needs any of it.

const isProduction = process.env.NODE_ENV === "production";

// A browser accepts a "__Host-" cookie only over HTTPS (or from localhost), and only from this exact host.
const cookieName = (name: string) => (isProduction ? `__Host-${name}` : name);

/** Holds the session token. */
export const SESSION_COOKIE = cookieName("luxora_session");
/** What the API must get back with Google's or Clio's answer. One for signing in and one for connecting. */
export const SIGN_IN_COOKIE = cookieName("luxora_sign_in");
export const CONNECT_COOKIE = cookieName("luxora_connect");

/**
 * Page scripts cannot read these cookies. "lax" keeps them out of requests that other sites send, except when a
 * person follows a link here, which is how Google and Clio send the browser back.
 */
export const cookieOptions = (maxAge: number) =>
  ({ httpOnly: true, secure: isProduction, sameSite: "lax", path: "/", maxAge }) as const;

/** A little longer than the API accepts an answer. */
export const FLOW_SECONDS = 15 * 60;

/** The proxy tells the pages in this header which page was asked for. */
export const PATH_HEADER = "x-luxora-path";

export const HOME = "/dashboard/daily-report";

/** The path when it is one on this site, and the home page otherwise. The API checks again. */
export function safePath(to: unknown): string {
  // A browser reads "\" as "/" and drops tabs and line breaks, so "/\host" and "/<tab>/host" lead to another site.
  if (typeof to !== "string" || to.length > 1000 || !/^\/(?!\/)[!-[\]-~]*$/.test(to)) return HOME;
  const url = new URL(to, "http://this.site");
  return url.host === "this.site" && !to.split(/[?#]/)[0].includes("//") ? to : HOME;
}

export const signInPath = (to: string | null) => `/auth/sign-in?to=${encodeURIComponent(safePath(to))}`;

/** Where a person accepts the firm they were added to, before anything else. */
export const confirmPath = (to: string | null) => `/auth/confirm?to=${encodeURIComponent(safePath(to))}`;

/** Whether a Host header names this machine. The API has the same rule for its development login (guard.go). */
export const isThisMachine = (host: string | null) => /^(localhost|127\.0\.0\.1)(:\d+)?$/i.test(host ?? "");

/** Sends the browser on with a GET. The address stays relative, so it also holds behind a reverse proxy. */
export const seeOther = (location: string) => new Response(null, { status: 303, headers: { Location: location } });

/** Whether another site made the browser send this. Route handlers have no such check of their own. */
export function isCrossSite(request: Request): boolean {
  const site = request.headers.get("sec-fetch-site");
  return site !== null && site !== "same-origin" && site !== "none";
}
