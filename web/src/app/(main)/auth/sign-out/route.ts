import { cookies } from "next/headers";

import { ApiError, apiSend } from "@/lib/api";
import { cookieOptions, isCrossSite, SESSION_COOKIE, seeOther } from "@/lib/session";

export async function POST(request: Request) {
  if (isCrossSite(request)) return new Response(null, { status: 403 });
  try {
    await apiSend("POST", "/v1/sign-out");
  } catch (error) {
    // Forgetting the token signs this browser out even when the API cannot end the session. It then ends at its limit.
    if (!(error instanceof ApiError)) throw error;
  }
  (await cookies()).delete({ name: SESSION_COOKIE, ...cookieOptions(0) });
  return seeOther("/auth/sign-in");
}
