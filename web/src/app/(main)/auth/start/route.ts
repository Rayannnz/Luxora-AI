import { cookies } from "next/headers";

import { ApiError, apiAsk } from "@/lib/api";
import {
  cookieOptions,
  FLOW_SECONDS,
  isCrossSite,
  SIGN_IN_COOKIE,
  safePath,
  seeOther,
  signInPath,
} from "@/lib/session";
import { authorizationSchema } from "@/lib/sign-in-schemas";

/** Sends the browser to Google. */
export async function POST(request: Request) {
  if (isCrossSite(request)) return new Response(null, { status: 403 });
  const to = safePath((await request.formData().catch(() => null))?.get("to"));
  try {
    const { url, flow } = await apiAsk("/v1/sign-in/start", { to }, authorizationSchema);
    (await cookies()).set(SIGN_IN_COOKIE, flow, cookieOptions(FLOW_SECONDS));
    return seeOther(url);
  } catch (error) {
    if (!(error instanceof ApiError)) throw error;
    return seeOther(`${signInPath(to)}&problem=${error.code}`);
  }
}
