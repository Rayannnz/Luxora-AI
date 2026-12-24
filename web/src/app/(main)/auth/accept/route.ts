import { ApiError, apiSend } from "@/lib/api";
import { confirmPath, isCrossSite, safePath, seeOther, signInPath } from "@/lib/session";

/** The signed-in person accepts the firm they were added to. */
export async function POST(request: Request) {
  if (isCrossSite(request)) return new Response(null, { status: 403 });
  const to = safePath((await request.formData().catch(() => null))?.get("to"));
  try {
    await apiSend("POST", "/v1/me/accept-firm");
    return seeOther(to);
  } catch (error) {
    if (!(error instanceof ApiError)) throw error;
    return seeOther(error.code === "not_signed_in" ? signInPath(to) : `${confirmPath(to)}&problem=${error.code}`);
  }
}
