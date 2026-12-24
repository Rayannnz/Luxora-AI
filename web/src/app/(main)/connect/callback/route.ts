import { cookies } from "next/headers";
import type { NextRequest } from "next/server";

import { ApiError, apiSend } from "@/lib/api";
import { CONNECT_COOKIE, cookieOptions, seeOther } from "@/lib/session";

import { connectProblem } from "../problem";

/** Google and Clio send the browser back here. The API checks that this session started it. */
export async function GET(request: NextRequest) {
  const store = await cookies();
  const flow = store.get(CONNECT_COOKIE)?.value ?? "";
  store.delete({ name: CONNECT_COOKIE, ...cookieOptions(0) });

  const answer = request.nextUrl.searchParams;
  if (answer.has("error")) return connectProblem("declined");
  try {
    const body = { code: answer.get("code") ?? "", state: answer.get("state") ?? "", flow };
    await apiSend("POST", "/v1/connections/finish", body);
    return seeOther("/dashboard/connections");
  } catch (error) {
    if (!(error instanceof ApiError)) throw error;
    return connectProblem(error.code);
  }
}
