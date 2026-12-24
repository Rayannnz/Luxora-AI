import { seeOther, signInPath } from "@/lib/session";

const CONNECTIONS = "/dashboard/connections";

/** Where the browser goes when connecting an account did not work. */
export function connectProblem(code: string): Response {
  if (code === "not_signed_in") return seeOther(signInPath(CONNECTIONS));
  if (code === "administrators_only") return seeOther("/unauthorized");
  return seeOther(`${CONNECTIONS}?problem=${code}`);
}
