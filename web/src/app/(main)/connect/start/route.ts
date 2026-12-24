import { cookies } from "next/headers";

import { ApiError, apiAsk } from "@/lib/api";
import { CONNECT_COOKIE, cookieOptions, FLOW_SECONDS, isCrossSite, seeOther } from "@/lib/session";
import { authorizationSchema } from "@/lib/sign-in-schemas";

import { connectProblem } from "../problem";

/** Sends the browser to Google or Clio to agree to the access. */
export async function POST(request: Request) {
  if (isCrossSite(request)) return new Response(null, { status: 403 });
  const id = (await request.formData().catch(() => null))?.get("id");
  try {
    const path = `/v1/connections/${encodeURIComponent(String(id))}/authorize`;
    const { url, flow } = await apiAsk(path, undefined, authorizationSchema);
    (await cookies()).set(CONNECT_COOKIE, flow, cookieOptions(FLOW_SECONDS));
    return seeOther(url);
  } catch (error) {
    if (!(error instanceof ApiError)) throw error;
    return connectProblem(error.code);
  }
}
