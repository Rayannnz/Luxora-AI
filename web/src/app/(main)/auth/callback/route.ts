import { cookies } from "next/headers";
import type { NextRequest } from "next/server";

import { ApiError, apiAsk } from "@/lib/api";
import { confirmPath, cookieOptions, HOME, SESSION_COOKIE, SIGN_IN_COOKIE, seeOther, signInPath } from "@/lib/session";
import { sessionSchema } from "@/lib/sign-in-schemas";

/** Google sends the browser back here. */
export async function GET(request: NextRequest) {
  const store = await cookies();
  const flow = store.get(SIGN_IN_COOKIE)?.value ?? "";
  store.delete({ name: SIGN_IN_COOKIE, ...cookieOptions(0) });

  const answer = request.nextUrl.searchParams;
  if (answer.has("error")) return seeOther(`${signInPath(HOME)}&problem=declined`);
  try {
    const body = { code: answer.get("code") ?? "", state: answer.get("state") ?? "", flow };
    const session = await apiAsk("/v1/sign-in/finish", body, sessionSchema);
    store.set(SESSION_COOKIE, session.token, cookieOptions(session.maxAgeSeconds));
    // It goes straight on to the page asked for when there is nothing to confirm.
    return seeOther(confirmPath(session.to));
  } catch (error) {
    if (!(error instanceof ApiError)) throw error;
    return seeOther(`${signInPath(HOME)}&problem=${error.code}`);
  }
}
