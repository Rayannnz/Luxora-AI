import { type NextRequest, NextResponse } from "next/server";

import { isThisMachine, PATH_HEADER, SESSION_COOKIE, signInPath } from "@/lib/session";

/** The way in, which a signed-out visitor may open. */
const WAY_IN = /^\/(auth\/|connect\/|unauthorized$)/;

/**
 * Sends a signed-out visitor to the sign-in page. This is a convenience, not the lock: the API refuses every
 * request without a good session, and `apiGet` then sends the visitor to the same page.
 *
 * Where the API needs no session, this is the lock against other sites. A site can point its own name at this
 * machine. The browser then treats this app as part of that site, but it still sends the site's name.
 */
export async function proxy(request: NextRequest) {
  // Asked whatever the request carries: such a site can also send a cookie or a POST.
  if (!isThisMachine(request.headers.get("host")) && (await sessionNeeded()) === "no") {
    return new NextResponse("Without sign-in, this app answers only at localhost.", {
      status: 403,
      headers: { "Content-Type": "text/plain; charset=utf-8" },
    });
  }

  const path = request.nextUrl.pathname + request.nextUrl.search;
  // A Server Action is a POST. It is let through, so that the API's "Sign in to continue." reaches the screen.
  const isVisit = request.method === "GET" || request.method === "HEAD";
  if (
    isVisit &&
    !WAY_IN.test(request.nextUrl.pathname) &&
    !request.cookies.has(SESSION_COOKIE) &&
    (await sessionNeeded()) === "yes"
  ) {
    return NextResponse.redirect(new URL(signInPath(path), request.url));
  }

  const headers = new Headers(request.headers);
  headers.set(PATH_HEADER, path);
  return NextResponse.next({ request: { headers } });
}

/** Until when a "yes" is believed. Without it, every request to a real installation would ask the API again. */
let yesUntil = 0;

/** Asks the API, because its development login and its stub mode need no session. */
async function sessionNeeded(): Promise<"yes" | "no" | "unknown"> {
  if (Date.now() < yesUntil) return "yes";
  try {
    const response = await fetch(`${process.env.LUXORA_API_URL || "http://localhost:8080"}/v1/me`, {
      cache: "no-store",
      signal: AbortSignal.timeout(5_000),
    });
    if (response.ok) return "no";
    if (response.status !== 401) return "unknown";
    yesUntil = Date.now() + 60_000;
    return "yes";
  } catch {
    return "unknown"; // The page itself says that the server cannot be reached.
  }
}

// Everything except files that say nothing about the firm.
export const config = {
  matcher: "/((?!_next/|icon|apple-icon|robots\\.txt$).*)",
};
