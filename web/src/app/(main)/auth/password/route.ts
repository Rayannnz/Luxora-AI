import { cookies } from "next/headers";

import { ApiError, apiAsk } from "@/lib/api";
import { confirmPath, cookieOptions, isCrossSite, SESSION_COOKIE, safePath, seeOther, signInPath } from "@/lib/session";
import { sessionSchema } from "@/lib/sign-in-schemas";

/**
 * Signs in with an email address and a password. The password goes to the API and nowhere else: it is in no
 * address, cookie or log.
 */
export async function POST(request: Request) {
  if (isCrossSite(request)) return new Response(null, { status: 403 });
  const form = await request.formData().catch(() => null);
  const text = (name: string) => {
    const value = form?.get(name);
    return typeof value === "string" ? value : "";
  };
  const to = safePath(form?.get("to"));
  try {
    const body = { email: text("email").trim(), password: text("password"), to };
    const session = await apiAsk("/v1/sign-in/password", body, sessionSchema);
    (await cookies()).set(SESSION_COOKIE, session.token, cookieOptions(session.maxAgeSeconds));
    // It goes straight on to the page asked for when there is nothing to confirm.
    return seeOther(confirmPath(session.to));
  } catch (error) {
    if (!(error instanceof ApiError)) throw error;
    return seeOther(`${signInPath(to)}&problem=${error.code}`);
  }
}
